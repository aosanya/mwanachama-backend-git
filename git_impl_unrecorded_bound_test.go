package mwanachamagit

import (
	"context"
	"fmt"
	"testing"
)

const unrecordedNotesWritten = 10_000

func readUnrecordedClosure(jobID string) string {
	status := fetchJobStatusRunning
	message := ""
	applyUnrecordedClosure(jobID, &status, &message)
	return status
}

func TestTheNotesOfFailuresThatCouldNotBeRecordedAreCappedAndTheOldestIsDropped(t *testing.T) {
	for i := 0; i < unrecordedNotesWritten; i++ {
		rememberUnrecordedClosure(fmt.Sprintf("capped-job-%05d", i), fetchJobStatusFailed, "plain")
	}

	if got := readUnrecordedClosure("capped-job-00000"); got != fetchJobStatusRunning {
		t.Errorf("the oldest of %d notes still reads %q, want it dropped", unrecordedNotesWritten, got)
	}
	newest := fmt.Sprintf("capped-job-%05d", unrecordedNotesWritten-1)
	if got := readUnrecordedClosure(newest); got != fetchJobStatusFailed {
		t.Errorf("the newest note reads %q, want %q", got, fetchJobStatusFailed)
	}
}

func TestTheNotesOfADeletedRepositoryAreDropped(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: "widgets"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branch, err := m.CreateBranch(ctx, CreateBranchRequest{RepositoryID: repo.ID, Name: "topic"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	refuseFailureRecords(t, m, m.tables.FetchBranchJobs)
	job, err := m.FetchBranch(ctx, FetchBranchRequest{RepoID: repo.ID, BranchID: branch.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	waitUntilNoJobRuns(t, func() bool {
		fetchJobsMu.Lock()
		defer fetchJobsMu.Unlock()
		_, running := fetchJobs[job.ID]
		return running
	})
	if got := readUnrecordedClosure(job.ID); got != fetchJobStatusFailed {
		t.Fatalf("before the delete the note reads %q, want %q", got, fetchJobStatusFailed)
	}

	if err := m.DeleteRepo(ctx, repo.ID); err != nil {
		t.Fatalf("DeleteRepo: %v", err)
	}

	if got := readUnrecordedClosure(job.ID); got != fetchJobStatusRunning {
		t.Errorf("after the delete the note still reads %q, want it dropped", got)
	}
}
