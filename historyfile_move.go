package mwanachamagit

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
	"time"
)

const (
	historyMoveRoundsMax    = 8
	historyLinkRowBytes     = 230
	historyTreeRowBytes     = 900
	historyCommitRowBytes   = 1250
	historyOvershootPercent = 120
	historyProtectedTable   = "protected_commits"
	historyProtectedTrees   = "protected_trees"
	historyMoveTreesTable   = "move_trees"
	historyMoveCommitsTable = "move_commits"
)

type moveTable struct {
	table  string
	keyCol string
}

type moveStageSpec struct {
	name   string
	keySet string
	tables []moveTable
}

type historyMover struct {
	m     *gitManager
	conn  *sql.Conn
	start time.Time
	moved map[string]int64
	depth int
}

func protectedCommitDepths() []int {
	var depths []int
	for d := historyProtectedDepth; d > 0; d /= 2 {
		depths = append(depths, d)
	}
	return append(depths, 0)
}

func (m *gitManager) repositoryIndexBytes(ctx context.Context) (int64, error) {
	handle, err := m.db.DB()
	if err != nil {
		return 0, err
	}
	return usedDatabaseBytes(handle)
}

func (m *gitManager) moveWhenOver(ctx context.Context) {
	if m.history == nil {
		return
	}
	size, err := m.repositoryIndexBytes(ctx)
	if err != nil || !m.history.moveIsDue(size) {
		return
	}
	if err := m.moveOldRows(ctx); err != nil {
		log.Printf("[history-move] error: %v", err)
	}
}

func (m *gitManager) moveWhenOverUnderLock(ctx context.Context) {
	if m.history == nil {
		return
	}
	_ = m.locker.WithMergeLock(ctx, func() error {
		m.moveWhenOver(ctx)
		return nil
	})
}

func (m *gitManager) moveUnderLock(ctx context.Context) error {
	return m.locker.WithMergeLock(ctx, func() error {
		if err := m.moveOldRows(ctx); err != nil {
			log.Printf("[history-move] error: %v", err)
			return err
		}
		return nil
	})
}

func (m *gitManager) retryAfterMove(ctx context.Context, write func() error) error {
	err := write()
	if m.history != nil && databaseIsFull(err) && m.moveUnderLock(ctx) == nil {
		err = write()
	}
	return err
}

func (m *gitManager) writeWithMove(ctx context.Context, write func() error) error {
	m.moveWhenOver(ctx)
	err := write()
	if m.history != nil && databaseIsFull(err) {
		if moveErr := m.moveOldRows(ctx); moveErr != nil {
			log.Printf("[history-move] error: %v", moveErr)
			return err
		}
		err = write()
	}
	if err == nil {
		m.moveWhenOver(ctx)
	}
	return err
}

func (m *gitManager) finishHalfDoneMoves(ctx context.Context) error {
	if m.history == nil {
		return nil
	}
	handle, err := m.db.DB()
	if err != nil {
		return err
	}
	conn, err := handle.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	mv := &historyMover{m: m, conn: conn, start: time.Now(), moved: map[string]int64{}}
	return mv.finishHalfDone(ctx)
}

func (m *gitManager) moveOldRows(ctx context.Context) error {
	if m.history == nil {
		return nil
	}
	handle, err := m.db.DB()
	if err != nil {
		return err
	}
	conn, err := handle.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	mv := &historyMover{m: m, conn: conn, start: time.Now(), moved: map[string]int64{}}
	before, err := mv.size(ctx)
	if err != nil {
		return err
	}
	if err := mv.finishHalfDone(ctx); err != nil {
		return err
	}
	if err := mv.run(ctx); err != nil {
		return err
	}
	after, err := mv.size(ctx)
	if err != nil {
		return err
	}
	m.history.noteSizeAfterMove(after)
	mv.report(before, after)
	return nil
}

func (mv *historyMover) report(before, after int64) {
	if len(mv.moved) == 0 {
		return
	}
	level := "info"
	if after >= repoDatabaseMoveAtBytes || mv.depth < historyProtectedDepth {
		level = "warn"
	}
	log.Printf("[history-move] %s: repository index rows moved to a history file: folder=%s rows=%v repo.db bytes before=%d after=%d protected depth=%d took=%s",
		level, mv.m.history.dir, mv.moved, before, after, mv.depth, time.Since(mv.start))
}

func (mv *historyMover) size(ctx context.Context) (int64, error) {
	var pages, pageSize int64
	if err := mv.conn.QueryRowContext(ctx, objectstoreCountPagesSQL).Scan(&pages); err != nil {
		return 0, err
	}
	if err := mv.conn.QueryRowContext(ctx, objectstorePageSizeSQL).Scan(&pageSize); err != nil {
		return 0, err
	}
	return pages * pageSize, nil
}

func (mv *historyMover) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return mv.conn.ExecContext(ctx, query, args...)
}

func (mv *historyMover) indexTables() []moveTable {
	t := mv.m.tables
	return []moveTable{
		{t.Commits, "id"},
		{t.CommitParents, "commit_id"},
		{t.Trees, "id"},
		{t.TreeBlobs, "tree_id"},
		{t.TreeSubtrees, "tree_id"},
	}
}

func (mv *historyMover) run(ctx context.Context) error {
	for _, depth := range protectedCommitDepths() {
		mv.depth = depth
		if depth < historyProtectedDepth {
			if err := mv.dropHeadFileLists(ctx); err != nil {
				return err
			}
		}
		if err := mv.protect(ctx, depth); err != nil {
			return err
		}
		for _, stage := range mv.stages() {
			for round := 0; round < historyMoveRoundsMax; round++ {
				size, err := mv.size(ctx)
				if err != nil {
					return err
				}
				if size <= repoDatabaseMoveDownToBytes {
					return nil
				}
				moved, err := mv.runStage(ctx, stage, size-repoDatabaseMoveDownToBytes)
				if err != nil {
					return err
				}
				if !moved {
					break
				}
			}
		}
	}
	return nil
}

func (mv *historyMover) stages() []moveStageSpec {
	t := mv.m.tables
	links := []moveTable{{t.TreeBlobs, "tree_id"}, {t.TreeSubtrees, "tree_id"}}
	return []moveStageSpec{
		{name: "links", keySet: historyMoveTreesTable, tables: links},
		{name: "trees", keySet: historyMoveTreesTable, tables: append([]moveTable{{t.Trees, "id"}}, links...)},
		{name: "commits", keySet: historyMoveCommitsTable, tables: []moveTable{{t.Commits, "id"}, {t.CommitParents, "commit_id"}}},
	}
}

func (mv *historyMover) protect(ctx context.Context, depth int) error {
	t := mv.m.tables
	statements := []string{
		"DROP TABLE IF EXISTS temp." + historyProtectedTable,
		"DROP TABLE IF EXISTS temp." + historyProtectedTrees,
		"CREATE TEMP TABLE " + historyProtectedTable + " (id TEXT PRIMARY KEY)",
		"CREATE TEMP TABLE " + historyProtectedTrees + " (id TEXT PRIMARY KEY)",
	}
	for _, stmt := range statements {
		if _, err := mv.exec(ctx, stmt); err != nil {
			return err
		}
	}
	commits := fmt.Sprintf(`WITH RECURSIVE pc(id, d) AS (
		SELECT head_commit_id, 0 FROM %[1]s WHERE NOT deleted AND head_commit_id <> ''
		UNION SELECT commit_id, 0 FROM %[2]s WHERE NOT deleted AND commit_id <> ''
		UNION SELECT cp.parent_id, pc.d + 1 FROM %[3]s cp JOIN pc ON cp.commit_id = pc.id WHERE pc.d < ?)
		INSERT OR IGNORE INTO temp.%[4]s SELECT id FROM pc`, t.Branches, t.Tags, t.CommitParents, historyProtectedTable)
	if _, err := mv.exec(ctx, commits, depth); err != nil {
		return fmt.Errorf("protect commits: %w", err)
	}
	trees := fmt.Sprintf(`WITH RECURSIVE pt(id) AS (
		SELECT tree_id FROM %[1]s WHERE id IN (SELECT id FROM temp.%[2]s) AND tree_id <> ''
		UNION SELECT t2.id FROM pt
			JOIN %[3]s t ON t.id = pt.id
			JOIN json_each(CASE WHEN json_valid(t.entries) THEN t.entries ELSE '[]' END) e
			JOIN %[3]s t2 ON t2.sha = json_extract(e.value, '$.sha')
		UNION SELECT ts.subtree_id FROM %[4]s ts JOIN pt ON ts.tree_id = pt.id)
		INSERT OR IGNORE INTO temp.%[5]s SELECT id FROM pt`, t.Commits, historyProtectedTable, t.Trees, t.TreeSubtrees, historyProtectedTrees)
	if _, err := mv.exec(ctx, trees); err != nil {
		return fmt.Errorf("protect trees: %w", err)
	}
	return nil
}

func (mv *historyMover) resetKeySet(ctx context.Context, name string) error {
	if _, err := mv.exec(ctx, "DROP TABLE IF EXISTS temp."+name); err != nil {
		return err
	}
	_, err := mv.exec(ctx, "CREATE TEMP TABLE "+name+" (id TEXT PRIMARY KEY)")
	return err
}

func (mv *historyMover) idsUntil(ctx context.Context, query string, rowBytes, need int64, weighted bool) ([]string, error) {
	rows, err := mv.conn.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wanted := need * historyOvershootPercent / 100
	var ids []string
	var bytes int64
	for rows.Next() && bytes < wanted {
		var id string
		count := int64(1)
		if weighted {
			if err := rows.Scan(&id, &count); err != nil {
				return nil, err
			}
		} else if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		bytes += count * rowBytes
	}
	return ids, rows.Err()
}

func (mv *historyMover) chooseLinkedTrees(ctx context.Context, need int64) ([]string, error) {
	t := mv.m.tables
	query := fmt.Sprintf(`SELECT l.tree_id, SUM(l.n) FROM (
			SELECT tree_id, count(*) AS n FROM %[1]s GROUP BY tree_id
			UNION ALL SELECT tree_id, count(*) FROM %[2]s GROUP BY tree_id) l
		LEFT JOIN %[3]s t ON t.id = l.tree_id
		WHERE l.tree_id NOT IN (SELECT id FROM temp.%[4]s)
		GROUP BY l.tree_id ORDER BY COALESCE(MIN(t.created_at), ''), l.tree_id`, t.TreeBlobs, t.TreeSubtrees, t.Trees, historyProtectedTrees)
	return mv.idsUntil(ctx, query, historyLinkRowBytes, need, true)
}

func (mv *historyMover) chooseTrees(ctx context.Context, need int64) ([]string, error) {
	query := fmt.Sprintf(`SELECT id FROM %s WHERE id NOT IN (SELECT id FROM temp.%s) AND (entries <> '' OR data <> '') ORDER BY created_at, id`,
		mv.m.tables.Trees, historyProtectedTrees)
	return mv.idsUntil(ctx, query, historyTreeRowBytes, need, false)
}

func (mv *historyMover) chooseCommits(ctx context.Context, need int64) ([]string, error) {
	query := fmt.Sprintf(`SELECT id FROM %s WHERE id NOT IN (SELECT id FROM temp.%s) AND tree_id <> '' AND repository_id <> '' AND (data <> '' OR size > 0) ORDER BY created_at, id`,
		mv.m.tables.Commits, historyProtectedTable)
	return mv.idsUntil(ctx, query, historyCommitRowBytes, need, false)
}

func (mv *historyMover) runStage(ctx context.Context, stage moveStageSpec, need int64) (bool, error) {
	var ids []string
	var err error
	switch stage.name {
	case "links":
		ids, err = mv.chooseLinkedTrees(ctx, need)
	case "trees":
		ids, err = mv.chooseTrees(ctx, need)
	default:
		ids, err = mv.chooseCommits(ctx, need)
	}
	if err != nil || len(ids) == 0 {
		return false, err
	}
	if err := mv.resetKeySet(ctx, stage.keySet); err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, err := mv.exec(ctx, "INSERT OR IGNORE INTO temp."+stage.keySet+" (id) VALUES (?)", id); err != nil {
			return false, err
		}
	}
	return true, mv.moveInto(ctx, stage)
}

func (mv *historyMover) fillingSegment(ctx context.Context) (historySegment, error) {
	segments, err := loadHistorySegments(ctx, mv.conn)
	if err != nil {
		return historySegment{}, err
	}
	next := firstHistoryFileNumber
	if n := len(segments); n > 0 {
		last := segments[n-1]
		if !last.sealed {
			return last, nil
		}
		next = last.number + 1
	}
	ddl, err := historyIndexDDL(ctx, mv.conn, mv.m.tables)
	if err != nil {
		return historySegment{}, err
	}
	if err := createHistoryFile(mv.m.history.path(next), mv.m.history.maxFileBytes, ddl); err != nil {
		return historySegment{}, repositoryUnreadable(fmt.Errorf("create history file %d in %s: %w", next, mv.m.history.dir, err))
	}
	seg := historySegment{number: next}
	return seg, saveHistorySegmentRow(connWriter{ctx: ctx, conn: mv.conn}, seg)
}

func (mv *historyMover) moveInto(ctx context.Context, stage moveStageSpec) error {
	for attempt := 0; attempt < 2; attempt++ {
		seg, err := mv.fillingSegment(ctx)
		if err != nil {
			return err
		}
		seg.pending = true
		if err := saveHistorySegmentRow(connWriter{ctx: ctx, conn: mv.conn}, seg); err != nil {
			return err
		}
		fits, err := mv.copyRows(ctx, seg, stage)
		if err != nil {
			return err
		}
		if fits {
			return mv.deleteHeld(ctx, seg)
		}
		seg.sealed, seg.pending = true, false
		if err := saveHistorySegmentRow(connWriter{ctx: ctx, conn: mv.conn}, seg); err != nil {
			return err
		}
	}
	return fmt.Errorf("the rows chosen do not fit an empty history file")
}

func (mv *historyMover) attach(ctx context.Context, seg historySegment) error {
	path := mv.m.history.path(seg.number)
	if err := requireHistoryFile(path); err != nil {
		return err
	}
	if _, err := mv.exec(ctx, "ATTACH DATABASE ? AS h", path); err != nil {
		return err
	}
	_, err := mv.exec(ctx, fmt.Sprintf("PRAGMA h.max_page_count = %d", mv.m.history.maxFileBytes/repoFilePageBytes))
	return err
}

func (mv *historyMover) detach(ctx context.Context) {
	_, _ = mv.exec(ctx, "DETACH DATABASE h")
}

func (mv *historyMover) columnsOf(ctx context.Context, table string) (string, error) {
	rows, err := mv.conn.QueryContext(ctx, "SELECT name FROM pragma_table_info(?, 'main')", table)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return "", err
		}
		names = append(names, `"`+name+`"`)
	}
	return strings.Join(names, ", "), rows.Err()
}

func (mv *historyMover) copyRows(ctx context.Context, seg historySegment, stage moveStageSpec) (bool, error) {
	if err := mv.attach(ctx, seg); err != nil {
		return false, err
	}
	defer mv.detach(ctx)
	if _, err := mv.exec(ctx, "PRAGMA h.synchronous = FULL"); err != nil {
		return false, err
	}
	if _, err := mv.exec(ctx, "BEGIN IMMEDIATE"); err != nil {
		return false, err
	}
	for _, t := range stage.tables {
		columns, err := mv.columnsOf(ctx, t.table)
		if err != nil {
			_, _ = mv.exec(ctx, "ROLLBACK")
			return false, err
		}
		query := fmt.Sprintf("INSERT OR IGNORE INTO h.%[1]s (%[2]s) SELECT %[2]s FROM main.%[1]s WHERE %[3]s IN (SELECT id FROM temp.%[4]s)", t.table, columns, t.keyCol, stage.keySet)
		if _, err := mv.exec(ctx, query); err != nil {
			_, _ = mv.exec(ctx, "ROLLBACK")
			if databaseIsFull(err) {
				return false, nil
			}
			return false, err
		}
	}
	if _, err := mv.exec(ctx, "COMMIT"); err != nil {
		_, _ = mv.exec(ctx, "ROLLBACK")
		if databaseIsFull(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (mv *historyMover) deleteHeld(ctx context.Context, seg historySegment) error {
	if err := mv.attach(ctx, seg); err != nil {
		return err
	}
	attached := true
	defer func() {
		if attached {
			mv.detach(ctx)
		}
	}()
	if _, err := mv.exec(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	for _, t := range mv.indexTables() {
		res, err := mv.exec(ctx, fmt.Sprintf("DELETE FROM main.%[1]s WHERE %[2]s IN (SELECT %[2]s FROM h.%[1]s)", t.table, t.keyCol))
		if err != nil {
			_, _ = mv.exec(ctx, "ROLLBACK")
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			mv.moved[t.table] += n
		}
	}
	seg, err := mv.describe(ctx, seg)
	if err != nil {
		_, _ = mv.exec(ctx, "ROLLBACK")
		return err
	}
	seg.pending, seg.vacuumDue = false, true
	if err := saveHistorySegmentRow(connWriter{ctx: ctx, conn: mv.conn}, seg); err != nil {
		_, _ = mv.exec(ctx, "ROLLBACK")
		return err
	}
	if _, err := mv.exec(ctx, "COMMIT"); err != nil {
		_, _ = mv.exec(ctx, "ROLLBACK")
		return err
	}
	mv.detach(ctx)
	attached = false
	return mv.vacuum(ctx, seg)
}

func (mv *historyMover) describe(ctx context.Context, seg historySegment) (historySegment, error) {
	var rows int64
	for _, t := range mv.indexTables() {
		var n int64
		if err := mv.conn.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM h.%s", t.table)).Scan(&n); err != nil {
			return seg, err
		}
		rows += n
	}
	var pages, pageSize int64
	if err := mv.conn.QueryRowContext(ctx, "PRAGMA h.page_count").Scan(&pages); err != nil {
		return seg, err
	}
	if err := mv.conn.QueryRowContext(ctx, "PRAGMA h.page_size").Scan(&pageSize); err != nil {
		return seg, err
	}
	seg.rowCount, seg.bytes = rows, pages*pageSize
	return seg, nil
}

func (mv *historyMover) vacuum(ctx context.Context, seg historySegment) error {
	if _, err := mv.exec(ctx, "VACUUM"); err != nil {
		return err
	}
	seg.vacuumDue = false
	return saveHistorySegmentRow(connWriter{ctx: ctx, conn: mv.conn}, seg)
}

func (mv *historyMover) finishHalfDone(ctx context.Context) error {
	segments, err := loadHistorySegments(ctx, mv.conn)
	if err != nil {
		return err
	}
	for _, seg := range segments {
		if !seg.pending && !seg.vacuumDue {
			continue
		}
		if err := mv.finishSegment(ctx, seg); err != nil {
			return err
		}
		log.Printf("[history-move] warn: a half-done move was finished: folder=%s history file=%d", mv.m.history.dir, seg.number)
	}
	return nil
}

func (mv *historyMover) finishSegment(ctx context.Context, seg historySegment) error {
	if seg.pending {
		return mv.deleteHeld(ctx, seg)
	}
	return mv.vacuum(ctx, seg)
}

func (mv *historyMover) dropHeadFileLists(ctx context.Context) error {
	if mv.m.headIndex == nil {
		return nil
	}
	for _, statement := range []string{"DELETE FROM head_file_fold", "DELETE FROM head_file", "UPDATE head_file_branch SET no_room = 1"} {
		if _, err := mv.exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
