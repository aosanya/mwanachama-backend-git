package mwanachamagit

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const (
	repeatedFetchBranches       = 5
	repeatedFetchCommits        = 8
	repeatedFetchMessageBytes   = 300_000
	repeatedFetchBranchNameBase = "large-"
	repeatedFetchFileFormat     = "f%d-%d.txt"
)

func repeatedFetchMessage(branch, commit int) string {
	return fmt.Sprintf("big %d-%d %s", branch, commit, strings.Repeat("m", repeatedFetchMessageBytes))
}

func repeatedFetchSource(t *testing.T) transportSource {
	t.Helper()
	src := newTransportSource(t)
	for b := 0; b < repeatedFetchBranches; b++ {
		transportGit(t, src.WorkingCopy, "checkout", "-b", fmt.Sprintf("%s%d", repeatedFetchBranchNameBase, b), "main")
		for c := 0; c < repeatedFetchCommits; c++ {
			transportCommitLongMessage(t, src.WorkingCopy, fmt.Sprintf(repeatedFetchFileFormat, b, c), "x\n", repeatedFetchMessage(b, c))
		}
		transportGit(t, src.WorkingCopy, "push", "origin", fmt.Sprintf("%s%d", repeatedFetchBranchNameBase, b))
	}
	return src
}

func (f *historyFixture) leaveRoomOnlyForWhatTheMoveFrees(t *testing.T) {
	t.Helper()
	if _, err := f.rf.sql.Exec("CREATE TABLE unmovable (data BLOB)"); err != nil {
		t.Fatalf("create unmovable: %v", err)
	}
	for f.databaseBytes(t) < historyMoveDownToBytes {
		if _, err := f.rf.sql.Exec("INSERT INTO unmovable (data) VALUES (zeroblob(500000))"); err != nil {
			t.Fatalf("fill unmovable: %v", err)
		}
	}
	f.leaveNoFreeRoom(t)
}

func TestHistoryFetch_FetchesOneAfterTheOtherAreEachTakenWhenTheirCommitRowsPassTheRoomTheMoveFrees(t *testing.T) {
	keepCloneCopiesApart(t)
	f := importedHistoryFixture(t, repeatedFetchSource(t))
	f.leaveRoomOnlyForWhatTheMoveFrees(t)
	ctx := context.Background()
	var firstBranchID string

	for b := 0; b < repeatedFetchBranches; b++ {
		name := fmt.Sprintf("%s%d", repeatedFetchBranchNameBase, b)
		branch, err := f.rf.GetBranchByName(ctx, f.repoID, name)
		if err != nil {
			t.Fatalf("GetBranchByName %s: %v", name, err)
		}
		if b == 0 {
			firstBranchID = branch.ID
		}

		final := f.fetch(t, FetchBranchRequest{RepoID: f.repoID, BranchID: branch.ID})

		if final.Status != fetchJobStatusCompleted {
			t.Fatalf("fetch %d of %d (%s) status = %q (%s), want completed", b+1, repeatedFetchBranches, name, final.Status, final.ErrorMessage)
		}
		assertNamesNothingOfTheMove(t, "fetch job answer", final.ErrorMessage)
	}

	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file, so the fetched commit rows never moved")
	}
	log, err := f.rf.Log(ctx, firstBranchID, LogFilter{})
	if err != nil {
		t.Fatalf("Log of the first fetched branch: %v", err)
	}
	if want := repeatedFetchCommits + 2; len(log) != want {
		t.Errorf("Log of the first fetched branch has %d commits, want %d", len(log), want)
	}
}
