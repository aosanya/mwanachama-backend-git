package mwanachamagit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type oldFileState struct {
	bytes    []byte
	modified time.Time
}

func oldFileStateOf(t *testing.T, path string) oldFileState {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read old file: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat old file: %v", err)
	}
	return oldFileState{bytes: raw, modified: info.ModTime()}
}

func requireOldFileUnchanged(t *testing.T, path string, before oldFileState, after string) {
	t.Helper()
	now := oldFileStateOf(t, path)
	if !bytes.Equal(now.bytes, before.bytes) {
		t.Errorf("old file bytes changed %s", after)
	}
	if !now.modified.Equal(before.modified) {
		t.Errorf("old file modified time = %v %s, want %v", now.modified, after, before.modified)
	}
}

func requireOldEntryAndNoVisibleFolder(t *testing.T, f oldRepositoryFile) {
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
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			t.Errorf("folder %s was left where a repository is looked for", e.Name())
		}
	}
}

func requireNoWordOfTheSplit(t *testing.T, err error, f oldRepositoryFile) {
	t.Helper()
	for _, word := range []string{f.folder, f.path, filepath.Base(f.path), repoDatabaseName, "objects", "segment", "convert", "Convert", "attach", "ATTACH", "incoming", "40,000,000", "40 MB"} {
		if strings.Contains(err.Error(), word) {
			t.Errorf("err = %q names %q", err, word)
		}
	}
}

func TestConvertRepositoryFile_AConversionStoppedAfterTheObjectsRegistersNothingAndASecondRunSucceedsWithTheOldFileUntouched(t *testing.T) {
	f := buildOldRepositoryFile(t)
	before := oldFileStateOf(t, f.path)
	stop := errors.New("stopped after the objects were written")

	_, err := convertOldFile(t, f, failAfterObjects(stop))
	if err == nil {
		t.Fatal("a conversion stopped after the objects were written reported success")
	}
	if !errors.Is(err, ErrRepositoryCopyFailed) {
		t.Errorf("err = %v, want ErrRepositoryCopyFailed", err)
	}
	requireNoWordOfTheSplit(t, err, f)
	requireOldEntryAndNoVisibleFolder(t, f)
	requireOldFileUnchanged(t, f.path, before, "after the stopped run")

	converted, err := convertOldFile(t, f)
	if err != nil {
		t.Fatalf("second ConvertRepositoryFile: %v", err)
	}
	entry := requireFolderEntry(t, f)
	if converted.ID != f.repo.ID || converted.FolderName != entry.FolderName {
		t.Errorf("converted = %+v, want id %s in folder %s", converted, f.repo.ID, entry.FolderName)
	}
	requireOldFileUnchanged(t, f.path, before, "after the second run")
	listed, err := os.ReadDir(f.folder)
	if err != nil {
		t.Fatalf("read %s: %v", f.folder, err)
	}
	for _, e := range listed {
		if e.IsDir() && e.Name() != entry.FolderName {
			t.Errorf("folder %s was left beside the converted folder %s", e.Name(), entry.FolderName)
		}
	}

	rf := openConvertedFolder(t, f, entry)
	branches, err := rf.ListBranches(context.Background(), f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	got := map[string]string{}
	for _, b := range branches {
		got[b.Name] = b.SHA
	}
	for name, sha := range f.branches {
		if got[name] != sha {
			t.Errorf("branch %s = %q after the second run, want %q", name, got[name], sha)
		}
	}
	read, err := rf.ReadFile(context.Background(), branchIDOf(t, branches, "main"), "img/logo.bin")
	if err != nil || read.Size != storedBase64Size(oldFileBinaryBytes()) {
		t.Errorf("ReadFile img/logo.bin = size %d, %v, want %d", read.Size, err, storedBase64Size(oldFileBinaryBytes()))
	}
}

func TestConvertRepositoryFile_ARepositoryAlreadyRegisteredAsAFolderIsRefusedPlainlyAndNothingIsTouched(t *testing.T) {
	ctx := context.Background()
	f := buildOldRepositoryFile(t)
	before := oldFileStateOf(t, f.path)
	if err := f.catalog.Remove(ctx, f.repo.ID); err != nil {
		t.Fatalf("remove old entry: %v", err)
	}
	registered := RepositoryCatalogEntry{ID: f.repo.ID, Name: f.repo.Name, FolderName: "3c9a5d1e-folder", SizeBytes: 1}
	if err := f.catalog.Register(ctx, registered); err != nil {
		t.Fatalf("register folder entry: %v", err)
	}

	_, err := convertOldFile(t, f)
	if err == nil {
		t.Fatal("converting a repository already registered as a folder was taken")
	}
	if !errors.Is(err, ErrRepositoryUpToDate) {
		t.Errorf("err = %v, want ErrRepositoryUpToDate", err)
	}
	requireNoWordOfTheSplit(t, err, f)
	if strings.Contains(err.Error(), registered.FolderName) {
		t.Errorf("err = %q names the registered folder", err)
	}
	entry, lookupErr := f.catalog.Lookup(ctx, f.repo.ID)
	if lookupErr != nil || entry != registered {
		t.Errorf("catalog entry = %+v, %v, want %+v unchanged", entry, lookupErr, registered)
	}
	listed, readErr := os.ReadDir(f.folder)
	if readErr != nil {
		t.Fatalf("read %s: %v", f.folder, readErr)
	}
	for _, e := range listed {
		if e.IsDir() {
			t.Errorf("folder %s was made for a repository already registered", e.Name())
		}
	}
	requireOldFileUnchanged(t, f.path, before, "after the refused run")
}
