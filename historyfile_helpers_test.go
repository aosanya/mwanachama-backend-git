package mwanachamagit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	historyMoveAtBytes     = 30_000_000
	historyMoveDownToBytes = 20_000_000
	historyFillOverBytes   = 30_400_000
	historyFillUnderBytes  = 29_600_000
	historyFillBatchRows   = 4000
	historyLinkRowBytes    = 200
	historyFileGlob        = "history-[0-9][0-9][0-9][0-9].db"
	historySegmentDDL      = `CREATE TABLE IF NOT EXISTS history_segment (
  number INTEGER PRIMARY KEY,
  row_count INTEGER NOT NULL,
  bytes INTEGER NOT NULL,
  sealed INTEGER NOT NULL,
  pending INTEGER NOT NULL,
  vacuum_due INTEGER NOT NULL)`
)

var historyFillSeries atomic.Int64

var historyMoveWords = append(append([]string{}, splitWords...),
	"history", "database", "30 mb", "20 mb", "30,000,000", "20,000,000", "30000000", "20000000")

type historyFixture struct {
	rf      *RepoFile
	path    string
	repoID  string
	tables  tableSet
	main    models.Branch
	early   models.Branch
	trigger models.Branch
	commits []models.Commit
}

func newHistoryFixture(t *testing.T) *historyFixture {
	t.Helper()
	rf, repo, mainBranch := newFeatureRepo(t)
	ctx := context.Background()
	f := &historyFixture{rf: rf, path: rf.Path(), repoID: repo.ID, main: mainBranch, tables: transportManager(t, rf).tables}
	f.commits = writeFeatureFiles(t, rf, mainBranch.ID, []featureFile{
		{Path: "a.txt", Content: "alpha one\n"},
		{Path: "b.txt", Content: "beta one\n"},
	})
	early, err := rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: repo.ID, Name: "early"})
	if err != nil {
		t.Fatalf("CreateBranch early: %v", err)
	}
	f.early = early
	f.commits = append(f.commits, writeFeatureFiles(t, rf, mainBranch.ID, []featureFile{
		{Path: "a.txt", Content: "alpha two\n"},
		{Path: "c.txt", Content: "gamma one\n"},
		{Path: "b.txt", Content: "beta two\n"},
	})...)
	trigger, err := rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: repo.ID, Name: "trigger"})
	if err != nil {
		t.Fatalf("CreateBranch trigger: %v", err)
	}
	f.trigger = trigger
	return f
}

func (f *historyFixture) dir() string { return filepath.Dir(f.path) }

func (f *historyFixture) head() models.Commit { return f.commits[len(f.commits)-1] }

func (f *historyFixture) close(t *testing.T) {
	t.Helper()
	if err := f.rf.Close(); err != nil {
		t.Fatalf("close repository: %v", err)
	}
}

func (f *historyFixture) reopen(t *testing.T) {
	t.Helper()
	f.close(t)
	f.open(t)
}

func (f *historyFixture) open(t *testing.T) {
	t.Helper()
	f.rf = openRepoFileForTest(t, f.path)
	rf := f.rf
	t.Cleanup(func() { _ = rf.Close() })
}

func (f *historyFixture) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(f.rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *historyFixture) databaseBytes(t *testing.T) int64 {
	t.Helper()
	size, err := usedDatabaseBytes(f.rf.sql)
	if err != nil {
		t.Fatalf("read repository size: %v", err)
	}
	return size
}

func (f *historyFixture) historyFiles(t *testing.T) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(f.dir(), historyFileGlob))
	if err != nil {
		t.Fatalf("glob history files: %v", err)
	}
	sort.Strings(names)
	return names
}

func (f *historyFixture) fillerLinkCount(t *testing.T) int {
	t.Helper()
	var n int
	q := fmt.Sprintf("SELECT count(*) FROM main.%s WHERE blob_id LIKE 'f%%-0000-4000-8000-%%'", f.tables.TreeBlobs)
	if err := f.rf.sql.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("count filler links: %v", err)
	}
	return n
}

func (f *historyFixture) insertFillerLinks(treeID string, rows int) error {
	series := historyFillSeries.Add(1)
	tx, err := f.rf.sql.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(fmt.Sprintf("INSERT INTO %s (tree_id, blob_id) VALUES (?, ?)", f.tables.TreeBlobs))
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for i := 0; i < rows; i++ {
		if _, err := stmt.Exec(treeID, fmt.Sprintf("f%07d-0000-4000-8000-%012d", series, i)); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = stmt.Close()
	return tx.Commit()
}

func (f *historyFixture) fillTo(t *testing.T, target int64) {
	t.Helper()
	treeID := f.commits[0].TreeID
	for {
		size := f.databaseBytes(t)
		if size >= target {
			return
		}
		rows := int((target-size)/historyLinkRowBytes) + 1
		if rows > historyFillBatchRows {
			rows = historyFillBatchRows
		}
		if err := f.insertFillerLinks(treeID, rows); err != nil {
			t.Fatalf("fill repository with link rows: %v", err)
		}
	}
}

func (f *historyFixture) fillUntilRefused(t *testing.T) {
	t.Helper()
	treeID := f.commits[0].TreeID
	for _, rows := range []int{historyFillBatchRows, 200, 10, 1} {
		for {
			err := f.insertFillerLinks(treeID, rows)
			if err == nil {
				continue
			}
			if !databaseIsFull(err) {
				t.Fatalf("fill repository until refused: %v", err)
			}
			break
		}
	}
}

func historyJSON(v any, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	raw, marshalErr := json.Marshal(v)
	if marshalErr != nil {
		return "marshal: " + marshalErr.Error()
	}
	return string(raw)
}

func (f *historyFixture) toolAnswers(t *testing.T) map[string]string {
	t.Helper()
	ctx := context.Background()
	rf := f.rf
	answers := map[string]string{}
	for name, branch := range map[string]models.Branch{"main": f.main, "early": f.early} {
		log, err := rf.Log(ctx, branch.ID, LogFilter{})
		answers["log "+name] = historyJSON(log, err)
		byPath, err := rf.Log(ctx, branch.ID, LogFilter{Path: "a.txt"})
		answers["log a.txt "+name] = historyJSON(byPath, err)
		list, err := rf.ListDirectory(ctx, branch.ID, "")
		answers["list "+name] = historyJSON(list, err)
		for _, path := range []string{"a.txt", "b.txt", "c.txt"} {
			blob, err := rf.ReadFile(ctx, branch.ID, path)
			answers["read "+name+" "+path] = historyJSON(blob.Content, err)
		}
	}
	for i := 0; i+1 < len(f.commits); i++ {
		for j := i + 1; j < len(f.commits); j++ {
			diff, err := rf.Diff(ctx, f.commits[i].SHA, f.commits[j].SHA)
			answers[fmt.Sprintf("diff %d..%d", i+1, j+1)] = historyJSON(diff, err)
		}
	}
	diff, err := rf.Diff(ctx, f.early.ID, f.main.ID)
	answers["diff early..main"] = historyJSON(diff, err)
	return answers
}

func requireSameAnswers(t *testing.T, when string, before, after map[string]string) {
	t.Helper()
	if reflect.DeepEqual(before, after) {
		return
	}
	keys := make([]string, 0, len(before))
	for k := range before {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if before[k] != after[k] {
			t.Errorf("%s: %s answers\n%s\nwant the answer from before\n%s", when, k, after[k], before[k])
		}
	}
}

func historyCloneAnswers(t *testing.T, url string, commits []models.Commit) map[string]string {
	t.Helper()
	parent := t.TempDir()
	if out, err := transportGitMayFail(parent, "clone", url, "copy"); err != nil {
		return map[string]string{"clone": "error: " + out}
	}
	return historyRemoteAnswers(filepath.Join(parent, "copy"), commits)
}

func historyRemoteAnswers(dir string, commits []models.Commit) map[string]string {
	answers := map[string]string{}
	run := func(key string, args ...string) {
		out, err := transportGitMayFail(dir, args...)
		if err != nil {
			out = "error: " + out
		}
		answers[key] = out
	}
	run("log main", "log", "--format=%H %s", "origin/main")
	run("log early", "log", "--format=%H %s", "origin/early")
	for i, c := range commits {
		for _, path := range []string{"a.txt", "b.txt", "c.txt"} {
			run(fmt.Sprintf("show %d %s", i+1, path), "show", c.SHA+":"+path)
		}
	}
	return answers
}

func assertNamesNothingOfTheMove(t *testing.T, where, answer string) {
	t.Helper()
	for _, word := range historyMoveWords {
		assertWordAbsent(t, where, answer, word)
	}
}

func assertWordAbsent(t *testing.T, where, answer, word string) {
	t.Helper()
	if strings.Contains(strings.ToLower(answer), strings.ToLower(word)) {
		t.Errorf("%s names %q of the repository split: %q", where, word, answer)
	}
}

type historyRows struct {
	commitIDs []string
	treeIDs   []string
}

func (f *historyFixture) rowsOf(t *testing.T, commits ...models.Commit) historyRows {
	t.Helper()
	rows := historyRows{}
	headTree := f.head().TreeID
	for _, c := range commits {
		rows.commitIDs = append(rows.commitIDs, c.ID)
		if c.TreeID == "" {
			t.Fatalf("commit %s has no tree id", c.SHA)
		}
		if c.TreeID != headTree {
			rows.treeIDs = append(rows.treeIDs, c.TreeID)
		}
	}
	return rows
}

func historyIn(ids []string) (string, []any) {
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i] = id
		marks[i] = "?"
	}
	return "(" + strings.Join(marks, ",") + ")", args
}

func (f *historyFixture) movedTables(rows historyRows) []struct {
	table, key string
	ids        []string
} {
	return []struct {
		table, key string
		ids        []string
	}{
		{f.tables.Commits, "id", rows.commitIDs},
		{f.tables.CommitParents, "commit_id", rows.commitIDs},
		{f.tables.Trees, "id", rows.treeIDs},
		{f.tables.TreeBlobs, "tree_id", rows.treeIDs},
		{f.tables.TreeSubtrees, "tree_id", rows.treeIDs},
	}
}

func historyOpenRaw(t *testing.T, path, mode string) *sql.DB {
	t.Helper()
	db, err := openObjectstoreDatabase(path, mode, repoFileMaxPages)
	if err != nil {
		t.Fatalf("open %s: %v", filepath.Base(path), err)
	}
	return db
}

func historyFileName(dir string, number int) string {
	return filepath.Join(dir, fmt.Sprintf("history-%04d.db", number))
}

func (f *historyFixture) createHistoryFile(t *testing.T, repoDB *sql.DB, number int) string {
	t.Helper()
	path := historyFileName(f.dir(), number)
	q := "SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND tbl_name IN (?,?,?,?,?) ORDER BY type DESC, name"
	rows, err := repoDB.Query(q, f.tables.Commits, f.tables.CommitParents, f.tables.Trees, f.tables.TreeBlobs, f.tables.TreeSubtrees)
	if err != nil {
		t.Fatalf("read index table definitions: %v", err)
	}
	var ddl []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan definition: %v", err)
		}
		ddl = append(ddl, s)
	}
	_ = rows.Close()
	history := historyOpenRaw(t, path, objectstoreModeCreate)
	defer history.Close()
	for _, stmt := range ddl {
		if _, err := history.Exec(stmt); err != nil {
			t.Fatalf("create %s in %s: %v", stmt, filepath.Base(path), err)
		}
	}
	return path
}

func (f *historyFixture) copyRowsInto(t *testing.T, repoDB *sql.DB, path string, rows historyRows) int {
	t.Helper()
	if _, err := repoDB.Exec("ATTACH DATABASE ? AS h", path); err != nil {
		t.Fatalf("attach %s: %v", filepath.Base(path), err)
	}
	defer func() { _, _ = repoDB.Exec("DETACH DATABASE h") }()
	copied := 0
	for _, m := range f.movedTables(rows) {
		if len(m.ids) == 0 {
			continue
		}
		in, args := historyIn(m.ids)
		res, err := repoDB.Exec(fmt.Sprintf("INSERT OR IGNORE INTO h.%s SELECT * FROM main.%s WHERE %s IN %s", m.table, m.table, m.key, in), args...)
		if err != nil {
			t.Fatalf("copy rows of %s: %v", m.table, err)
		}
		n, _ := res.RowsAffected()
		copied += int(n)
	}
	return copied
}

func (f *historyFixture) deleteRowsFromRepo(t *testing.T, repoDB *sql.DB, rows historyRows) {
	t.Helper()
	for _, m := range f.movedTables(rows) {
		if len(m.ids) == 0 {
			continue
		}
		in, args := historyIn(m.ids)
		if _, err := repoDB.Exec(fmt.Sprintf("DELETE FROM main.%s WHERE %s IN %s", m.table, m.key, in), args...); err != nil {
			t.Fatalf("delete rows of %s: %v", m.table, err)
		}
	}
}

type historySegment struct {
	number                     int
	rowCount                   int
	sealed, pending, vacuumDue bool
}

func historyFlag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func saveHistorySegment(t *testing.T, repoDB *sql.DB, path string, s historySegment) {
	t.Helper()
	if _, err := repoDB.Exec(historySegmentDDL); err != nil {
		t.Fatalf("create history_segment: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", filepath.Base(path), err)
	}
	_, err = repoDB.Exec(
		"INSERT OR REPLACE INTO history_segment (number, row_count, bytes, sealed, pending, vacuum_due) VALUES (?, ?, ?, ?, ?, ?)",
		s.number, s.rowCount, info.Size(), historyFlag(s.sealed), historyFlag(s.pending), historyFlag(s.vacuumDue))
	if err != nil {
		t.Fatalf("save history_segment %d: %v", s.number, err)
	}
}

func (f *historyFixture) segmentState(t *testing.T, number int) (pending, vacuumDue int) {
	t.Helper()
	err := f.rf.sql.QueryRow("SELECT pending, vacuum_due FROM main.history_segment WHERE number = ?", number).Scan(&pending, &vacuumDue)
	if err != nil {
		t.Fatalf("read history_segment %d: %v", number, err)
	}
	return pending, vacuumDue
}

func (f *historyFixture) countInRepo(t *testing.T, rows historyRows) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, m := range f.movedTables(rows) {
		if len(m.ids) == 0 {
			continue
		}
		in, args := historyIn(m.ids)
		var n int
		if err := f.rf.sql.QueryRow(fmt.Sprintf("SELECT count(*) FROM main.%s WHERE %s IN %s", m.table, m.key, in), args...).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", m.table, err)
		}
		counts[m.table] = n
	}
	return counts
}

func countRowsInFile(t *testing.T, path string, f *historyFixture) int {
	t.Helper()
	db := historyOpenRaw(t, path, objectstoreModeReadOnly)
	defer db.Close()
	total := 0
	for _, table := range []string{f.tables.Commits, f.tables.CommitParents, f.tables.Trees, f.tables.TreeBlobs, f.tables.TreeSubtrees} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			t.Fatalf("count %s in %s: %v", table, filepath.Base(path), err)
		}
		total += n
	}
	return total
}
