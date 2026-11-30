package mwanachamagit

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func sourceWithOversizedHistory(t *testing.T, branch string) string {
	t.Helper()
	transportRequireGit(t)
	bare := filepath.Join(t.TempDir(), "source.git")
	transportGit(t, t.TempDir(), "init", "--bare", "-b", "main", bare)
	work := filepath.Join(t.TempDir(), "work")
	transportGit(t, t.TempDir(), "init", "-b", "main", work)
	transportGit(t, work, "remote", "add", "origin", bare)
	transportCommit(t, work, "a.txt", "alpha\n", "first")
	transportGit(t, work, "push", "origin", "main")
	if branch != "main" {
		transportGit(t, work, "checkout", "-b", branch)
	}
	commitZeroFile(t, work, oversizedFileName, oversizedFileBytes)
	transportGit(t, work, "rm", oversizedFileName)
	transportGit(t, work, "commit", "-m", "drop "+oversizedFileName)
	transportGit(t, work, "push", "origin", branch)
	return bare
}

func branchSettled(t *testing.T, m *gitManager, repoID, name string) models.Branch {
	t.Helper()
	var row models.Branch
	waitTransport(t, "branch "+name, func() (bool, string) {
		got, err := m.GetBranchByName(context.Background(), repoID, name)
		if err != nil {
			return false, err.Error()
		}
		row = got
		return row.Status == branchStatusFetched || row.Status == branchStatusFetchFailed, row.Status
	})
	return row
}

func requireOversizedFileRefusal(t *testing.T, row models.Branch) {
	t.Helper()
	if row.Status != branchStatusFetchFailed || row.HeadCommitID != "" {
		t.Errorf("branch status = %q, head = %q, want fetch_failed and no head", row.Status, row.HeadCommitID)
	}
	if !strings.Contains(row.ErrorMessage, pushFileMessage) || !strings.Contains(row.ErrorMessage, oversizedFileName) {
		t.Errorf("error message = %q, want the file name and %q", row.ErrorMessage, pushFileMessage)
	}
}

func TestFileLimitHistory_AFetchOfABranchWhoseOlderCommitHeldAFileOverThirtyTwoMiBFailsAndKeepsNoHead(t *testing.T) {
	source := sourceWithOversizedHistory(t, "history")
	rf, m := newEmptyTransportFile(t)
	ctx := context.Background()
	job, err := rf.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: source, DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	if final := waitImportDone(t, rf, job.ID); final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	repo, err := rf.GetRepositoryByName(ctx, "imported")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	history, err := rf.GetBranchByName(ctx, repo.ID, "history")
	if err != nil {
		t.Fatalf("GetBranchByName history: %v", err)
	}

	fetch, err := rf.FetchBranch(ctx, FetchBranchRequest{RepoID: repo.ID, BranchID: history.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	final := waitFetchJobDone(t, rf, fetch.ID)

	if final.Status != fetchJobStatusFailed {
		t.Fatalf("fetch status = %q, want failed", final.Status)
	}
	if !strings.Contains(final.ErrorMessage, pushFileMessage) || !strings.Contains(final.ErrorMessage, oversizedFileName) {
		t.Errorf("error message = %q, want the file name and %q", final.ErrorMessage, pushFileMessage)
	}
	requireOversizedFileRefusal(t, branchSettled(t, m, repo.ID, "history"))
}

func TestFileLimitHistory_AnImportWhoseDefaultBranchOlderCommitHeldAFileOverThirtyTwoMiBFailsItsFirstFetch(t *testing.T) {
	source := sourceWithOversizedHistory(t, "main")
	rf, m := newEmptyTransportFile(t)
	ctx := context.Background()

	job, err := rf.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: source, DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	if final := waitImportDone(t, rf, job.ID); final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	repo, err := rf.GetRepositoryByName(ctx, "imported")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}

	requireOversizedFileRefusal(t, branchSettled(t, m, repo.ID, "main"))
}
