package mwanachamagit

import (
	"context"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

var deepFilePaths = []string{
	"top.txt",
	"one/f1.txt",
	"a/b/c/f3.txt",
	"a/b/c/d/f4.txt",
	"a/b/c/d/e/f/g/h/i/f9.txt",
}

const deepToolFilePath = "tool.txt"

func newDeepFileServer(t *testing.T) fileGitServer {
	t.Helper()
	transportRequireGit(t)
	rf, repo, mainBranch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, mainBranch.ID, []featureFile{{Path: "README.md", Content: "# widgets\n"}})
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return fileGitServer{rf: rf, repo: repo.ID, main: mainBranch.ID, url: srv.URL}
}

func pushDeepBranch(t *testing.T, s fileGitServer) string {
	t.Helper()
	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "deep")
	for _, path := range deepFilePaths {
		transportCommit(t, work, path, "content of "+path+"\n", "add "+path)
	}
	transportGit(t, work, "push", "origin", "deep")
	branch, err := s.rf.GetBranchByName(context.Background(), s.repo, "deep")
	if err != nil {
		t.Fatalf("GetBranchByName deep: %v", err)
	}
	return branch.ID
}

func toolWriteOnto(t *testing.T, s fileGitServer, branchID string) {
	t.Helper()
	if _, err := s.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: deepToolFilePath, Content: "tool\n"}); err != nil {
		t.Fatalf("WriteFile %s: %v", deepToolFilePath, err)
	}
}

func requireEveryDeepFileRead(t *testing.T, s fileGitServer, branchID string) {
	t.Helper()
	for _, path := range deepFilePaths {
		blob, err := s.rf.ReadFile(context.Background(), branchID, path)
		if err != nil {
			t.Errorf("ReadFile %s: %v", path, err)
			continue
		}
		if want := "content of " + path + "\n"; blob.Content != want {
			t.Errorf("ReadFile %s = %q, want %q", path, blob.Content, want)
		}
	}
}

func TestDeepFiles_EveryFileOfAPushedBranchIsReadable(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)

	requireEveryDeepFileRead(t, s, branchID)
}

func TestDeepFiles_EveryFileIsReadableAfterAToolWrite(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	requireEveryDeepFileRead(t, s, branchID)
	if _, err := s.rf.ReadFile(context.Background(), branchID, deepToolFilePath); err != nil {
		t.Errorf("ReadFile %s: %v", deepToolFilePath, err)
	}
}

func TestDeepFiles_ACloneAfterAToolWriteHasEveryFile(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	again := s.clone(t, "--branch", "deep")
	for _, path := range append([]string{deepToolFilePath, "README.md"}, deepFilePaths...) {
		if got := readCloned(t, again, path); got == "" {
			t.Errorf("clone %s is empty", path)
		}
	}
	for _, path := range deepFilePaths {
		if got, want := readCloned(t, again, path), "content of "+path+"\n"; got != want {
			t.Errorf("clone %s = %q, want %q", path, got, want)
		}
	}
}

func TestDeepFiles_ListDirectoryShowsFilesAtEveryDepth(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	cases := map[string][]string{
		"a/b/c/d":           {"e", "f4.txt"},
		"a/b/c/d/e/f/g/h/i": {"f9.txt"},
		"a/b/c":             {"d", "f3.txt"},
		"one":               {"f1.txt"},
	}
	for dir, want := range cases {
		entries, err := s.rf.ListDirectory(context.Background(), branchID, dir)
		if err != nil {
			t.Errorf("ListDirectory %s: %v", dir, err)
			continue
		}
		got := make([]string, 0, len(entries))
		for _, e := range entries {
			got = append(got, e.Name)
		}
		sort.Strings(got)
		if len(got) != len(want) {
			t.Errorf("ListDirectory %s = %v, want %v", dir, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("ListDirectory %s = %v, want %v", dir, got, want)
				break
			}
		}
	}
}

func TestDeepFiles_DiffAgainstTheDefaultBranchListsEveryAddedFile(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	diffs, err := s.rf.Diff(context.Background(), s.main, branchID)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	added := map[string]bool{}
	for _, d := range diffs {
		if d.Operation == "added" {
			added[d.Path] = true
		}
		if d.Operation == "deleted" {
			t.Errorf("Diff reports %s deleted", d.Path)
		}
	}
	for _, path := range append([]string{deepToolFilePath}, deepFilePaths...) {
		if !added[path] {
			t.Errorf("Diff does not list %s as added: %v", path, diffs)
		}
	}
}

func TestDeepFiles_KeywordSearchFindsAFileAtEveryDepth(t *testing.T) {
	s := newDeepFileServer(t)
	ctx := context.Background()
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	keyword, err := s.rf.CreateKeyword(ctx, CreateKeywordRequest{Name: "deep"})
	if err != nil {
		t.Fatalf("CreateKeyword: %v", err)
	}
	for _, path := range deepFilePaths {
		blob, err := s.rf.ReadFile(ctx, branchID, path)
		if err != nil {
			t.Errorf("ReadFile %s: %v", path, err)
			continue
		}
		if err := s.rf.CreateEdge(ctx, CreateEdgeRequest{
			BranchID:         branchID,
			FromEntityID:     blob.ID,
			RelationshipName: "tagged_with",
			ToEntityID:       keyword.ID,
		}); err != nil {
			t.Errorf("CreateEdge on %s: %v", path, err)
		}
	}

	result, err := s.rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: branchID, Keywords: []string{keyword.ID}})
	if err != nil {
		t.Fatalf("SearchByKeywords: %v", err)
	}
	found := map[string]bool{}
	for _, n := range result.Nodes {
		if p, ok := n.Properties["path"].(string); ok {
			found[p] = true
		}
	}
	for _, path := range deepFilePaths {
		if !found[path] {
			t.Errorf("SearchByKeywords does not return %s", path)
		}
	}
}

func TestDeepFiles_GraphQueryReturnsEveryFileOfTheBranch(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	result, err := s.rf.QueryGraph(context.Background(), QueryGraphRequest{BranchID: branchID, Limit: 100})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	found := map[string]bool{}
	for _, n := range result.Nodes {
		if p, ok := n.Properties["path"].(string); ok {
			found[p] = true
		}
	}
	for _, path := range append([]string{deepToolFilePath}, deepFilePaths...) {
		if !found[path] {
			t.Errorf("QueryGraph does not return %s", path)
		}
	}
}

func TestDeepFiles_MergingTheBranchBringsEveryFileToTheDefaultBranch(t *testing.T) {
	s := newDeepFileServer(t)
	ctx := context.Background()
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	if _, err := s.rf.MergeBranch(ctx, branchID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}

	requireEveryDeepFileRead(t, s, s.main)
	for _, path := range []string{deepToolFilePath, "README.md"} {
		if _, err := s.rf.ReadFile(ctx, s.main, path); err != nil {
			t.Errorf("ReadFile %s on the default branch: %v", path, err)
		}
	}
}

func TestDeepFiles_AFolderThatListsItselfDoesNotLoopTheWalk(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	m := transportManager(t, s.rf)
	branch, err := s.rf.GetBranch(context.Background(), branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	var head models.Commit
	if err := m.db.Table(m.tables.Commits).Where("id = ?", branch.HeadCommitID).First(&head).Error; err != nil {
		t.Fatalf("read head commit: %v", err)
	}
	headBlobs, err := m.allBlobsAtCommit(context.Background(), head.ID)
	if err != nil {
		t.Fatalf("allBlobsAtCommit: %v", err)
	}
	for _, b := range headBlobs {
		if err := m.db.Table(m.tables.TreeBlobs).Create(&models.TreeBlob{TreeID: head.TreeID, BlobID: b.ID}).Error; err != nil {
			t.Fatalf("link the root to %s as the shared manager does: %v", b.Path, err)
		}
	}
	loop := models.TreeSubtree{TreeID: head.TreeID, SubtreeID: head.TreeID}
	if err := m.db.Table(m.tables.TreeSubtrees).Create(&loop).Error; err != nil {
		t.Fatalf("link tree to itself: %v", err)
	}

	blobs, err := BlobsAtCommit(m.db, m.tables, head.ID)
	if err != nil {
		t.Fatalf("BlobsAtCommit: %v", err)
	}
	if want := len(deepFilePaths) + 1; len(blobs) != want {
		t.Errorf("BlobsAtCommit returned %d blobs, want %d", len(blobs), want)
	}
}
