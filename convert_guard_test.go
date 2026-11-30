package mwanachamagit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func copyOfOldFile(t *testing.T, f oldRepositoryFile, name string) oldRepositoryFile {
	t.Helper()
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatalf("read %s: %v", f.path, err)
	}
	copied := f
	copied.path = filepath.Join(f.folder, name)
	if err := os.WriteFile(copied.path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", copied.path, err)
	}
	return withTheCatalogTheCommandBuilds(t, copied)
}

func foldersIn(t *testing.T, root string) []string {
	t.Helper()
	listed, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	var names []string
	for _, e := range listed {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestConvertRepositoryFile_ACopyOfAnAlreadyConvertedRepositoryIsRefusedAndNoSecondFolderIsMade(t *testing.T) {
	f := buildOldRepositoryFile(t)
	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("first ConvertRepositoryFile: %v", err)
	}
	copied := copyOfOldFile(t, f, "widgets-copy.db")
	foldersBefore := foldersIn(t, f.folder)
	entriesBefore, err := copied.catalog.List(context.Background())
	if err != nil {
		t.Fatalf("list catalog: %v", err)
	}

	_, err = convertOldFile(t, copied)

	if err == nil {
		t.Error("a copy of an already converted repository was converted into a second folder")
	} else {
		if !isUpToDate(err) {
			t.Errorf("err = %v, want ErrRepositoryUpToDate", err)
		}
		requireNoWordOfTheSplit(t, err, copied)
	}
	if foldersAfter := foldersIn(t, f.folder); !reflect.DeepEqual(foldersAfter, foldersBefore) {
		t.Errorf("folders = %v, want %v", foldersAfter, foldersBefore)
	}
	entriesAfter, err := copied.catalog.List(context.Background())
	if err != nil || !reflect.DeepEqual(entriesAfter, entriesBefore) {
		t.Errorf("catalog = %+v, %v, want %+v unchanged", entriesAfter, err, entriesBefore)
	}
}

func TestConvertRepositoryFile_ARunWhileAnotherRunHoldsTheAgencyFolderIsRefusedAndOneFolderIsMade(t *testing.T) {
	f := buildOldRepositoryFile(t)
	holding := make(chan struct{})
	release := make(chan struct{})
	first := make(chan error, 1)
	s := engineeringSpec(t)
	go func() {
		_, err := ConvertRepositoryFile(context.Background(), f.path, f.folder, f.catalog, s, holdAfterObjects(holding, release))
		first <- err
	}()
	<-holding

	_, err := convertOldFile(t, f)
	close(release)
	firstErr := <-first

	if err == nil {
		t.Error("a run started while another run held the agency folder reported success")
	} else {
		if !errors.Is(err, ErrAnotherCopyRunning) {
			t.Errorf("err = %v, want ErrAnotherCopyRunning", err)
		}
		requireNoWordOfTheSplit(t, err, f)
	}
	if firstErr != nil {
		t.Errorf("the run that held the agency folder failed: %v", firstErr)
	}
	if folders := foldersIn(t, f.folder); len(folders) != 1 {
		t.Errorf("folders = %v, want exactly one", folders)
	}
	if _, err := os.Lstat(filepath.Join(f.folder, agencyLockName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the agency folder is still held after both runs: %v", err)
	}
	entry := requireFolderEntry(t, f)
	if folders := foldersIn(t, f.folder); len(folders) == 1 && folders[0] != entry.FolderName {
		t.Errorf("folders = %v, want %s", folders, entry.FolderName)
	}
}

func holdAfterObjects(holding chan<- struct{}, release <-chan struct{}) ConvertOption {
	return func(c *converter) {
		c.afterObjects = func() error {
			holding <- struct{}{}
			<-release
			return nil
		}
	}
}

func isUpToDate(err error) bool {
	return errors.Is(err, ErrRepositoryUpToDate)
}
