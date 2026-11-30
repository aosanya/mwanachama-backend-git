package mwanachamagit

import (
	"context"
	"fmt"
	"testing"
)

func TestSQLQuery_BothQueriesStillAgreeAfterTheIndexRowsMovePastTheMoveMark(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	writeFeatureFiles(t, f.rf, f.trigger.ID, sqlQueryFiles())
	f.fillTo(t, historyFillOverBytes)
	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d1/d2/d3/d4/after.txt", Content: "after\n"}); err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}
	if files := f.historyFiles(t); len(files) == 0 {
		t.Fatalf("no history file after a write past the move mark, so nothing moved")
	}
	r := sqlQueryRepo{rf: f.rf, main: f.main, url: f.serve(t)}
	checkout := r.cloneInto(t, "--branch", "trigger")
	s := sqlQuerySource{rf: f.rf, branchID: f.trigger.ID, checkout: checkout}
	requireHeadTreeStaysInRepoDB(t, f, s)

	for _, dir := range sqlQueryFolders() {
		requireFolderListingAgrees(t, s, dir)
		requireRecursiveListingAgrees(t, s, dir)
	}
	if got := sqlQueryShaOf(t, sqlQueryRun(t, s, sqlRecursiveListing, "d1/d2/d3/d4"), "after.txt"); got == "" {
		t.Errorf("the file written by the move has no SHA")
	}
}

func requireHeadTreeStaysInRepoDB(t *testing.T, f *historyFixture, s sqlQuerySource) {
	t.Helper()
	head, err := f.rf.GetBranch(context.Background(), s.branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	var n int
	q := fmt.Sprintf("SELECT count(*) FROM main.%s c JOIN main.%s t ON t.id = c.tree_id WHERE c.id = ?", f.tables.Commits, f.tables.Trees)
	if err := f.rf.sql.QueryRow(q, head.HeadCommitID).Scan(&n); err != nil {
		t.Fatalf("count head tree rows: %v", err)
	}
	if n != 1 {
		t.Errorf("head commit %s has %d tree rows in repo.db, want 1", head.HeadCommitID, n)
	}
}
