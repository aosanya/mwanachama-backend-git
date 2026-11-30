package mwanachamagit

import (
	"context"
	"errors"
	"testing"
)

func fetchFeatureAfterSaving(t *testing.T, imp importedTransport) {
	t.Helper()
	job, err := imp.rf.FetchBranch(context.Background(), FetchBranchRequest{RepoID: imp.repo.ID, BranchID: imp.feature.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	final := waitFetchJobDone(t, imp.rf, job.ID)
	if final.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
}

func TestAFileSavedBeforeABranchIsFetchedGetsTheFetchedHistoryUnderIt(t *testing.T) {
	imp := importTransportSource(t)
	saveFile(t, imp, "tool.txt", "tool\n", "saved before fetching")

	fetchFeatureAfterSaving(t, imp)

	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA)
	assertBranchReads(t, imp.rf, imp.feature.ID, map[string]string{"c.txt": "gamma\n", "tool.txt": "tool\n"})
	messages := logMessagesOf(t, imp.rf, imp.feature.ID)
	if len(messages) == 0 || messages[0] != "saved before fetching" {
		t.Errorf("newest commit messages = %q, want the save on top of the fetched history", messages)
	}
}

func TestAFileSavedBeforeABranchIsFetchedWinsOverTheFetchedFileOfTheSamePath(t *testing.T) {
	imp := importTransportSource(t)
	saveFile(t, imp, "c.txt", "saved\n", "saved c")

	fetchFeatureAfterSaving(t, imp)

	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA)
	assertBranchReads(t, imp.rf, imp.feature.ID, map[string]string{"c.txt": "saved\n"})
}

func TestABranchFetchedAfterASaveIsNotFetchedAgain(t *testing.T) {
	imp := importTransportSource(t)
	saveFile(t, imp, "tool.txt", "tool\n", "saved before fetching")
	fetchFeatureAfterSaving(t, imp)
	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA)
	before := logMessagesOf(t, imp.rf, imp.feature.ID)

	_, err := imp.rf.FetchBranch(context.Background(), FetchBranchRequest{RepoID: imp.repo.ID, BranchID: imp.feature.ID})
	if !errors.Is(err, ErrBranchAlreadyFetched) {
		t.Errorf("second FetchBranch: %v, want ErrBranchAlreadyFetched", err)
	}
	after := logMessagesOf(t, imp.rf, imp.feature.ID)
	if len(after) != len(before) {
		t.Errorf("history after the second fetch = %q, want %q", after, before)
	}
}
