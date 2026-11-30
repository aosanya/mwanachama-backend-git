package mwanachamagit

import (
	"context"
	"fmt"
	"testing"
)

const (
	sqlQueryBallastTable    = "sqlquery_ballast"
	sqlQueryBallastRowBytes = 500_000
)

func TestSQLQuery_BothQueriesStillAgreeAfterOldTreesMovePastTheMoveMark(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	old := writeFeatureFiles(t, f.rf, f.trigger.ID, sqlQueryFiles())
	if n := treeRowsInRepoDB(t, f, old[0].TreeID); n != 1 {
		t.Fatalf("root tree of the first write has %d rows in repo.db before the move, want 1", n)
	}
	fillWithRowsThatNeverMove(t, f, historyFillOverBytes)
	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d1/d2/d3/d4/after.txt", Content: "after\n"}); err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}
	if files := f.historyFiles(t); len(files) == 0 {
		t.Fatalf("no history file after a write past the move mark, so nothing moved")
	}
	if n := treeRowsInRepoDB(t, f, old[0].TreeID); n != 0 {
		t.Fatalf("root tree of the first write has %d rows in repo.db after the move, want 0", n)
	}
	r := sqlQueryRepo{rf: f.rf, main: f.main, url: f.serve(t)}
	s := sqlQuerySource{rf: f.rf, branchID: f.trigger.ID, checkout: r.cloneInto(t, "--branch", "trigger")}

	for _, dir := range sqlQueryFolders() {
		requireFolderListingAgrees(t, s, dir)
		requireRecursiveListingAgrees(t, s, dir)
	}
	sqlQueryShaOf(t, sqlQueryRun(t, s, sqlRecursiveListing, "d1/d2/d3/d4"), "after.txt")
}

func fillWithRowsThatNeverMove(t *testing.T, f *historyFixture, target int64) {
	t.Helper()
	if _, err := f.rf.sql.Exec("CREATE TABLE " + sqlQueryBallastTable + " (body BLOB)"); err != nil {
		t.Fatalf("create ballast table: %v", err)
	}
	for f.databaseBytes(t) < target {
		if _, err := f.rf.sql.Exec(fmt.Sprintf("INSERT INTO %s (body) VALUES (zeroblob(%d))", sqlQueryBallastTable, sqlQueryBallastRowBytes)); err != nil {
			t.Fatalf("add ballast: %v", err)
		}
	}
}

func treeRowsInRepoDB(t *testing.T, f *historyFixture, treeID string) int {
	t.Helper()
	var n int
	if err := f.rf.sql.QueryRow(fmt.Sprintf("SELECT count(*) FROM main.%s WHERE id = ?", f.tables.Trees), treeID).Scan(&n); err != nil {
		t.Fatalf("count tree rows: %v", err)
	}
	return n
}
