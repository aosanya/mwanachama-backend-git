package mwanachamagit

import (
	"context"
	"path/filepath"
	"testing"
)

func movePastTheMark(t *testing.T, f *historyFixture) {
	t.Helper()
	f.fillTo(t, historyFillOverBytes)
	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"}); err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Fatalf("no history file after a write past %d bytes, so nothing was moved to read back", historyMoveAtBytes)
	}
}

func TestHistoryReads_LogDiffReadFileAndListDirectoryAtOldCommitsAnswerAsBeforeTheMove(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillTo(t, historyFillUnderBytes)
	before := f.toolAnswers(t)

	movePastTheMark(t, f)

	requireSameAnswers(t, "after the move", before, f.toolAnswers(t))
	f.reopen(t)
	requireSameAnswers(t, "after the move and a reopen", before, f.toolAnswers(t))
}

func TestHistoryReads_ACloneAfterTheMoveCarriesEveryOldCommitAndFile(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	before := historyCloneAnswers(t, f.serve(t), f.commits)

	movePastTheMark(t, f)

	requireSameAnswers(t, "clone after the move", before, historyCloneAnswers(t, f.serve(t), f.commits))
}

func TestHistoryReads_AFetchIntoACloneMadeBeforeTheMoveBringsTheNewCommitAndKeepsTheOldOnes(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	url := f.serve(t)
	parent := t.TempDir()
	transportGit(t, parent, "clone", url, "copy")
	work := filepath.Join(parent, "copy")
	before := historyRemoteAnswers(work, f.commits)

	f.fillTo(t, historyFillOverBytes)
	written, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"})
	if err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file after a write past %d bytes", historyMoveAtBytes)
	}

	if out, err := transportGitMayFail(work, "fetch", "origin"); err != nil {
		t.Fatalf("git fetch after the move: %v\n%s", err, out)
	}
	if got, err := transportGitMayFail(work, "rev-parse", "origin/trigger"); err != nil || got != written.SHA {
		t.Errorf("origin/trigger after fetch = %q, %v; want %s", got, err, written.SHA)
	}
	requireSameAnswers(t, "fetch after the move", before, historyRemoteAnswers(work, f.commits))
}
