package mwanachamagit

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func blobSHAAt(t *testing.T, f oldRepositoryFile, path string) string {
	t.Helper()
	m, db := openOldFileManager(t, f.path)
	defer closeOldFileManager(t, db)
	var shas []string
	if err := db.Table(m.tables.Blobs).Where("path = ?", path).Order("created_at").Pluck("sha", &shas).Error; err != nil || len(shas) == 0 {
		t.Fatalf("blob rows at %s: %v %v", path, shas, err)
	}
	return shas[0]
}

func rewriteOldBlobRows(t *testing.T, f oldRepositoryFile, sha string, fields map[string]any) {
	t.Helper()
	m, db := openOldFileManager(t, f.path)
	defer closeOldFileManager(t, db)
	if err := db.Table(m.tables.Blobs).Where("sha = ?", sha).Updates(fields).Error; err != nil {
		t.Fatalf("rewrite blob %s: %v", sha, err)
	}
}

func requireNoFolderRegistered(t *testing.T, f oldRepositoryFile) {
	t.Helper()
	entry, err := f.catalog.Lookup(context.Background(), f.repo.ID)
	if err != nil || entry.FileName != filepath.Base(f.path) || entry.FolderName != "" {
		t.Errorf("catalog entry = %+v, %v, want the old file's entry unchanged", entry, err)
	}
	listed, err := os.ReadDir(f.folder)
	if err != nil {
		t.Fatalf("read %s: %v", f.folder, err)
	}
	for _, e := range listed {
		if e.IsDir() {
			t.Errorf("folder %s was left beside the old file", e.Name())
		}
	}
}

func TestConvertRepositoryFile_ABlobChangedByHandIsRefusedNamingItsSHAAndNothingIsRegistered(t *testing.T) {
	f := buildOldRepositoryFile(t)
	sha := blobSHAAt(t, f, "docs/guide.md")
	forged := []byte("forged by hand\n")
	rewriteOldBlobRows(t, f, sha, map[string]any{"content": string(forged), "data": base64.StdEncoding.EncodeToString(forged)})

	_, err := convertOldFile(t, f)
	if err == nil {
		t.Fatal("a blob whose bytes do not hash to its SHA was taken")
	}
	if !errors.Is(err, ErrContentTampered) {
		t.Errorf("err = %v, want ErrContentTampered", err)
	}
	if !strings.Contains(err.Error(), sha) {
		t.Errorf("err = %q, want it to name %s", err, sha)
	}
	for _, word := range []string{f.folder, f.path, filepath.Base(f.path), repoDatabaseName, "objects", "segment", "convert", "attach", "ATTACH", "40,000,000", "40 MB"} {
		if strings.Contains(err.Error(), word) {
			t.Errorf("err = %q names %q", err, word)
		}
	}
	requireNoFolderRegistered(t, f)
}

func TestConvertRepositoryFile_ABlobWhoseBytesWereNeverStoredStaysAStubAndIsReadFromTheCloneAsBefore(t *testing.T) {
	transportRequireGit(t)
	ctx := context.Background()
	f := buildOldRepositoryFile(t)
	const content = "only on topic\n"
	sha := blobSHAAt(t, f, "notes/topic.md")
	clone := t.TempDir()
	transportGit(t, clone, "init", "--bare", "--quiet")
	written := exec.Command("git", "hash-object", "-w", "--stdin")
	written.Dir, written.Stdin = clone, strings.NewReader(content)
	if out, err := written.Output(); err != nil || strings.TrimSpace(string(out)) != sha {
		t.Fatalf("hash-object = %q, %v, want %s", out, err, sha)
	}
	rewriteOldBlobRows(t, f, sha, map[string]any{"content": "", "data": ""})
	m, db := openOldFileManager(t, f.path)
	if err := db.Table(m.tables.Repositories).Where("id = ?", f.repo.ID).Update("bare_clone_path", clone).Error; err != nil {
		t.Fatalf("set clone path: %v", err)
	}
	closeOldFileManager(t, db)

	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	entry := requireFolderEntry(t, f)
	rf := openConvertedFolder(t, f, entry)
	folder := rf.GitManager.(*gitManager)

	if _, err := folder.blobBytes.get(sha); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("stub %s in the folder's store: %v, want ErrObjectNotFound", sha, err)
	}
	var rows []models.Blob
	if err := folder.db.Table(folder.tables.Blobs).Where("sha = ?", sha).Find(&rows).Error; err != nil || len(rows) == 0 {
		t.Fatalf("stub rows = %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.Size != int64(len(content)) || row.Content != "" || row.Data != "" {
			t.Errorf("stub row = %+v, want size %d and no bytes", row, len(content))
		}
	}
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	read, err := rf.ReadFile(ctx, branchIDOf(t, branches, "topic"), "notes/topic.md")
	if err != nil || read.Content != content {
		t.Errorf("ReadFile of the stub = %+v, %v, want %q from the clone", read, err, content)
	}
}

func TestConvertRepositoryFile_AnEmptyFileIsNeitherAHashFailureNorAStubAndClonesAsEmpty(t *testing.T) {
	transportRequireGit(t)
	f := buildOldRepositoryFile(t)
	m, db := openOldFileManager(t, f.path)
	main, err := m.defaultBranch(context.Background(), f.repo.ID)
	if err != nil {
		t.Fatalf("default branch: %v", err)
	}
	empty := oldFileWriter{t: t, m: m, db: db, repo: f.repo}.write(main.ID, "keep/.gitkeep", "")
	closeOldFileManager(t, db)

	plan, err := InspectRepositoryFile(context.Background(), f.path, engineeringSpec(t))
	if err != nil || len(plan.HashFailures) != 0 || plan.Stubs != 0 {
		t.Errorf("plan = %+v, %v, want no hash failure and no stub", plan, err)
	}
	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	rf := openConvertedFolder(t, f, requireFolderEntry(t, f))
	clone := bareCloneOf(t, serveConvertedFolder(t, rf))
	if got := transportGit(t, clone, "rev-parse", "refs/heads/main"); got != empty.SHA {
		t.Errorf("main = %s in the clone, want %s", got, empty.SHA)
	}
	if got := transportGit(t, clone, "cat-file", "-s", "refs/heads/main:keep/.gitkeep"); got != "0" {
		t.Errorf("size of keep/.gitkeep = %s, want 0", got)
	}
	transportGit(t, clone, "fsck", "--full", "--strict")
}

func TestConvertRepositoryFile_EveryFileReadsBackWithTheSameEncodingSizeAndContentAsInTheOldFile(t *testing.T) {
	ctx := context.Background()
	f := buildOldRepositoryFile(t)
	m, db := openOldFileManager(t, f.path)
	oldBranches, err := m.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	before := map[string]models.Blob{}
	for _, branch := range oldBranches {
		files, err := m.allBlobsAtCommit(ctx, branch.HeadCommitID)
		if err != nil {
			t.Fatalf("files of %s: %v", branch.Name, err)
		}
		for _, file := range files {
			blob, err := m.ReadFile(ctx, branch.ID, file.Path)
			if err != nil {
				t.Fatalf("old ReadFile %s %s: %v", branch.Name, file.Path, err)
			}
			before[branch.Name+":"+file.Path] = blob
		}
	}
	closeOldFileManager(t, db)

	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	rf := openConvertedFolder(t, f, requireFolderEntry(t, f))
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	if len(before) == 0 {
		t.Fatal("the old file lists no files")
	}
	for key, want := range before {
		name, path, _ := strings.Cut(key, ":")
		got, err := rf.ReadFile(ctx, branchIDOf(t, branches, name), path)
		if err != nil {
			t.Errorf("ReadFile %s: %v", key, err)
			continue
		}
		if got.Content != want.Content || got.Encoding != want.Encoding || got.Size != want.Size {
			t.Errorf("%s reads back as encoding %q size %d, want encoding %q size %d with the same content", key, got.Encoding, got.Size, want.Encoding, want.Size)
		}
	}
}
