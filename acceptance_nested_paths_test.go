package mwanachamagit

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

type nestedStorage struct {
	name     string
	manager  GitManager
	repoID   string
	branchID string
	cloneURL string
}

var nestedFiles = []featureFile{
	{Path: "top.txt", Content: "top\n"},
	{Path: "one/f1.txt", Content: "one\n"},
	{Path: "a/b/other.txt", Content: "other\n"},
	{Path: "a/b/c/f3.txt", Content: "three\n"},
	{Path: "a/b/c/d/f4.txt", Content: "four\n"},
	{Path: "a/b/c/d/e/f/g/h/i/f9.txt", Content: "nine\n"},
}

func newSharedNestedStorage(t *testing.T) nestedStorage {
	t.Helper()
	ctx := context.Background()
	m := newTestManager(t)
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: "widgets"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := m.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v %v", branches, err)
	}
	return nestedStorage{name: "shared database", manager: m, repoID: repo.ID, branchID: branches[0].ID}
}

func newFolderNestedStorage(t *testing.T) nestedStorage {
	t.Helper()
	transportRequireGit(t)
	rf, repo, main := newFeatureRepo(t)
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return nestedStorage{name: "repository folder", manager: rf, repoID: repo.ID, branchID: main.ID, cloneURL: srv.URL}
}

func nestedStorages(t *testing.T) []nestedStorage {
	t.Helper()
	return []nestedStorage{newSharedNestedStorage(t), newFolderNestedStorage(t)}
}

func (s nestedStorage) write(t *testing.T, branchID, path, content, message string) {
	t.Helper()
	_, err := s.manager.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: path, Content: content, Message: message})
	if err != nil {
		t.Fatalf("%s: WriteFile %s: %v", s.name, path, err)
	}
}

func (s nestedStorage) fill(t *testing.T) {
	t.Helper()
	for _, f := range nestedFiles {
		s.write(t, s.branchID, f.Path, f.Content, "add "+f.Path)
	}
}

func (s nestedStorage) branch(t *testing.T, name string) string {
	t.Helper()
	b, err := s.manager.CreateBranch(context.Background(), CreateBranchRequest{RepositoryID: s.repoID, Name: name})
	if err != nil {
		t.Fatalf("%s: CreateBranch %s: %v", s.name, name, err)
	}
	return b.ID
}

func (s nestedStorage) listed(t *testing.T, branchID, dir string) []FileEntry {
	t.Helper()
	entries, err := s.manager.ListDirectory(context.Background(), branchID, dir)
	if err != nil {
		t.Fatalf("%s: ListDirectory %q: %v", s.name, dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries
}

func TestNestedPaths_ReadFileFindsEveryDepth(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.fill(t)
		for _, f := range nestedFiles {
			blob, err := s.manager.ReadFile(context.Background(), s.branchID, f.Path)
			if err != nil {
				t.Errorf("%s: ReadFile %s: %v", s.name, f.Path, err)
				continue
			}
			if blob.Content != f.Content || blob.Path != f.Path || blob.Size != int64(len(f.Content)) {
				t.Errorf("%s: ReadFile %s = content %q path %q size %d", s.name, f.Path, blob.Content, blob.Path, blob.Size)
			}
		}
	}
}

func TestNestedPaths_ReadFileRefusesAFolderAndAMissingPath(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.fill(t)
		for _, path := range []string{"a", "a/b/c", "missing.txt", "a/b/c/missing.txt", "top.txt/inside", "a/b/c/d/e/f/g/h/i/f9.txt/x"} {
			if _, err := s.manager.ReadFile(context.Background(), s.branchID, path); !errors.Is(err, ErrFileNotFound) {
				t.Errorf("%s: ReadFile %q = %v, want ErrFileNotFound", s.name, path, err)
			}
		}
	}
}

func TestNestedPaths_ListDirectoryShowsOneLevelAtEveryDepth(t *testing.T) {
	want := map[string][]FileEntry{
		"":                  {{Name: "a", Path: "a", IsDir: true}, {Name: "one", Path: "one", IsDir: true}, {Name: "top.txt", Path: "top.txt", Size: 4}},
		"a":                 {{Name: "b", Path: "a/b", IsDir: true}},
		"a/b":               {{Name: "c", Path: "a/b/c", IsDir: true}, {Name: "other.txt", Path: "a/b/other.txt", Size: 6}},
		"a/b/c/d/e/f/g/h/i": {{Name: "f9.txt", Path: "a/b/c/d/e/f/g/h/i/f9.txt", Size: 5}},
	}
	for _, s := range nestedStorages(t) {
		s.fill(t)
		for dir, entries := range want {
			if got := s.listed(t, s.branchID, dir); !reflect.DeepEqual(got, entries) {
				t.Errorf("%s: ListDirectory %q = %+v, want %+v", s.name, dir, got, entries)
			}
		}
	}
}

func TestNestedPaths_ListDirectoryRefusesAMissingFolderAndAFile(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.fill(t)
		for _, dir := range []string{"nope", "a/nope", "top.txt", "a/b/c/f3.txt"} {
			if _, err := s.manager.ListDirectory(context.Background(), s.branchID, dir); !errors.Is(err, ErrFileNotFound) {
				t.Errorf("%s: ListDirectory %q = %v, want ErrFileNotFound", s.name, dir, err)
			}
		}
	}
}

func TestNestedPaths_DiffNamesEveryAddedModifiedAndDeletedPath(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.fill(t)
		feature := s.branch(t, "feature")
		s.write(t, feature, "a/b/c/d/new.txt", "new\n", "add new")
		s.write(t, feature, "top.txt", "changed\n", "change top")
		deleted, err := s.manager.DeleteFile(context.Background(), DeleteFileRequest{BranchID: feature, Path: "a/b/other.txt"})
		if err != nil || deleted.SHA == "" {
			t.Fatalf("%s: DeleteFile: %v", s.name, err)
		}
		diffs, err := s.manager.Diff(context.Background(), s.branchID, feature)
		if err != nil {
			t.Fatalf("%s: Diff: %v", s.name, err)
		}
		want := []FileDiff{
			{Path: "a/b/c/d/new.txt", Operation: "added"},
			{Path: "a/b/other.txt", Operation: "deleted"},
			{Path: "top.txt", Operation: "modified"},
		}
		if !reflect.DeepEqual(diffs, want) {
			t.Errorf("%s: Diff = %+v, want %+v", s.name, diffs, want)
		}
	}
}

func TestNestedPaths_LogByPathListsOnlyTheCommitsThatChangedIt(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.fill(t)
		s.write(t, s.branchID, "a/b/c/f3.txt", "three again\n", "change f3")
		s.write(t, s.branchID, "top.txt", "top again\n", "change top")
		s.write(t, s.branchID, "a/b/c/f3.txt", "three once more\n", "change f3 again")

		entries, err := s.manager.Log(context.Background(), s.branchID, LogFilter{Path: "a/b/c/f3.txt"})
		if err != nil {
			t.Fatalf("%s: Log: %v", s.name, err)
		}
		var got []string
		for _, e := range entries {
			got = append(got, e.Message)
		}
		want := []string{"change f3 again", "change f3", "add a/b/c/f3.txt"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Log a/b/c/f3.txt = %v, want %v", s.name, got, want)
		}
		deep, err := s.manager.Log(context.Background(), s.branchID, LogFilter{Path: "a/b/c/d/e/f/g/h/i/f9.txt"})
		if err != nil || len(deep) != 1 || deep[0].Message != "add a/b/c/d/e/f/g/h/i/f9.txt" {
			t.Errorf("%s: Log of the 9-deep file = %+v, %v", s.name, deep, err)
		}
	}
}

func TestNestedPaths_MergingTwoBranchesKeepsEveryFile(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.fill(t)
		first := s.branch(t, "first")
		second := s.branch(t, "second")
		s.write(t, first, "x/y/z/one.txt", "one\n", "first work")
		s.write(t, second, "x/y/w/two.txt", "two\n", "second work")
		s.write(t, second, "a/b/c/f3.txt", "three by second\n", "second edits f3")
		for _, id := range []string{first, second} {
			if _, err := s.manager.MergeBranch(context.Background(), id); err != nil {
				t.Fatalf("%s: MergeBranch %s: %v", s.name, id, err)
			}
		}
		want := map[string]string{"x/y/z/one.txt": "one\n", "x/y/w/two.txt": "two\n", "a/b/c/f3.txt": "three by second\n", "top.txt": "top\n", "a/b/c/d/e/f/g/h/i/f9.txt": "nine\n"}
		for path, content := range want {
			blob, err := s.manager.ReadFile(context.Background(), s.branchID, path)
			if err != nil || blob.Content != content {
				t.Errorf("%s: after the merges ReadFile %s = %q, %v", s.name, path, blob.Content, err)
			}
		}
		if got := s.listed(t, s.branchID, "x/y"); len(got) != 2 || got[0].Name != "w" || got[1].Name != "z" {
			t.Errorf("%s: ListDirectory x/y = %+v", s.name, got)
		}
	}
}

func TestNestedPaths_ACloneOfARepositoryFolderHasEveryFileAfterMerges(t *testing.T) {
	s := newFolderNestedStorage(t)
	s.fill(t)
	feature := s.branch(t, "feature")
	s.write(t, feature, "x/y/z/one.txt", "one\n", "feature work")
	if _, err := s.manager.MergeBranch(context.Background(), feature); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
	s.write(t, s.branchID, "a/b/c/d/after.txt", "after\n", "after the merge")

	dir := filepath.Join(t.TempDir(), "copy")
	transportGit(t, filepath.Dir(dir), "clone", s.cloneURL, "copy")
	for _, f := range append([]featureFile{{Path: "x/y/z/one.txt", Content: "one\n"}, {Path: "a/b/c/d/after.txt", Content: "after\n"}}, nestedFiles...) {
		if got := readCloned(t, dir, f.Path); got != f.Content {
			t.Errorf("clone %s = %q, want %q", f.Path, got, f.Content)
		}
	}
	transportGit(t, dir, "fsck", "--full", "--strict")
}
