package mwanachamagit

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	savedPath    = "notes/saved-after.md"
	savedContent = "saved after the first run\n"
)

type runStopped struct{}

type stopPoint int

const (
	stopBeforeEntryRemoved stopPoint = iota
	stopBeforeEntryRegistered
	stopAfterEntryRegistered
)

type catalogThatStops struct {
	RepositoryCatalog
	at stopPoint
}

func (c catalogThatStops) Remove(ctx context.Context, id string) error {
	if c.at == stopBeforeEntryRemoved {
		panic(runStopped{})
	}
	return c.RepositoryCatalog.Remove(ctx, id)
}

func (c catalogThatStops) Register(ctx context.Context, entry RepositoryCatalogEntry) error {
	if c.at == stopBeforeEntryRegistered {
		panic(runStopped{})
	}
	err := c.RepositoryCatalog.Register(ctx, entry)
	if c.at == stopAfterEntryRegistered {
		panic(runStopped{})
	}
	return err
}

type catalogThatRefusesFolders struct{ RepositoryCatalog }

func (c catalogThatRefusesFolders) Register(ctx context.Context, entry RepositoryCatalogEntry) error {
	if entry.FolderName != "" {
		return errors.New("the catalog is closed")
	}
	return c.RepositoryCatalog.Register(ctx, entry)
}

func stopAfterObjects() ConvertOption {
	return func(c *converter) {
		c.afterObjects = func() error { panic(runStopped{}) }
	}
}

func requireRunStops(t *testing.T, run func()) {
	t.Helper()
	defer func() {
		t.Helper()
		switch got := recover(); got.(type) {
		case runStopped:
		case nil:
			t.Fatal("the run was not stopped")
		default:
			panic(got)
		}
	}()
	run()
}

func withTheCatalogTheCommandBuilds(t *testing.T, f oldRepositoryFile) oldRepositoryFile {
	t.Helper()
	catalog := NewMemoryRepositoryCatalog()
	entry := RepositoryCatalogEntry{ID: f.repo.ID, Name: f.repo.Name, FileName: filepath.Base(f.path), SizeBytes: oldFileSize(t, f.path)}
	if err := catalog.Register(context.Background(), entry); err != nil {
		t.Fatalf("register old file: %v", err)
	}
	f.catalog = catalog
	return f
}

func folderNameFor(f oldRepositoryFile) string {
	return strings.TrimSuffix(filepath.Base(f.path), repositoryFileSuffix)
}

func convertedFolderPath(f oldRepositoryFile) string {
	return filepath.Join(f.folder, folderNameFor(f))
}

func convertUntilTheCatalogStops(t *testing.T, f oldRepositoryFile, at stopPoint) {
	t.Helper()
	requireRunStops(t, func() {
		_, _ = ConvertRepositoryFile(context.Background(), f.path, f.folder, catalogThatStops{f.catalog, at}, engineeringSpec(t))
	})
}

func everythingUnder(t *testing.T, root string) map[string]oldFileState {
	t.Helper()
	found := map[string]oldFileState{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			found[path+string(filepath.Separator)] = oldFileState{}
			return nil
		}
		found[path] = oldFileStateOf(t, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return found
}

func requireNothingChangedUnder(t *testing.T, root string, before map[string]oldFileState) {
	t.Helper()
	now := everythingUnder(t, root)
	for path, was := range before {
		is, kept := now[path]
		if !kept {
			t.Errorf("%s is gone", path)
			continue
		}
		if !reflect.DeepEqual(is, was) {
			t.Errorf("%s changed", path)
		}
	}
	for path := range now {
		if _, known := before[path]; !known {
			t.Errorf("%s appeared", path)
		}
	}
}

func saveIntoFolder(t *testing.T, f oldRepositoryFile, folder string) {
	t.Helper()
	ctx := context.Background()
	rf, err := OpenRepoFile(filepath.Join(folder, repoDatabaseName), engineeringSpec(t), nil, nil, nil)
	if err != nil {
		t.Fatalf("open %s: %v", folder, err)
	}
	defer func() { _ = rf.Close() }()
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	if _, err := rf.WriteFile(ctx, WriteFileRequest{BranchID: branchIDOf(t, branches, "main"), Path: savedPath, Content: savedContent}); err != nil {
		t.Fatalf("WriteFile %s: %v", savedPath, err)
	}
}

func requireSaveKept(t *testing.T, f oldRepositoryFile, folder string) {
	t.Helper()
	ctx := context.Background()
	rf, err := OpenRepoFile(filepath.Join(folder, repoDatabaseName), engineeringSpec(t), nil, nil, nil)
	if err != nil {
		t.Fatalf("open %s: %v", folder, err)
	}
	defer func() { _ = rf.Close() }()
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	read, err := rf.ReadFile(ctx, branchIDOf(t, branches, "main"), savedPath)
	if err != nil || read.Content != savedContent {
		t.Errorf("ReadFile %s = %q, %v, want the save kept", savedPath, read.Content, err)
	}
}

func requireRunRefusedAndNothingChanged(t *testing.T, f oldRepositoryFile, want error) {
	t.Helper()
	before := everythingUnder(t, f.folder)
	entries, err := f.catalog.List(context.Background())
	if err != nil {
		t.Fatalf("list catalog: %v", err)
	}

	_, err = convertOldFile(t, f)

	if err == nil {
		t.Error("a run into a folder that is already there reported success")
	} else {
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
		requireNoWordOfTheSplit(t, err, f)
		if strings.Contains(err.Error(), folderNameFor(f)) {
			t.Errorf("err = %q names the folder", err)
		}
	}
	requireNothingChangedUnder(t, f.folder, before)
	after, err := f.catalog.List(context.Background())
	if err != nil || !reflect.DeepEqual(after, entries) {
		t.Errorf("catalog = %+v, %v, want %+v unchanged", after, err, entries)
	}
}

func requireRunFinishes(t *testing.T, f oldRepositoryFile) {
	t.Helper()
	ctx := context.Background()
	converted, err := convertOldFile(t, f)
	if err != nil {
		t.Fatalf("the run after a stopped run: %v", err)
	}
	entry := requireFolderEntry(t, f)
	if converted.FolderName != entry.FolderName {
		t.Errorf("converted = %+v, want folder %s", converted, entry.FolderName)
	}
	listed, err := os.ReadDir(f.folder)
	if err != nil {
		t.Fatalf("read %s: %v", f.folder, err)
	}
	for _, e := range listed {
		if e.IsDir() && e.Name() != entry.FolderName {
			t.Errorf("folder %s was left beside %s", e.Name(), entry.FolderName)
		}
	}
	folder := filepath.Join(f.folder, entry.FolderName)
	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatalf("read %s: %v", folder, err)
	}
	var total int64
	for _, file := range files {
		if !isRepositoryDatabaseName(file.Name()) {
			t.Errorf("%s was left in the finished folder", file.Name())
		}
		info, err := file.Info()
		if err != nil {
			t.Fatalf("stat %s: %v", file.Name(), err)
		}
		total += info.Size()
	}
	if entry.SizeBytes != total || len(converted.Files) != len(files) {
		t.Errorf("entry size = %d, files = %+v, want %d bytes in %d files", entry.SizeBytes, converted.Files, total, len(files))
	}
	rf := openConvertedFolder(t, f, entry)
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	got := map[string]string{}
	for _, b := range branches {
		got[b.Name] = b.SHA
	}
	if !reflect.DeepEqual(got, f.branches) {
		t.Errorf("branches = %v, want %v", got, f.branches)
	}
}

func TestConvertRepositoryFile_ASecondRunByACatalogThatDoesNotKnowTheFolderIsRefusedAndKeepsWhatWasSavedSince(t *testing.T) {
	f := buildOldRepositoryFile(t)
	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("first run: %v", err)
	}
	folder := convertedFolderPath(f)
	saveIntoFolder(t, f, folder)

	requireRunRefusedAndNothingChanged(t, withTheCatalogTheCommandBuilds(t, f), ErrRepositoryUpToDate)

	requireSaveKept(t, f, folder)
}

func TestConvertRepositoryFile_ASecondRunOverAFinishedFolderNothingWasSavedIntoIsRefused(t *testing.T) {
	f := buildOldRepositoryFile(t)
	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("first run: %v", err)
	}

	requireRunRefusedAndNothingChanged(t, withTheCatalogTheCommandBuilds(t, f), ErrRepositoryUpToDate)
}

func TestConvertRepositoryFile_ASecondRunOfAnOldFileWhoseNameCannotBeAFolderNameIsRefused(t *testing.T) {
	f := buildOldRepositoryFile(t)
	renamed := filepath.Join(f.folder, "widgets.db.db")
	if err := os.Rename(f.path, renamed); err != nil {
		t.Fatalf("rename old file: %v", err)
	}
	f.path = renamed
	f = withTheCatalogTheCommandBuilds(t, f)
	converted, err := convertOldFile(t, f)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	saveIntoFolder(t, f, filepath.Join(f.folder, converted.FolderName))

	requireRunRefusedAndNothingChanged(t, withTheCatalogTheCommandBuilds(t, f), ErrRepositoryUpToDate)
}

func TestConvertRepositoryFile_SomethingElseWhereTheFolderWouldGoIsLeftAsItIs(t *testing.T) {
	for name, put := range map[string]func(t *testing.T, path string){
		"a folder with another file": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatalf("make %s: %v", path, err)
			}
			if err := os.WriteFile(filepath.Join(path, "keep.txt"), []byte("keep me\n"), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
		},
		"an empty folder": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatalf("make %s: %v", path, err)
			}
		},
		"a plain file": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("keep me\n"), 0o644); err != nil {
				t.Fatalf("write %s: %v", path, err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := buildOldRepositoryFile(t)
			put(t, convertedFolderPath(f))

			requireRunRefusedAndNothingChanged(t, f, ErrRepositoryCopyFailed)
		})
	}
}

func TestConvertRepositoryFile_ARunStoppedAtAnyPointBeforeTheFolderIsRegisteredIsFinishedByTheNextRun(t *testing.T) {
	for name, stop := range map[string]func(t *testing.T, f oldRepositoryFile){
		"after the file bytes": func(t *testing.T, f oldRepositoryFile) {
			requireRunStops(t, func() { _, _ = convertOldFile(t, f, stopAfterObjects()) })
		},
		"before the old entry is removed": func(t *testing.T, f oldRepositoryFile) {
			convertUntilTheCatalogStops(t, f, stopBeforeEntryRemoved)
		},
		"between the old entry and the new one": func(t *testing.T, f oldRepositoryFile) {
			convertUntilTheCatalogStops(t, f, stopBeforeEntryRegistered)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := buildOldRepositoryFile(t)
			before := oldFileStateOf(t, f.path)
			stop(t, f)

			requireRunFinishes(t, withTheCatalogTheCommandBuilds(t, f))

			requireOldFileUnchanged(t, f.path, before, "after the finishing run")
			requireRunRefusedAndNothingChanged(t, withTheCatalogTheCommandBuilds(t, f), ErrRepositoryUpToDate)
		})
	}
}

func TestConvertRepositoryFile_ARunStoppedJustAfterRegisteringKeepsWhatIsSavedIntoTheFolderAfterwards(t *testing.T) {
	f := buildOldRepositoryFile(t)
	convertUntilTheCatalogStops(t, f, stopAfterEntryRegistered)
	folder := filepath.Join(f.folder, requireFolderEntry(t, f).FolderName)

	requireRunRefusedAndNothingChanged(t, f, ErrRepositoryUpToDate)
	saveIntoFolder(t, f, folder)
	requireRunRefusedAndNothingChanged(t, withTheCatalogTheCommandBuilds(t, f), ErrRepositoryUpToDate)

	requireSaveKept(t, f, folder)
}

func TestConvertRepositoryFile_AFolderLeftByAStoppedRunAndThenRegisteredByHandAndSavedIntoIsKept(t *testing.T) {
	f := buildOldRepositoryFile(t)
	convertUntilTheCatalogStops(t, f, stopBeforeEntryRegistered)
	folder := convertedFolderPath(f)
	saveIntoFolder(t, f, folder)

	requireRunRefusedAndNothingChanged(t, withTheCatalogTheCommandBuilds(t, f), ErrRepositoryUpToDate)

	requireSaveKept(t, f, folder)
}

func TestConvertRepositoryFile_ARunWhoseRegistrationFailsLeavesNoFolderAndTheNextRunFinishes(t *testing.T) {
	f := buildOldRepositoryFile(t)

	_, err := ConvertRepositoryFile(context.Background(), f.path, f.folder, catalogThatRefusesFolders{f.catalog}, engineeringSpec(t))

	if !errors.Is(err, ErrRepositoryCopyFailed) {
		t.Fatalf("err = %v, want ErrRepositoryCopyFailed", err)
	}
	requireNoFolderRegistered(t, f)
	requireRunFinishes(t, f)
}

type catalogThatHoldsTheMark struct {
	RepositoryCatalog
	folder string
}

func (c catalogThatHoldsTheMark) Register(ctx context.Context, entry RepositoryCatalogEntry) error {
	if entry.FolderName != "" {
		mark := filepath.Join(c.folder, entry.FolderName, unfinishedMarkName)
		if err := errors.Join(os.Remove(mark), os.MkdirAll(filepath.Join(mark, "held"), 0o755)); err != nil {
			return err
		}
	}
	return c.RepositoryCatalog.Register(ctx, entry)
}

func TestConvertRepositoryFile_AFolderThatCannotBeMarkedFinishedIsNotLeftRegistered(t *testing.T) {
	f := buildOldRepositoryFile(t)

	_, err := ConvertRepositoryFile(context.Background(), f.path, f.folder, catalogThatHoldsTheMark{f.catalog, f.folder}, engineeringSpec(t))

	if !errors.Is(err, ErrRepositoryCopyFailed) {
		t.Fatalf("err = %v, want ErrRepositoryCopyFailed", err)
	}
	requireNoWordOfTheSplit(t, err, f)
	entry, err := f.catalog.Lookup(context.Background(), f.repo.ID)
	if err != nil || entry.FileName != filepath.Base(f.path) || entry.FolderName != "" {
		t.Errorf("catalog entry = %+v, %v, want the old file's entry back", entry, err)
	}
}
