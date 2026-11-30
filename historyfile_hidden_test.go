package mwanachamagit

import (
	"context"
	"path/filepath"
	"testing"
)

var lastResortWords = append(append([]string{}, historyMoveWords...), "file", "limit", " mb", "bytes")

func TestHistoryHidden_AnswersAroundAMoveNameNothingOfIt(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	f.fillTo(t, historyFillOverBytes)

	written, err := f.rf.WriteFile(ctx, WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"})
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file after a write past %d bytes, so there was no move to hide", historyMoveAtBytes)
	}

	answers := map[string]string{"write that ran the move": historyJSON(written, err)}
	for key, answer := range f.toolAnswers(t) {
		answers[key] = answer
	}
	branches, err := f.rf.ListBranches(ctx, f.repoID)
	answers["branches"] = historyJSON(branches, err)
	summaries, err := f.rf.ListRepositorySummaries(ctx)
	answers["repositories"] = historyJSON(summaries, err)
	repo, err := f.rf.GetRepository(ctx, f.repoID)
	answers["repository"] = historyJSON(repo, err)
	for where, answer := range answers {
		assertNamesNothingOfTheMove(t, where, answer)
	}
}

func TestHistoryHidden_APushIntoAFullRepositoryIsTakenAndItsAnswerNamesNothingOfTheSplit(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	parent := t.TempDir()
	transportGit(t, parent, "clone", f.serve(t), "copy")
	work := filepath.Join(parent, "copy")
	transportGit(t, work, "checkout", "-b", "pushed")
	tip := transportCommit(t, work, "e.txt", "epsilon\n", "add epsilon")
	f.fillUntilRefused(t)

	out, err := transportGitMayFail(work, "push", "origin", "pushed")

	if err != nil {
		t.Errorf("push into a full repository was refused: %v\n%s", err, out)
	}
	assertNamesNothingOfTheMove(t, "push answer", out)
	for _, word := range []string{"full", "limit", "40 mb"} {
		assertWordAbsent(t, "push answer", out, word)
	}
	branch, err := f.rf.GetBranchByName(context.Background(), f.repoID, "pushed")
	if err != nil || branch.SHA != tip {
		t.Errorf("pushed branch = %q, %v; want %s", branch.SHA, err, tip)
	}
	if size := f.databaseBytes(t); size > historyMoveDownToBytes {
		t.Errorf("repository index is %d bytes after a push into a full repository, want at most %d", size, historyMoveDownToBytes)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file after a push into a full repository")
	}
}

func TestHistoryHidden_TheLastResortAnswerNamesNoFileAndNoLimit(t *testing.T) {
	answer := ErrRepositoryFull.Error()
	for _, word := range lastResortWords {
		assertWordAbsent(t, "the last-resort answer", answer, word)
	}
}
