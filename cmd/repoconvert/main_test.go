package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	git "github.com/aosanya/mwanachama-backend-git"
)

const (
	specPath    = "../../spec/examples/engineering.git.json"
	oldInstance = "oldinst"
)

var oldFileContents = map[string]string{
	"README.md":       "# widgets\n",
	"a/b/deep.txt":    "two folders down\n",
	"docs/guide.md":   "read me first\n",
	"docs/changes.md": "nothing yet\n",
}

type oldFile struct {
	agency   string
	path     string
	bytes    []byte
	modified time.Time
}

func buildOldFile(t *testing.T) oldFile {
	t.Helper()
	ctx := context.Background()
	agency := t.TempDir()
	path := filepath.Join(agency, "7b1c0e55-old.db")
	s, err := git.LoadSpec(specPath)
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	s.Instance = oldInstance
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open old file: %v", err)
	}
	handle, err := db.DB()
	if err != nil {
		t.Fatalf("old file handle: %v", err)
	}
	handle.SetMaxOpenConns(1)
	if err := git.Provision(db, s); err != nil {
		t.Fatalf("provision: %v", err)
	}
	m, err := git.NewGitManager(db, s, nil, nil, nil)
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	repo, err := m.InitRepo(ctx, git.CreateRepoRequest{Name: "widgets"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := m.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches = %v, %v", branches, err)
	}
	for name, content := range oldFileContents {
		if _, err := m.WriteFile(ctx, git.WriteFileRequest{BranchID: branches[0].ID, Path: name, Content: content}); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("close old file: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read old file: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat old file: %v", err)
	}
	return oldFile{agency: agency, path: path, bytes: raw, modified: info.ModTime()}
}

func (f oldFile) requireUntouched(t *testing.T, after string) {
	t.Helper()
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatalf("old file is gone %s: %v", after, err)
	}
	if !bytes.Equal(raw, f.bytes) {
		t.Errorf("old file bytes changed %s", after)
	}
	info, err := os.Stat(f.path)
	if err != nil || !info.ModTime().Equal(f.modified) {
		t.Errorf("old file modified time = %v, %v %s, want %v", info, err, after, f.modified)
	}
}

func (f oldFile) subfolders(t *testing.T) []string {
	t.Helper()
	listed, err := os.ReadDir(f.agency)
	if err != nil {
		t.Fatalf("read %s: %v", f.agency, err)
	}
	var names []string
	for _, e := range listed {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

func runCommand(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func fileContentBytes() int {
	total := 0
	for _, content := range oldFileContents {
		total += len(content)
	}
	return total
}

func TestRepoconvert_ADryRunReportsObjectsBytesAndObjectsFilesAndWritesNothing(t *testing.T) {
	f := buildOldFile(t)

	code, stdout, stderr := runCommand(t, "-spec", specPath, "--dry-run", f.path, f.agency)

	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	for _, want := range []string{
		fmt.Sprintf("blobs: %d\n", len(oldFileContents)),
		"stubs: 0\n",
		fmt.Sprintf("bytes: %d\n", fileContentBytes()),
		"objects files: 1\n",
		"hash failures: 0\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to contain %q", stdout, want)
		}
	}
	if !strings.Contains(stdout, "objects: ") || strings.Contains(stdout, "objects: 0\n") {
		t.Errorf("stdout = %q, want a nonzero object count", stdout)
	}
	if folders := f.subfolders(t); len(folders) != 0 {
		t.Errorf("a dry run left %v in the agency folder", folders)
	}
	f.requireUntouched(t, "after a dry run")
}

func TestRepoconvert_AConversionPrintsTheFolderAndTheSizeOfEveryFileAndKeepsTheOldFile(t *testing.T) {
	f := buildOldFile(t)

	code, stdout, stderr := runCommand(t, "-spec", specPath, f.path, f.agency)

	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	folders := f.subfolders(t)
	if len(folders) != 1 {
		t.Fatalf("folders = %v, want exactly one made", folders)
	}
	folder := filepath.Join(f.agency, folders[0])
	if !strings.Contains(stdout, "folder: "+folder+"\n") {
		t.Errorf("stdout = %q, want the folder %s", stdout, folder)
	}
	listed, err := os.ReadDir(folder)
	if err != nil || len(listed) < 2 {
		t.Fatalf("folder = %v, %v, want repo.db and an objects file", listed, err)
	}
	for _, e := range listed {
		info, err := e.Info()
		if err != nil {
			t.Fatalf("stat %s: %v", e.Name(), err)
		}
		if want := fmt.Sprintf("file: %s %d\n", e.Name(), info.Size()); !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
	f.requireUntouched(t, "after a conversion")
}

func (f oldFile) contentUnder(t *testing.T, folder string) map[string]string {
	t.Helper()
	listed, err := os.ReadDir(folder)
	if err != nil {
		t.Fatalf("read %s: %v", folder, err)
	}
	found := map[string]string{}
	for _, e := range listed {
		raw, err := os.ReadFile(filepath.Join(folder, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		found[e.Name()] = string(raw)
	}
	return found
}

func TestRepoconvert_ASecondRunIntoTheSameAgencyFolderFailsAndLeavesTheConvertedFolderAsItIs(t *testing.T) {
	f := buildOldFile(t)
	if code, _, stderr := runCommand(t, "-spec", specPath, f.path, f.agency); code != 0 {
		t.Fatalf("first run: exit = %d, stderr = %q", code, stderr)
	}
	folders := f.subfolders(t)
	if len(folders) != 1 {
		t.Fatalf("folders = %v, want exactly one made", folders)
	}
	folder := filepath.Join(f.agency, folders[0])
	if err := os.WriteFile(filepath.Join(folder, "saved-since"), []byte("saved since\n"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	before := f.contentUnder(t, folder)

	code, stdout, stderr := runCommand(t, "-spec", specPath, f.path, f.agency)

	if code != 1 {
		t.Errorf("second run: exit = %d, stdout = %q, want 1", code, stdout)
	}
	for _, want := range []string{git.ErrRepositoryUpToDate.Error(), f.path, f.agency} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if strings.Contains(stdout, "catalog entry to register") {
		t.Errorf("stdout = %q, want no entry to register", stdout)
	}
	if after := f.contentUnder(t, folder); !maps.Equal(after, before) {
		t.Errorf("the converted folder changed on the second run: %d files before, %d after", len(before), len(after))
	}
	if again := f.subfolders(t); !slices.Equal(again, folders) {
		t.Errorf("folders = %v, want %v", again, folders)
	}
	f.requireUntouched(t, "after a second run")
}

func TestRepoconvert_ArgumentsThatAreMissingAreRefusedWithUsageAndNothingIsRead(t *testing.T) {
	f := buildOldFile(t)
	for name, args := range map[string][]string{
		"no spec":      {f.path, f.agency},
		"no agency":    {"-spec", specPath, f.path},
		"no arguments": {},
	} {
		if code, _, stderr := runCommand(t, args...); code != 2 || !strings.Contains(stderr, "usage:") {
			t.Errorf("%s: exit = %d, stderr = %q, want 2 and the usage", name, code, stderr)
		}
	}
	if folders := f.subfolders(t); len(folders) != 0 {
		t.Errorf("a refused call left %v in the agency folder", folders)
	}
	f.requireUntouched(t, "after refused calls")
}

func TestRepoconvert_ACopyOfAnAlreadyConvertedOldFileFailsPrintsNoEntryAndMakesNoSecondFolder(t *testing.T) {
	f := buildOldFile(t)
	if code, _, stderr := runCommand(t, "-spec", specPath, f.path, f.agency); code != 0 {
		t.Fatalf("first run: exit = %d, stderr = %q", code, stderr)
	}
	folders := f.subfolders(t)
	copied := filepath.Join(f.agency, "widgets-copy.db")
	if err := os.WriteFile(copied, f.bytes, 0o644); err != nil {
		t.Fatalf("write copy: %v", err)
	}

	code, stdout, stderr := runCommand(t, "-spec", specPath, copied, f.agency)

	if code != 1 {
		t.Errorf("run on the copy: exit = %d, stdout = %q, want 1", code, stdout)
	}
	if !strings.Contains(stderr, git.ErrRepositoryUpToDate.Error()) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, git.ErrRepositoryUpToDate.Error())
	}
	if strings.Contains(stdout, "catalog entry to register") {
		t.Errorf("stdout = %q, want no entry to register", stdout)
	}
	if again := f.subfolders(t); !slices.Equal(again, folders) {
		t.Errorf("folders = %v, want %v", again, folders)
	}
}
