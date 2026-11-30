package mwanachamagit

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const historyWritesAtTheCap = 100

func TestHistoryMoveThresholds_AreTheDesignedNumbers(t *testing.T) {
	checks := []struct {
		name      string
		got, want int64
	}{
		{"repoDatabaseMoveAtBytes", repoDatabaseMoveAtBytes, historyMoveAtBytes},
		{"repoDatabaseMoveDownToBytes", repoDatabaseMoveDownToBytes, historyMoveDownToBytes},
		{"historyFileMaxBytes", historyFileMaxBytes, databaseCapBytes},
		{"historyFilesMaxAttached", historyFilesMaxAttached, 10},
		{"historyProtectedDepth", historyProtectedDepth, 50},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

func TestHistoryMove_AWritePastTheMoveMarkLeavesTheRepositoryUnderTheLowMarkWithAHistoryFile(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillTo(t, historyFillOverBytes)

	written, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"})
	if err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}

	if size := f.databaseBytes(t); size > historyMoveDownToBytes {
		t.Errorf("repository index is %d bytes after a write past %d, want at most %d", size, historyMoveAtBytes, historyMoveDownToBytes)
	}
	if files := f.historyFiles(t); len(files) == 0 {
		t.Errorf("no history file beside %s after a write past %d bytes", filepath.Base(f.path), historyMoveAtBytes)
	}
	blob, err := f.rf.ReadFile(context.Background(), f.trigger.ID, "d.txt")
	if err != nil || blob.Content != "delta\n" {
		t.Errorf("ReadFile of the write that ran the move = %q, %v; want %q", blob.Content, err, "delta\n")
	}
	branch, err := f.rf.GetBranch(context.Background(), f.trigger.ID)
	if err != nil || branch.HeadCommitID != written.ID {
		t.Errorf("trigger head = %q, %v; want the write %q", branch.HeadCommitID, err, written.ID)
	}
}

func TestHistoryMove_AWriteJustUnderTheMoveMarkMovesNothing(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillTo(t, historyFillUnderBytes)
	before := f.fillerLinkCount(t)

	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"}); err != nil {
		t.Fatalf("WriteFile under the move mark: %v", err)
	}

	if files := f.historyFiles(t); len(files) != 0 {
		t.Errorf("history files %v after a write under %d bytes, want none", files, historyMoveAtBytes)
	}
	if after := f.fillerLinkCount(t); after != before {
		t.Errorf("%d link rows in the repository index after a write under the mark, want all %d", after, before)
	}
}

func TestHistoryMove_WritesIntoARepositoryAtItsCapAreAllTakenAndMoveOldRows(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillUntilRefused(t)

	var written models.Commit
	for i := 0; i < historyWritesAtTheCap; i++ {
		commit, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: fmt.Sprintf("d%03d.txt", i), Content: fmt.Sprintf("delta %d\n", i)})
		if err != nil {
			t.Fatalf("write %d into a repository at its cap answered %v, want every write taken", i+1, err)
		}
		written = commit
	}

	if size := f.databaseBytes(t); size > historyMoveDownToBytes {
		t.Errorf("repository index is %d bytes after the write, want at most %d", size, historyMoveDownToBytes)
	}
	if files := f.historyFiles(t); len(files) == 0 {
		t.Errorf("no history file after a write into a full repository")
	}
	log, err := f.rf.Log(context.Background(), f.trigger.ID, LogFilter{Limit: 1})
	if err != nil || len(log) != 1 || log[0].SHA != written.SHA {
		t.Errorf("Log of trigger after the write = %v, %v; want %s first", log, err, written.SHA)
	}
}

func TestHistoryMove_TheFillerLinkRowsLeaveTheRepositoryIndexAndLandInAHistoryFile(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillTo(t, historyFillOverBytes)
	filled := f.fillerLinkCount(t)

	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"}); err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}

	left := f.fillerLinkCount(t)
	if left >= filled {
		t.Fatalf("%d of %d old link rows still in the repository index after the move", left, filled)
	}
	inFiles := 0
	for _, path := range f.historyFiles(t) {
		inFiles += countRowsInFile(t, path, f)
	}
	if inFiles < filled-left {
		t.Errorf("history files hold %d rows, want at least the %d that left the repository index", inFiles, filled-left)
	}
}
