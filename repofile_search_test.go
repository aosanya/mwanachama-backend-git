package mwanachamagit

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRepoFileOpenedWithoutASearcherFindsAWordOfAFileItHolds(t *testing.T) {
	dir := t.TempDir()
	s, err := LoadSpec(filepath.Join("spec", "examples", "engineering.git.json"))
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	rf, err := OpenRepoFile(filepath.Join(dir, repoDatabaseName), s, nil, nil, nil)
	if err != nil {
		t.Fatalf("OpenRepoFile: %v", err)
	}
	t.Cleanup(func() { _ = rf.Close() })
	ctx := context.Background()
	repo, err := rf.InitRepo(ctx, CreateRepoRequest{Name: featureRepoName})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := rf.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v", err)
	}
	f := folderSearchRepo{rf: rf, dir: dir, main: branches[0]}
	f.write(t, folderSearchTestGuidePath, folderSearchTestGuideText, "add the guide")

	if got := pathsOfResults(f.search(t, "borehole", 0)); got != folderSearchTestGuidePath {
		t.Fatalf("a repository folder opened with no searcher must search its own files, got %q", got)
	}
}
