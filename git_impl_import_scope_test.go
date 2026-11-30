package mwanachamagit

import (
	"context"
	"testing"
	"time"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func seedOtherRepositoryBranch(t *testing.T, m *gitManager, branchName string) (models.Repository, models.Branch) {
	t.Helper()
	ctx := context.Background()
	now := models.NowRFC3339()
	repo := models.Repository{Name: "other-repo", DefaultBranch: branchName, SourceURL: "other-source", CreatedAt: now, UpdatedAt: now}
	ensureID(&repo)
	if err := m.db.WithContext(ctx).Table(m.tables.Repositories).Create(&repo).Error; err != nil {
		t.Fatalf("create other repository: %v", err)
	}
	branch := models.Branch{Name: branchName, SHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", CreatedAt: now, UpdatedAt: now}
	branch.RepositoryID = repo.ID
	branch.Status = branchStatusFetched
	branch.SourceURL = "other-source"
	ensureID(&branch)
	if err := m.db.WithContext(ctx).Table(m.tables.Branches).Create(&branch).Error; err != nil {
		t.Fatalf("create other branch: %v", err)
	}
	return repo, branch
}

func runImportToEnd(t *testing.T, m *gitManager, req ImportRepoRequest) {
	t.Helper()
	ctx := context.Background()
	now := models.NowRFC3339()
	job := models.ImportJob{Name: req.Name, SourceURL: req.SourceURL, DefaultBranch: req.DefaultBranch, Status: importStatusPending, CreatedAt: now, UpdatedAt: now}
	ensureID(&job)
	if err := m.db.WithContext(ctx).Table(m.tables.ImportJobs).Create(&job).Error; err != nil {
		t.Fatalf("create import job: %v", err)
	}
	m.runImport(ctx, job.ID, req, req.DefaultBranch)
	final, err := m.GetImportStatus(ctx, job.ID)
	if err != nil {
		t.Fatalf("GetImportStatus: %v", err)
	}
	if final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
}

func waitForBranchStatus(t *testing.T, m *gitManager, repoID, name, status string) models.Branch {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var row models.Branch
		err := m.db.Table(m.tables.Branches).
			Where("repository_id = ? AND name = ? AND NOT deleted", repoID, name).First(&row).Error
		if err == nil && row.Status == status {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("branch %q of %s did not reach status %q (err=%v, status=%q)", name, repoID, status, err, row.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestImport_SharedDatabase_BranchOfAnotherRepositoryStaysUntouched(t *testing.T) {
	source := makeLocalGitSource(t)
	m := newTestManager(t)
	other, otherBranch := seedOtherRepositoryBranch(t, m, "master")

	runImportToEnd(t, m, ImportRepoRequest{Name: "imported-repo", SourceURL: source, DefaultBranch: "master"})

	var imported models.Repository
	if err := m.db.Table(m.tables.Repositories).Where("name = ?", "imported-repo").First(&imported).Error; err != nil {
		t.Fatalf("imported repository missing: %v", err)
	}
	var ownBranches int64
	if err := m.db.Table(m.tables.Branches).
		Where("repository_id = ? AND name = ? AND NOT deleted", imported.ID, "master").Count(&ownBranches).Error; err != nil {
		t.Fatalf("count imported branches: %v", err)
	}
	if ownBranches != 1 {
		t.Errorf("imported repository has %d master branches, want 1", ownBranches)
	}

	var after models.Branch
	if err := m.db.Table(m.tables.Branches).Where("id = ?", otherBranch.ID).First(&after).Error; err != nil {
		t.Fatalf("other branch missing: %v", err)
	}
	if after.RepositoryID != other.ID {
		t.Errorf("other branch moved to repository %q, want %q", after.RepositoryID, other.ID)
	}
	if after.SHA != otherBranch.SHA {
		t.Errorf("other branch sha = %q, want %q", after.SHA, otherBranch.SHA)
	}
	if after.SourceURL != otherBranch.SourceURL {
		t.Errorf("other branch source = %q, want %q", after.SourceURL, otherBranch.SourceURL)
	}
	if after.Status != otherBranch.Status {
		t.Errorf("other branch status = %q, want %q", after.Status, otherBranch.Status)
	}
	if after.HeadCommitID != otherBranch.HeadCommitID {
		t.Errorf("other branch head = %q, want %q", after.HeadCommitID, otherBranch.HeadCommitID)
	}

	waitForBranchStatus(t, m, imported.ID, "master", branchStatusFetched)
}
