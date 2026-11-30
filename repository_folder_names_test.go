package mwanachamagit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func (f repositoryFolderFixture) makeFolderRepository(t *testing.T, folderName string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(f.folder, folderName), 0o755); err != nil {
		t.Fatalf("make folder %s: %v", folderName, err)
	}
	rf, err := f.open(repositoryDatabaseIn(f.folder, folderName))
	if err != nil {
		t.Fatalf("open repo.db in %s: %v", folderName, err)
	}
	if _, err := rf.InitRepo(context.Background(), CreateRepoRequest{Name: folderName}); err != nil {
		t.Fatalf("InitRepo in %s: %v", folderName, err)
	}
	if err := rf.Close(); err != nil {
		t.Fatalf("close %s: %v", folderName, err)
	}
}

func (f repositoryFolderFixture) makeLegacyRepository(t *testing.T, fileName string) RepositoryCatalogEntry {
	t.Helper()
	rf, err := f.open(filepath.Join(f.folder, fileName))
	if err != nil {
		t.Fatalf("open %s: %v", fileName, err)
	}
	repo, err := rf.InitRepo(context.Background(), CreateRepoRequest{Name: "old"})
	if err != nil {
		t.Fatalf("InitRepo in %s: %v", fileName, err)
	}
	if err := rf.Close(); err != nil {
		t.Fatalf("close %s: %v", fileName, err)
	}
	entry := RepositoryCatalogEntry{ID: repo.ID, Name: "old", FileName: fileName}
	if err := f.catalog.Register(context.Background(), entry); err != nil {
		t.Fatalf("register %s: %v", fileName, err)
	}
	return entry
}

func (f repositoryFolderFixture) repoFiles(t *testing.T, max int, registered ...string) *RepoFiles {
	t.Helper()
	known := map[string]bool{}
	for _, name := range registered {
		known[name] = true
	}
	files, err := NewRepoFiles(f.folder, max, func(_ context.Context, name string) (bool, error) { return known[name], nil }, f.open)
	if err != nil {
		t.Fatalf("NewRepoFiles: %v", err)
	}
	t.Cleanup(func() { _ = files.Close() })
	return files
}

func TestRepoFiles_APlainFolderNameOpensItsRepoDbAndAPathLikeFolderNameIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newRepositoryFolderFixture(t)
	f.makeFolderRepository(t, "widgets")
	pathLike := []string{"sub/widgets", "../widgets", `sub\widgets`, "..", ".", ".hidden", ""}
	files := f.repoFiles(t, 3, append([]string{"widgets"}, pathLike...)...)

	if err := files.With(ctx, "widgets", func(*RepoFile) error { return nil }); err != nil {
		t.Fatalf("a plain folder name was refused: %v", err)
	}
	opened := len(*f.opened)
	for _, name := range pathLike {
		err := files.With(ctx, name, func(*RepoFile) error { return nil })
		if err == nil {
			t.Fatalf("the folder name %q was accepted", name)
		}
		if errors.Is(err, ErrRepositoryNotRegistered) {
			t.Fatalf("the folder name %q was taken for an unregistered one: %v", name, err)
		}
	}
	if len(*f.opened) != opened {
		t.Fatalf("a path-like folder name opened %d more files, want none", len(*f.opened)-opened)
	}
}

func TestRepoFiles_AFolderWithoutItsRepoDbIsAnErrorAndNothingIsCreated(t *testing.T) {
	ctx := context.Background()
	f := newRepositoryFolderFixture(t)
	f.makeFolderRepository(t, "present")
	if err := os.MkdirAll(filepath.Join(f.folder, "emptied"), 0o755); err != nil {
		t.Fatalf("make folder: %v", err)
	}
	files := f.repoFiles(t, 3, "present", "emptied", "never-made")
	if err := files.With(ctx, "present", func(*RepoFile) error { return nil }); err != nil {
		t.Fatalf("a folder with its repo.db was refused: %v", err)
	}
	foldersBefore := f.folders(t)

	for _, name := range []string{"emptied", "never-made"} {
		err := files.With(ctx, name, func(*RepoFile) error { return nil })
		if !errors.Is(err, ErrRepoDatabaseMissing) {
			t.Fatalf("With %s = %v, want ErrRepoDatabaseMissing", name, err)
		}
	}

	if got := f.folders(t); len(got) != len(foldersBefore) {
		t.Fatalf("folders after reads = %v, want %v", got, foldersBefore)
	}
	if inside := namesIn(t, filepath.Join(f.folder, "emptied"), false); len(inside) != 0 {
		t.Fatalf("files created in the emptied folder by a read = %v, want none", inside)
	}
	if files.Open() != 1 {
		t.Fatalf("open files = %d, want only the present one", files.Open())
	}
}

func TestRepositoryFolderDelete_ARepositoryWhoseEntryNamesAPathOutsideTheFolderIsRefusedAndNothingIsRemoved(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	victim := filepath.Join(filepath.Dir(f.folder), "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatalf("make victim: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("write victim file: %v", err)
	}
	entry := entryNamingFolder(t, "r1", "widgets", "../victim")
	if err := f.catalog.Register(context.Background(), entry); err != nil {
		t.Fatalf("Register: %v", err)
	}

	err := f.repositoryFolder().Delete(context.Background(), entry.ID)

	if err == nil {
		t.Fatal("Delete of an entry naming ../victim succeeded")
	}
	if _, statErr := os.Stat(filepath.Join(victim, "keep.txt")); statErr != nil {
		t.Fatalf("the folder outside the agency folder was touched: %v", statErr)
	}
	if entries := f.entries(t); len(entries) != 1 {
		t.Fatalf("catalog entries after the refusal = %+v, want the entry kept", entries)
	}
}

func TestRepositoryFolder_ASingleFileRepositoryStillOpensAndIsDeletedWithItsJournal(t *testing.T) {
	ctx := context.Background()
	f := newRepositoryFolderFixture(t)
	legacy := f.makeLegacyRepository(t, "old.db")
	journal := filepath.Join(f.folder, "old.db-journal")
	if err := os.WriteFile(journal, []byte("left by a crash"), 0o644); err != nil {
		t.Fatalf("plant journal: %v", err)
	}
	files, err := NewRepoFiles(f.folder, 3, RegistrationCheckFromCatalog(f.catalog), f.open)
	if err != nil {
		t.Fatalf("NewRepoFiles: %v", err)
	}
	t.Cleanup(func() { _ = files.Close() })
	folder := f.repositoryFolder(WithRepoFiles(files))

	err = files.With(ctx, "old.db", func(rf *RepoFile) error {
		repos, err := rf.ListRepositories(ctx)
		if err != nil || len(repos) != 1 || repos[0].ID != legacy.ID {
			t.Fatalf("ListRepositories in the old file = %+v, %v", repos, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("a single-file repository no longer opens: %v", err)
	}
	if err := folder.Delete(ctx, legacy.ID); err != nil {
		t.Fatalf("Delete of a single-file repository: %v", err)
	}

	for _, gone := range []string{filepath.Join(f.folder, "old.db"), journal} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("Stat %s after Delete = %v, want it gone", filepath.Base(gone), err)
		}
	}
	if files.Open() != 0 {
		t.Fatalf("open files after Delete = %d, want none", files.Open())
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries after Delete = %+v, want none", entries)
	}
}
