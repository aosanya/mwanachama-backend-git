package mwanachamagit

import (
	"context"
	"reflect"
	"testing"
)

func TestABranchMadeWithTheToolsIsAnsweredAsFetchedAndCopiesNothing(t *testing.T) {
	imp := importTransportSource(t)
	ctx := context.Background()
	made, err := imp.rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: imp.repo.ID, Name: "made-here", FromBranchID: imp.main.ID})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	before := logMessagesOf(t, imp.rf, made.ID)

	job, err := imp.rf.FetchBranch(ctx, FetchBranchRequest{RepoID: imp.repo.ID, BranchID: made.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}

	final := waitFetchJobDone(t, imp.rf, job.ID)
	if final.Status != fetchJobStatusCompleted {
		t.Errorf("fetch status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	after, err := imp.rf.GetBranch(ctx, made.ID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if after.Status != branchStatusFetched || after.HeadCommitID != made.HeadCommitID {
		t.Errorf("branch = %q head %q, want fetched and still at %q", after.Status, after.HeadCommitID, made.HeadCommitID)
	}
	if got := logMessagesOf(t, imp.rf, made.ID); !reflect.DeepEqual(got, before) {
		t.Errorf("history after the fetch = %q, want it unchanged %q", got, before)
	}
}
