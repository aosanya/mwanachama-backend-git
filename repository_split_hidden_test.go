package mwanachamagit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const splitHiddenOversizeBytes = 41_000_000

var splitWords = []string{"repo.db", "objects", "segment", "40 MB", "40,000,000", "40000000", "convert", "attach"}

func assertNamesNoSplit(t *testing.T, where, answer string, folders ...string) {
	t.Helper()
	lowered := strings.ToLower(answer)
	for _, word := range splitWords {
		if strings.Contains(lowered, strings.ToLower(word)) {
			t.Errorf("%s names %q of the repository split: %q", where, word, answer)
		}
	}
	for _, folder := range folders {
		if folder != "" && strings.Contains(answer, folder) {
			t.Errorf("%s names the folder %q: %q", where, folder, answer)
		}
	}
}

type splitHiddenFolder struct {
	fixture *routedGitFixture
	dir     string
	name    string
}

func newSplitHiddenFolder(t *testing.T) (splitHiddenFolder, string, string) {
	t.Helper()
	f := newRoutedGitFixture(t, 4)
	repo, main := f.initRepo(t, "harvest")
	f.writeAndMerge(t, repo, main, "plan.md", "plant in march\n")
	entries, err := os.ReadDir(f.folder)
	if err != nil || len(entries) != 1 {
		t.Fatalf("read repository folder: %v (%d entries)", err, len(entries))
	}
	name := entries[0].Name()
	return splitHiddenFolder{fixture: f, dir: filepath.Join(f.folder, name), name: name}, repo.ID, main.ID
}

func (s splitHiddenFolder) folders() []string {
	return []string{s.fixture.folder, s.dir, s.name}
}

func (s splitHiddenFolder) removeAfterClose(t *testing.T, file string) *RoutedGitManager {
	t.Helper()
	if err := s.fixture.manager.Close(); err != nil {
		t.Fatalf("close manager: %v", err)
	}
	if err := os.Remove(filepath.Join(s.dir, file)); err != nil {
		t.Fatalf("remove %s: %v", file, err)
	}
	return s.fixture.reopened(t)
}

func TestSmartHTTPAnswersPlainlyWhenTheRepositoryDatabaseIsGone(t *testing.T) {
	folder, repoID, _ := newSplitHiddenFolder(t)
	manager := folder.removeAfterClose(t, repoDatabaseName)
	srv := httptest.NewServer(manager.SmartHTTPHandler())
	t.Cleanup(srv.Close)

	for _, service := range []string{"git-upload-pack", "git-receive-pack"} {
		response, err := http.Get(srv.URL + "/harvest.git/info/refs?service=" + service)
		if err != nil {
			t.Fatalf("GET info/refs %s: %v", service, err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusInternalServerError {
			t.Errorf("info/refs %s = %d, want 500", service, response.StatusCode)
		}
		assertNamesNoSplit(t, "info/refs "+service, string(body), folder.folders()...)
	}

	_, err := manager.ListBranches(context.Background(), repoID)
	if !errors.Is(err, ErrRepoDatabaseMissing) {
		t.Fatalf("ListBranches = %v, want the missing database still found with errors.Is", err)
	}
	assertNamesNoSplit(t, "ListBranches", err.Error(), folder.folders()...)
}

func TestReadFileAnswersPlainlyWhenAnObjectsFileIsGone(t *testing.T) {
	folder, _, mainID := newSplitHiddenFolder(t)
	manager := folder.removeAfterClose(t, "objects-0001.db")

	_, err := manager.ReadFile(context.Background(), mainID, "plan.md")
	if !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("ReadFile = %v, want the missing file still found with errors.Is", err)
	}
	assertNamesNoSplit(t, "ReadFile", err.Error(), folder.folders()...)
}

func TestPushAnswersPlainlyWhenAnObjectsFileIsGone(t *testing.T) {
	transportRequireGit(t)
	folder, _, _ := newSplitHiddenFolder(t)
	srv := httptest.NewServer(folder.fixture.manager.SmartHTTPHandler())
	t.Cleanup(srv.Close)
	parent := t.TempDir()
	transportGit(t, parent, "clone", srv.URL+"/harvest.git", "work")
	work := filepath.Join(parent, "work")
	transportGit(t, work, "checkout", "-b", "topic")
	if err := os.WriteFile(filepath.Join(work, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatalf("write notes.md: %v", err)
	}
	transportGit(t, work, "add", "notes.md")
	transportGit(t, work, "commit", "-m", "notes")
	if err := os.Remove(filepath.Join(folder.dir, "objects-0001.db")); err != nil {
		t.Fatalf("remove the first store file: %v", err)
	}

	out, err := transportGitMayFail(work, "push", "origin", "topic")
	if err == nil {
		t.Fatalf("push with a store file gone succeeded:\n%s", out)
	}
	rejected := rejectedPushLine(out)
	if rejected == "" {
		t.Fatalf("push answer carries no rejected ref:\n%s", out)
	}
	assertNamesNoSplit(t, "push", rejected, folder.folders()...)
}

func rejectedPushLine(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "[remote rejected]") {
			return line
		}
	}
	return ""
}

func TestWriteFileAnswersPlainlyWhenAFileOutgrowsAnEmptyStore(t *testing.T) {
	s, err := LoadSpec(filepath.Join("spec", "examples", "engineering.git.json"))
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	dir := t.TempDir()
	rf, err := OpenRepoFile(filepath.Join(dir, repoDatabaseName), s, nil, nil, nil, WithMaxFileSize(64<<20))
	if err != nil {
		t.Fatalf("OpenRepoFile: %v", err)
	}
	t.Cleanup(func() { _ = rf.Close() })
	ctx := context.Background()
	repo, err := rf.InitRepo(ctx, CreateRepoRequest{Name: "harvest"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := rf.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v (%d branches)", err, len(branches))
	}
	content := strings.Repeat("plain words\n", splitHiddenOversizeBytes/12)

	_, err = rf.WriteFile(ctx, WriteFileRequest{BranchID: branches[0].ID, Path: "big.txt", Content: content})
	if !errors.Is(err, ErrObjectTooLarge) {
		t.Fatalf("WriteFile = %v, want the oversize object still found with errors.Is", err)
	}
	assertNamesNoSplit(t, "WriteFile", err.Error(), dir, filepath.Base(dir))
}

func TestOpenRepoFileAnswersPlainlyWhenItCannotOpen(t *testing.T) {
	s, err := LoadSpec(filepath.Join("spec", "examples", "engineering.git.json"))
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "never-made")
	_, err = OpenRepoFile(filepath.Join(dir, repoDatabaseName), s, nil, nil, nil)
	if err == nil {
		t.Fatal("OpenRepoFile in a folder that does not exist succeeded")
	}
	assertNamesNoSplit(t, "OpenRepoFile", err.Error(), dir, filepath.Dir(dir))
}
