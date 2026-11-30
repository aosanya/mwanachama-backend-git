package mwanachamagit

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
)

const (
	createHeadFileBranchSQL = `CREATE TABLE IF NOT EXISTS head_file_branch (
		branch_key INTEGER PRIMARY KEY,
		branch_id TEXT NOT NULL UNIQUE,
		head_commit_id TEXT NOT NULL,
		tree_sha TEXT NOT NULL,
		row_count INTEGER NOT NULL,
		bytes INTEGER NOT NULL,
		no_room INTEGER NOT NULL,
		fold_ready INTEGER NOT NULL DEFAULT 0)`
	addFoldReadySQL    = `ALTER TABLE head_file_branch ADD COLUMN fold_ready INTEGER NOT NULL DEFAULT 0`
	foldReadyColumnSQL = `SELECT count(*) FROM pragma_table_info('head_file_branch') WHERE name = 'fold_ready'`
	createHeadFileSQL  = `CREATE TABLE IF NOT EXISTS head_file (
		branch_key INTEGER NOT NULL,
		path TEXT NOT NULL,
		blob_sha BLOB NOT NULL,
		PRIMARY KEY (branch_key, path)) WITHOUT ROWID`
	createHeadFileFoldSQL = `CREATE TABLE IF NOT EXISTS head_file_fold (
		branch_key INTEGER NOT NULL,
		folded TEXT NOT NULL,
		path TEXT NOT NULL,
		PRIMARY KEY (branch_key, folded, path)) WITHOUT ROWID`
	dropLowerIndexSQL = `DROP INDEX IF EXISTS head_file_folded`

	headFileRowFixedBytes = 110
	headFileWriteChunk    = 300
)

type headFileIndex struct {
	dropAtBytes       int64
	rebuildBelowBytes int64
}

func newHeadFileIndex() *headFileIndex {
	return &headFileIndex{dropAtBytes: repoDatabaseMoveAtBytes, rebuildBelowBytes: repoDatabaseMoveDownToBytes}
}

func withHeadFileIndex() Option {
	return func(m *gitManager) { m.headIndex = newHeadFileIndex() }
}

func createHeadFileTables(db *sql.DB) error {
	for _, statement := range []string{createHeadFileBranchSQL, createHeadFileSQL, createHeadFileFoldSQL, dropLowerIndexSQL} {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}
	var hasFoldReady int
	if err := db.QueryRow(foldReadyColumnSQL).Scan(&hasFoldReady); err != nil {
		return err
	}
	if hasFoldReady == 0 {
		_, err := db.Exec(addFoldReadySQL)
		return err
	}
	return nil
}

type headBranchRow struct {
	BranchKey    int64
	BranchID     string
	HeadCommitID string
	TreeSHA      string
	RowCount     int64
	Bytes        int64
	NoRoom       int
	FoldReady    int
}

type fileChange struct {
	path   string
	oldSHA string
	newSHA string
}

func headFileBytes(path string) int64 {
	return headFileRowFixedBytes + 2*int64(len(path))
}

func isHeadTreeProblem(err error) bool {
	return errors.Is(err, errTreeNotStored) || errors.Is(err, ErrContentTampered) || errors.Is(err, ErrHistoryFileMissing)
}

func (m *gitManager) inHeadTransaction(ctx context.Context, write func(scoped *gitManager) error) error {
	if m.headIndex == nil {
		return write(m)
	}
	return m.inWriteTransaction(ctx, write)
}

func (m *gitManager) headBranchOf(ctx context.Context, branchID string) (headBranchRow, bool, error) {
	var rows []headBranchRow
	err := m.db.WithContext(ctx).Raw("SELECT * FROM head_file_branch WHERE branch_id = ?", branchID).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return headBranchRow{}, false, err
	}
	return rows[0], true, nil
}

func (m *gitManager) headOfBranch(ctx context.Context, branchID string) (string, error) {
	if m.headIndex == nil {
		return "", nil
	}
	var head string
	query := fmt.Sprintf("SELECT COALESCE(head_commit_id, '') FROM %s WHERE id = ?", m.tables.Branches)
	err := m.db.WithContext(ctx).Raw(query, branchID).Scan(&head).Error
	return head, err
}

func (m *gitManager) requireHeadUnmoved(ctx context.Context, branchID string, onlyFrom *string) error {
	if m.headIndex == nil {
		return nil
	}
	var rows []struct{ HeadCommitID string }
	err := m.db.WithContext(ctx).Table(m.tables.Branches).Select("head_commit_id").Where("id = ?", branchID).Find(&rows).Error
	if err != nil {
		return err
	}
	if onlyFrom != nil && len(rows) > 0 && rows[0].HeadCommitID != *onlyFrom {
		return ErrMergeConcurrencyConflict
	}
	return nil
}

func (m *gitManager) headFileUsedBytes(ctx context.Context) (int64, error) {
	var pages, free, size int64
	for query, into := range map[string]*int64{"PRAGMA page_count": &pages, "PRAGMA freelist_count": &free, "PRAGMA page_size": &size} {
		if err := m.db.WithContext(ctx).Raw(query).Scan(into).Error; err != nil {
			return 0, err
		}
	}
	return (pages - free) * size, nil
}

func (m *gitManager) headFileHasRoom(ctx context.Context, extraBytes, limit int64) (bool, error) {
	used, err := m.headFileUsedBytes(ctx)
	return used+extraBytes <= limit, err
}

func (m *gitManager) indexHeadMove(ctx context.Context, branchID, previousHead, newHead, sourceBranchID string) error {
	if m.headIndex == nil {
		return nil
	}
	if m.headDropOnly {
		return m.dropEveryHeadFileList(ctx)
	}
	root, err := m.rootTreeOf(ctx, newHead)
	if err != nil {
		return m.forgetWhenTreeProblem(ctx, branchID, err)
	}
	row, found, err := m.headBranchOf(ctx, branchID)
	if err != nil {
		return err
	}
	if found && row.NoRoom == 1 {
		return m.tryDroppedHeadFilesAgain(ctx, row, newHead, root)
	}
	if found && row.FoldReady != headFoldVersion {
		return m.replaceFromWalk(ctx, row, newHead, root, m.headIndex.dropAtBytes, true)
	}
	if !found {
		if row, found, err = m.startHeadFiles(ctx, branchID, previousHead, sourceBranchID); err != nil || !found {
			return err
		}
	}
	return m.applyHeadDiff(ctx, row, newHead, root)
}

func (m *gitManager) forgetWhenTreeProblem(ctx context.Context, branchID string, err error) error {
	if !isHeadTreeProblem(err) {
		return err
	}
	return m.forgetHeadFiles(ctx, branchID)
}

func (m *gitManager) forgetHeadFiles(ctx context.Context, branchID string) error {
	if m.headIndex == nil {
		return nil
	}
	statements := []string{
		"DELETE FROM head_file_fold WHERE branch_key IN (SELECT branch_key FROM head_file_branch WHERE branch_id = ?)",
		"DELETE FROM head_file WHERE branch_key IN (SELECT branch_key FROM head_file_branch WHERE branch_id = ?)",
		"DELETE FROM head_file_branch WHERE branch_id = ?",
	}
	for _, statement := range statements {
		if err := m.db.WithContext(ctx).Exec(statement, branchID).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) forgetEveryHeadFile(ctx context.Context) error {
	if m.headIndex == nil {
		return nil
	}
	for _, statement := range []string{"DELETE FROM head_file_fold", "DELETE FROM head_file", "DELETE FROM head_file_branch"} {
		if err := m.db.WithContext(ctx).Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) dropEveryHeadFileList(ctx context.Context) error {
	for _, statement := range []string{"DELETE FROM head_file_fold", "DELETE FROM head_file", "UPDATE head_file_branch SET no_room = 1"} {
		if err := m.db.WithContext(ctx).Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) freshHeadFilesOf(ctx context.Context, branchID string) (headBranchRow, bool, error) {
	row, found, err := m.headBranchOf(ctx, branchID)
	if err != nil || !found || row.NoRoom == 1 {
		return headBranchRow{}, false, err
	}
	head, err := m.headOfBranch(ctx, branchID)
	if err != nil || head == "" || head != row.HeadCommitID || row.FoldReady != headFoldVersion {
		return headBranchRow{}, false, err
	}
	return row, true, nil
}

func (m *gitManager) defaultBranchIDBeside(ctx context.Context, branchID string) (string, error) {
	var ids []string
	query := fmt.Sprintf(`SELECT d.id FROM %[1]s d JOIN %[1]s b ON b.repository_id = d.repository_id
		WHERE b.id = ? AND d.is_default AND NOT d.deleted`, m.tables.Branches)
	err := m.db.WithContext(ctx).Raw(query, branchID).Scan(&ids).Error
	if err != nil || len(ids) == 0 {
		return "", err
	}
	return ids[0], nil
}

func (m *gitManager) startHeadFiles(ctx context.Context, branchID, previousHead, sourceBranchID string) (headBranchRow, bool, error) {
	defaultID, err := m.defaultBranchIDBeside(ctx, branchID)
	if err != nil {
		return headBranchRow{}, false, err
	}
	for _, candidate := range []string{sourceBranchID, defaultID} {
		if candidate == "" || candidate == branchID {
			continue
		}
		source, fresh, err := m.freshHeadFilesOf(ctx, candidate)
		if err != nil {
			return headBranchRow{}, false, err
		}
		if fresh {
			return m.copyHeadFiles(ctx, branchID, source)
		}
	}
	if previousHead != "" {
		return headBranchRow{}, false, nil
	}
	row, err := m.insertHeadBranch(ctx, headBranchRow{BranchID: branchID})
	return row, err == nil, err
}

func (m *gitManager) copyHeadFiles(ctx context.Context, branchID string, source headBranchRow) (headBranchRow, bool, error) {
	room, err := m.headFileHasRoom(ctx, source.Bytes, m.headIndex.dropAtBytes)
	if err != nil {
		return headBranchRow{}, false, err
	}
	if !room {
		if err := m.dropEveryHeadFileList(ctx); err != nil {
			return headBranchRow{}, false, err
		}
		_, err = m.insertHeadBranch(ctx, headBranchRow{BranchID: branchID, RowCount: source.RowCount, Bytes: source.Bytes, NoRoom: 1})
		return headBranchRow{}, false, err
	}
	row, err := m.insertHeadBranch(ctx, headBranchRow{
		BranchID: branchID, HeadCommitID: source.HeadCommitID, TreeSHA: source.TreeSHA, RowCount: source.RowCount, Bytes: source.Bytes,
	})
	if err != nil {
		return headBranchRow{}, false, err
	}
	copied := []string{
		"DELETE FROM head_file_fold WHERE branch_key = ?",
		"INSERT INTO head_file (branch_key, path, blob_sha) SELECT ?, path, blob_sha FROM head_file WHERE branch_key = ?",
		"INSERT INTO head_file_fold (branch_key, folded, path) SELECT ?, folded, path FROM head_file_fold WHERE branch_key = ?",
	}
	arguments := [][]any{{row.BranchKey}, {row.BranchKey, source.BranchKey}, {row.BranchKey, source.BranchKey}}
	for i, statement := range copied {
		if err := m.db.WithContext(ctx).Exec(statement, arguments[i]...).Error; err != nil {
			return row, false, err
		}
	}
	return row, true, nil
}

func (m *gitManager) insertHeadBranch(ctx context.Context, row headBranchRow) (headBranchRow, error) {
	insert := `INSERT INTO head_file_branch (branch_id, head_commit_id, tree_sha, row_count, bytes, no_room, fold_ready) VALUES (?, ?, ?, ?, ?, ?, ` + headFoldVersionText + `)
		ON CONFLICT(branch_id) DO UPDATE SET head_commit_id = excluded.head_commit_id, tree_sha = excluded.tree_sha,
		row_count = excluded.row_count, bytes = excluded.bytes, no_room = excluded.no_room, fold_ready = ` + headFoldVersionText
	err := m.db.WithContext(ctx).Exec(insert, row.BranchID, row.HeadCommitID, row.TreeSHA, row.RowCount, row.Bytes, row.NoRoom).Error
	if err != nil {
		return headBranchRow{}, err
	}
	stored, _, err := m.headBranchOf(ctx, row.BranchID)
	return stored, err
}

func (m *gitManager) saveHeadBranch(ctx context.Context, row headBranchRow) error {
	_, err := m.insertHeadBranch(ctx, row)
	return err
}

func (m *gitManager) applyHeadDiff(ctx context.Context, row headBranchRow, newHead, root string) error {
	var changes []fileChange
	err := m.newTreeReader(ctx).changedFiles(row.TreeSHA, root, "", func(path, oldSHA, newSHA string) {
		changes = append(changes, fileChange{path: path, oldSHA: oldSHA, newSHA: newSHA})
	})
	if err != nil {
		if !isHeadTreeProblem(err) {
			return err
		}
		return m.replaceFromWalk(ctx, row, newHead, root, m.headIndex.dropAtBytes, true)
	}
	return m.writeHeadChanges(ctx, row, newHead, root, changes)
}

func (m *gitManager) writeHeadChanges(ctx context.Context, row headBranchRow, newHead, root string, changes []fileChange) error {
	var delta, rows int64
	var removed, written []fileChange
	for _, c := range changes {
		switch {
		case c.newSHA == "":
			delta -= headFileBytes(c.path)
			rows--
			removed = append(removed, c)
		case c.oldSHA == "":
			delta += headFileBytes(c.path)
			rows++
			written = append(written, c)
		default:
			written = append(written, c)
		}
	}
	next := headBranchRow{
		BranchKey: row.BranchKey, BranchID: row.BranchID, HeadCommitID: newHead, TreeSHA: root,
		RowCount: row.RowCount + rows, Bytes: row.Bytes + delta,
	}
	if delta > 0 {
		room, err := m.headFileHasRoom(ctx, delta, m.headIndex.dropAtBytes)
		if err != nil {
			return err
		}
		if !room {
			next.NoRoom = 1
			if err := m.dropEveryHeadFileList(ctx); err != nil {
				return err
			}
			return m.saveHeadBranch(ctx, next)
		}
	}
	if err := m.deleteFoldRows(ctx, row.BranchKey, removed); err != nil {
		return err
	}
	if err := m.deleteHeadFileRows(ctx, row.BranchKey, removed); err != nil {
		return err
	}
	if err := m.insertHeadFileRows(ctx, row.BranchKey, written); err != nil {
		return err
	}
	return m.saveHeadBranch(ctx, next)
}

func (m *gitManager) deleteHeadFileRows(ctx context.Context, branchKey int64, changes []fileChange) error {
	for start := 0; start < len(changes); start += headFileWriteChunk {
		chunk := changes[start:min(start+headFileWriteChunk, len(changes))]
		args := []any{branchKey}
		for _, c := range chunk {
			args = append(args, c.path)
		}
		query := "DELETE FROM head_file WHERE branch_key = ? AND path IN (?" + strings.Repeat(", ?", len(chunk)-1) + ")"
		if err := m.db.WithContext(ctx).Exec(query, args...).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) deleteFoldRows(ctx context.Context, branchKey int64, removed []fileChange) error {
	var changes []fileChange
	for _, c := range removed {
		if foldPath(c.path) != c.path {
			changes = append(changes, c)
		}
	}
	for start := 0; start < len(changes); start += headFoldPageRows {
		chunk := changes[start:min(start+headFoldPageRows, len(changes))]
		args := []any{branchKey}
		for _, c := range chunk {
			args = append(args, foldPath(c.path), c.path)
		}
		query := "DELETE FROM head_file_fold WHERE branch_key = ? AND (folded = ? AND path = ?" + strings.Repeat(" OR folded = ? AND path = ?", len(chunk)-1) + ")"
		if err := m.db.WithContext(ctx).Exec(query, args...).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) insertFoldRows(ctx context.Context, branchKey int64, changes []fileChange) error {
	var added []fileChange
	for _, c := range changes {
		if c.oldSHA == "" && foldPath(c.path) != c.path {
			added = append(added, c)
		}
	}
	for start := 0; start < len(added); start += headFileWriteChunk {
		chunk := added[start:min(start+headFileWriteChunk, len(added))]
		args := make([]any, 0, 3*len(chunk))
		for _, c := range chunk {
			args = append(args, branchKey, foldPath(c.path), c.path)
		}
		query := "INSERT OR REPLACE INTO head_file_fold (branch_key, folded, path) VALUES (?, ?, ?)" + strings.Repeat(", (?, ?, ?)", len(chunk)-1)
		if err := m.db.WithContext(ctx).Exec(query, args...).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) insertHeadFileRows(ctx context.Context, branchKey int64, changes []fileChange) error {
	for start := 0; start < len(changes); start += headFileWriteChunk {
		chunk := changes[start:min(start+headFileWriteChunk, len(changes))]
		args := make([]any, 0, 3*len(chunk))
		for _, c := range chunk {
			sha, err := hex.DecodeString(c.newSHA)
			if err != nil {
				return fmt.Errorf("file %s: %w", c.path, err)
			}
			args = append(args, branchKey, c.path, sha)
		}
		query := "INSERT OR REPLACE INTO head_file (branch_key, path, blob_sha) VALUES (?, ?, ?)" + strings.Repeat(", (?, ?, ?)", len(chunk)-1)
		if err := m.db.WithContext(ctx).Exec(query, args...).Error; err != nil {
			return err
		}
	}
	return m.insertFoldRows(ctx, branchKey, changes)
}

func (m *gitManager) tryDroppedHeadFilesAgain(ctx context.Context, row headBranchRow, newHead, root string) error {
	room, err := m.headFileHasRoom(ctx, row.Bytes, m.headIndex.rebuildBelowBytes)
	if err != nil || !room {
		return err
	}
	return m.replaceFromWalk(ctx, row, newHead, root, m.headIndex.rebuildBelowBytes, false)
}

func (m *gitManager) replaceFromWalk(ctx context.Context, row headBranchRow, newHead, root string, limit int64, dropAllWhenFull bool) error {
	var files []treeFile
	if err := m.newTreeReader(ctx).collect(root, "", &files); err != nil {
		return m.forgetWhenTreeProblem(ctx, row.BranchID, err)
	}
	return m.replaceHeadFiles(ctx, row, newHead, root, files, limit, dropAllWhenFull)
}

func (m *gitManager) replaceHeadFiles(ctx context.Context, row headBranchRow, newHead, root string, files []treeFile, limit int64, dropAllWhenFull bool) error {
	var bytes int64
	changes := make([]fileChange, 0, len(files))
	for _, f := range files {
		bytes += headFileBytes(f.path)
		changes = append(changes, fileChange{path: f.path, newSHA: f.sha})
	}
	next := headBranchRow{BranchID: row.BranchID, HeadCommitID: newHead, TreeSHA: root, RowCount: int64(len(files)), Bytes: bytes}
	if err := m.forgetHeadFiles(ctx, row.BranchID); err != nil {
		return err
	}
	room, err := m.headFileHasRoom(ctx, bytes, limit)
	if err != nil {
		return err
	}
	if !room {
		if dropAllWhenFull {
			if err := m.dropEveryHeadFileList(ctx); err != nil {
				return err
			}
		}
		next.NoRoom = 1
		return m.saveHeadBranch(ctx, next)
	}
	stored, err := m.insertHeadBranch(ctx, next)
	if err != nil {
		return err
	}
	if err := m.db.WithContext(ctx).Exec("DELETE FROM head_file_fold WHERE branch_key = ?", stored.BranchKey).Error; err != nil {
		return err
	}
	return m.insertHeadFileRows(ctx, stored.BranchKey, changes)
}

func (m *gitManager) removeHeadFilesOfGoneBranches(ctx context.Context) error {
	if m.headIndex == nil {
		return nil
	}
	gone := fmt.Sprintf("branch_id NOT IN (SELECT id FROM %s WHERE NOT deleted)", m.tables.Branches)
	statements := []string{
		"DELETE FROM head_file_fold WHERE branch_key IN (SELECT branch_key FROM head_file_branch WHERE " + gone + ")",
		"DELETE FROM head_file WHERE branch_key IN (SELECT branch_key FROM head_file_branch WHERE " + gone + ")",
		"DELETE FROM head_file_branch WHERE " + gone,
	}
	for _, statement := range statements {
		if err := m.db.WithContext(ctx).Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) rebuildHeadFiles(ctx context.Context, branchID string) error {
	if m.headIndex == nil {
		return nil
	}
	branch, err := m.GetBranch(ctx, branchID)
	if errors.Is(err, ErrBranchNotFound) || (err == nil && branch.HeadCommitID == "") {
		return nil
	}
	if err != nil {
		return err
	}
	root, files, err := m.walkHeadFiles(ctx, branch.HeadCommitID)
	if err != nil {
		return m.inHeadTransaction(ctx, func(s *gitManager) error { return s.forgetWhenTreeProblem(ctx, branchID, err) })
	}
	return m.inHeadTransaction(ctx, func(s *gitManager) error {
		return s.replaceWithWalked(ctx, branchID, branch.HeadCommitID, root, files)
	})
}

func (m *gitManager) walkHeadFiles(ctx context.Context, headCommitID string) (string, []treeFile, error) {
	root, err := m.rootTreeOf(ctx, headCommitID)
	if err != nil {
		return "", nil, err
	}
	var files []treeFile
	err = m.newTreeReader(ctx).collect(root, "", &files)
	return root, files, err
}

func (m *gitManager) replaceWithWalked(ctx context.Context, branchID, walkedHead, walkedRoot string, files []treeFile) error {
	current, err := m.GetBranch(ctx, branchID)
	if errors.Is(err, ErrBranchNotFound) {
		return m.forgetHeadFiles(ctx, branchID)
	}
	if err != nil {
		return err
	}
	if m.headDropOnly {
		return m.dropEveryHeadFileList(ctx)
	}
	row := headBranchRow{BranchID: branchID}
	if err := m.replaceHeadFiles(ctx, row, walkedHead, walkedRoot, files, m.headIndex.rebuildBelowBytes, false); err != nil {
		return err
	}
	if current.HeadCommitID == walkedHead {
		return nil
	}
	return m.indexHeadMove(ctx, branchID, walkedHead, current.HeadCommitID, "")
}

func (m *gitManager) rebuildEveryHeadFileList(ctx context.Context) error {
	if m.headIndex == nil {
		return nil
	}
	var ids []string
	query := fmt.Sprintf("SELECT id FROM %s WHERE NOT deleted AND COALESCE(head_commit_id, '') <> '' ORDER BY is_default DESC, created_at, id", m.tables.Branches)
	if err := m.db.WithContext(ctx).Raw(query).Scan(&ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		if err := m.rebuildHeadFiles(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) ensureDefaultHeadFiles(ctx context.Context, repositoryID string) {
	if m.headIndex == nil {
		return
	}
	defaultBranch, err := m.defaultBranch(ctx, repositoryID)
	if err != nil || defaultBranch.HeadCommitID == "" {
		return
	}
	_, fresh, err := m.freshHeadFilesOf(ctx, defaultBranch.ID)
	if err != nil || fresh {
		return
	}
	row, found, err := m.headBranchOf(ctx, defaultBranch.ID)
	if err != nil || (found && row.NoRoom == 1) {
		return
	}
	if err := m.rebuildHeadFiles(ctx, defaultBranch.ID); err != nil {
		log.Printf("[head-file] branch %s: list of its files not rebuilt: %v", defaultBranch.ID, err)
	}
}
