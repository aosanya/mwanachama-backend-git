package mwanachamagit

import (
	"context"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func convertOldFile(t *testing.T, f oldRepositoryFile, opts ...ConvertOption) (ConvertedRepository, error) {
	t.Helper()
	return ConvertRepositoryFile(context.Background(), f.path, f.folder, f.catalog, engineeringSpec(t), opts...)
}

func TestConvertRepositoryFile_EveryBranchClonesFromTheFolderWithTheSameCommitsTreesAndFileBytes(t *testing.T) {
	transportRequireGit(t)
	f := buildOldRepositoryFile(t)
	reference := referenceRepositoryOf(t, f)

	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	entry := requireFolderEntry(t, f)
	rf := openConvertedFolder(t, f, entry)
	clone := bareCloneOf(t, serveConvertedFolder(t, rf))
	transportGit(t, clone, "fsck", "--full", "--strict")

	for _, name := range sortedBranchNames(f.branches) {
		if got := transportGit(t, clone, "rev-parse", "refs/heads/"+name); got != f.branches[name] {
			t.Errorf("branch %s = %s in the clone, want %s", name, got, f.branches[name])
		}
		requireSameObjectsAt(t, clone, reference, "refs/heads/"+name)
	}
	if got, want := transportGit(t, clone, "rev-parse", "refs/tags/"+f.tag), transportGit(t, reference, "rev-parse", "refs/tags/"+f.tag); got != want {
		t.Errorf("tag %s = %s in the clone, want %s", f.tag, got, want)
	}
	if got := transportGit(t, clone, "rev-list", "--count", "--merges", "refs/heads/main"); got != "1" {
		t.Errorf("merge commits on main = %s, want 1", got)
	}
}

func TestConvertRepositoryFile_KeepsTheRepositoryBranchesTagsMergeRequestsKeywordsAndLinks(t *testing.T) {
	f := buildOldRepositoryFile(t)
	ctx := context.Background()

	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	entry := requireFolderEntry(t, f)
	if entry.ID != f.repo.ID || entry.Name != f.repo.Name {
		t.Errorf("entry = %+v, want id %s and name %s", entry, f.repo.ID, f.repo.Name)
	}
	rf := openConvertedFolder(t, f, entry)
	m := rf.GitManager.(*gitManager)

	repo, err := rf.GetRepository(ctx, f.repo.ID)
	if err != nil || repo.Name != f.repo.Name || repo.DefaultBranch != f.repo.DefaultBranch {
		t.Fatalf("GetRepository = %+v, %v", repo, err)
	}
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	got := map[string]string{}
	for _, b := range branches {
		got[b.Name] = b.SHA
	}
	for name, sha := range f.branches {
		if got[name] != sha {
			t.Errorf("branch %s = %q, want %q", name, got[name], sha)
		}
	}
	if len(got) != len(f.branches) {
		t.Errorf("branches = %v, want %v", got, f.branches)
	}

	tags, err := rf.ListTags(ctx, f.repo.ID)
	if err != nil || len(tags) != 1 || tags[0].Name != f.tag || tags[0].SHA != f.branches["main"] || tags[0].Message != "first release" {
		t.Errorf("ListTags = %+v, %v", tags, err)
	} else {
		var commit models.Commit
		if err := m.db.Table(m.tables.Commits).Where("id = ?", tags[0].CommitID).First(&commit).Error; err != nil || commit.SHA != tags[0].SHA {
			t.Errorf("tag commit %s = %+v, %v", tags[0].CommitID, commit, err)
		}
	}

	requests, err := rf.ListMergeRequests(ctx, MergeRequestFilter{RepositoryID: f.repo.ID})
	if err != nil || len(requests) != 1 || requests[0].Title != "topic into main" || requests[0].SourceBranchName != "topic" {
		t.Errorf("ListMergeRequests = %+v, %v", requests, err)
	}
	keyword, err := rf.GetKeyword(ctx, f.keyword)
	if err != nil || keyword.Name != "design" {
		t.Errorf("GetKeyword = %+v, %v", keyword, err)
	}

	var tagged []models.BlobKeywordTag
	if err := m.db.Table(m.tables.BlobKeywordTags).Find(&tagged).Error; err != nil || len(tagged) != 1 {
		t.Fatalf("keyword tags = %+v, %v", tagged, err)
	}
	requireBlobRowAt(t, m, tagged[0].BlobID, "a/b/c/d/deep.txt")
	var links []models.BlobReference
	if err := m.db.Table(m.tables.BlobReferences).Find(&links).Error; err != nil || len(links) != 1 {
		t.Fatalf("references = %+v, %v", links, err)
	}
	requireBlobRowAt(t, m, links[0].FromBlobID, "notes/topic.md")
	requireBlobRowAt(t, m, links[0].ToBlobID, "a/b/c/d/deep.txt")

	read, err := rf.ReadFile(ctx, branchIDOf(t, branches, "topic"), "a/b/c/d/e/deeper.txt")
	if err != nil || read.Content != "five folders down\n" {
		t.Errorf("ReadFile deeper.txt = %+v, %v", read, err)
	}
}

func requireBlobRowAt(t *testing.T, m *gitManager, id, path string) {
	t.Helper()
	var row models.Blob
	if err := m.db.Table(m.tables.Blobs).Where("id = ?", id).First(&row).Error; err != nil {
		t.Errorf("blob row %s: %v", id, err)
		return
	}
	if row.Path != path {
		t.Errorf("blob row %s is at %q, want %q", id, row.Path, path)
	}
}

func branchIDOf(t *testing.T, branches []models.Branch, name string) string {
	t.Helper()
	for _, b := range branches {
		if b.Name == name {
			return b.ID
		}
	}
	t.Fatalf("no branch %s", name)
	return ""
}
