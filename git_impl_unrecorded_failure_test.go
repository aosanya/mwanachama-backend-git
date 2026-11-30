package mwanachamagit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

const storageWords = "relation sqlite gorm column constraint"

func refuseFailureRecords(t *testing.T, m *gitManager, table string) {
	t.Helper()
	refuse := func(tx *gorm.DB) {
		values, ok := tx.Statement.Dest.(map[string]any)
		if ok && tx.Statement.Table == table && values["status"] == "failed" {
			_ = tx.AddError(errors.New("relation git_jobs column status"))
		}
	}
	if err := m.db.Callback().Update().Before("gorm:update").Register("refuse_failure_record", refuse); err != nil {
		t.Fatalf("register refusal: %v", err)
	}
}

func waitUntilNoJobRuns(t *testing.T, running func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for running() {
		if time.Now().After(deadline) {
			t.Fatalf("the job goroutine did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertPlainFailure(t *testing.T, status, message string) {
	t.Helper()
	if status != "failed" {
		t.Errorf("job status = %q, want failed", status)
	}
	if strings.TrimSpace(message) == "" {
		t.Errorf("job error message is empty, want a plain sentence")
	}
	for _, word := range strings.Fields(storageWords) {
		if strings.Contains(strings.ToLower(message), word) {
			t.Errorf("job error message %q names storage (%q)", message, word)
		}
	}
	if strings.Contains(message, "git_jobs") {
		t.Errorf("job error message %q names a table", message)
	}
}

func TestAFetchJobWhoseFailureRecordCannotBeWrittenDoesNotStayRunning(t *testing.T) {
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

	read, err := m.GetFetchBranchStatus(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetFetchBranchStatus: %v", err)
	}
	assertPlainFailure(t, read.Status, read.ErrorMessage)
}

func TestAnImportJobWhoseFailureRecordCannotBeWrittenDoesNotStayRunning(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	refuseFailureRecords(t, m, m.tables.ImportJobs)

	job, err := m.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: t.TempDir() + "/no-such-source.git", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	waitUntilNoJobRuns(t, func() bool {
		importJobsMu.Lock()
		defer importJobsMu.Unlock()
		_, running := importJobs[job.ID]
		return running
	})

	read, err := m.GetImportStatus(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetImportStatus: %v", err)
	}
	assertPlainFailure(t, read.Status, read.ErrorMessage)
}
