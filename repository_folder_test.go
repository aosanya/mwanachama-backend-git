package mwanachamagit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type faultyRepositoryCatalog struct {
	*MemoryRepositoryCatalog
	registerErr error
	removeErr   error
}

func (c *faultyRepositoryCatalog) Register(ctx context.Context, entry RepositoryCatalogEntry) error {
	if c.registerErr != nil {
		return c.registerErr
	}
	return c.MemoryRepositoryCatalog.Register(ctx, entry)
}

func (c *faultyRepositoryCatalog) Remove(ctx context.Context, id string) error {
	if c.removeErr != nil {
		return c.removeErr
	}
	return c.MemoryRepositoryCatalog.Remove(ctx, id)
}

type repositoryFolderFixture struct {
	folder  string
	catalog *faultyRepositoryCatalog
	open    func(path string) (*RepoFile, error)
	opened  *[]string
}

func newRepositoryFolderFixture(t *testing.T) repositoryFolderFixture {
	t.Helper()
	s, err := LoadSpec(filepath.Join("spec", "examples", "engineering.git.json"))
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	opened := &[]string{}
	return repositoryFolderFixture{
		folder:  t.TempDir(),
		catalog: &faultyRepositoryCatalog{MemoryRepositoryCatalog: NewMemoryRepositoryCatalog()},
		open: func(path string) (*RepoFile, error) {
			*opened = append(*opened, path)
			return OpenRepoFile(path, s, nil, nil, nil)
		},
		opened: opened,
	}
}

func (f repositoryFolderFixture) repositoryFolder(opts ...RepositoryFolderOption) *RepositoryFolder {
	return NewRepositoryFolder(f.folder, f.catalog, f.open, opts...)
}

func (f repositoryFolderFixture) folders(t *testing.T) []string {
	t.Helper()
	return namesIn(t, f.folder, true)
}

func (f repositoryFolderFixture) looseFiles(t *testing.T) []string {
	t.Helper()
	return namesIn(t, f.folder, false)
}

func (f repositoryFolderFixture) entries(t *testing.T) []RepositoryCatalogEntry {
	t.Helper()
	listed, err := f.catalog.List(context.Background())
	if err != nil {
		t.Fatalf("catalog List: %v", err)
	}
	return listed
}

func (f repositoryFolderFixture) create(t *testing.T, folder *RepositoryFolder, name string) models.Repository {
	t.Helper()
	repo, err := folder.Create(context.Background(), CreateRepoRequest{Name: name})
	if err != nil {
		t.Fatalf("Create %s: %v", name, err)
	}
	return repo
}

func failingRemover(err error) RepositoryFolderOption {
	return withFileRemover(func(string) error { return err })
}

func TestRepositoryFolderCreate_MakesTheFolderWithRepoDbAndOneCatalogEntryForIt(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()

	repo := f.create(t, folder, "widgets")

	folders := f.folders(t)
	if len(folders) != 1 {
		t.Fatalf("folders under the agency folder = %v, want exactly one", folders)
	}
	if loose := f.looseFiles(t); len(loose) != 0 {
		t.Fatalf("files loose in the agency folder = %v, want none", loose)
	}
	if inside := namesIn(t, filepath.Join(f.folder, folders[0]), false); len(inside) != 1 || inside[0] != repoDatabaseName {
		t.Fatalf("files in the repository folder = %v, want only %s", inside, repoDatabaseName)
	}
	entries := f.entries(t)
	if len(entries) != 1 {
		t.Fatalf("catalog entries = %+v, want exactly one", entries)
	}
	entry := entries[0]
	if folderNameOf(t, entry) != folders[0] {
		t.Fatalf("entry folder = %q, want the created folder %q", folderNameOf(t, entry), folders[0])
	}
	if entry.ID != repo.ID || entry.Name != "widgets" {
		t.Fatalf("entry = %+v, want id %s and name widgets", entry, repo.ID)
	}
	if want := totalBytesOfFiles(t, filepath.Join(f.folder, folders[0])); entry.SizeBytes != want {
		t.Fatalf("entry SizeBytes = %d, want the total of the files %d", entry.SizeBytes, want)
	}

	rf, err := f.open(repositoryDatabaseIn(f.folder, folderNameOf(t, entry)))
	if err != nil {
		t.Fatalf("open created repo.db: %v", err)
	}
	defer rf.Close()
	repos, err := rf.ListRepositories(context.Background())
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(repos) != 1 || repos[0].ID != repo.ID {
		t.Fatalf("ListRepositories = %+v, want the one repository %s", repos, repo.ID)
	}
}

func TestRepositoryFolderCreate_AFailedEntryWriteLeavesNoFolderAndNoEntry(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	registerFailure := errors.New("catalog register failed")
	f.catalog.registerErr = registerFailure

	_, err := f.repositoryFolder().Create(context.Background(), CreateRepoRequest{Name: "widgets"})

	if !errors.Is(err, registerFailure) {
		t.Fatalf("Create = %v, want the register error", err)
	}
	if len(*f.opened) != 1 || filepath.Base((*f.opened)[0]) != repoDatabaseName || filepath.Dir(filepath.Dir((*f.opened)[0])) != f.folder {
		t.Fatalf("opened %v, want one repo.db inside a folder of the agency folder", *f.opened)
	}
	if folders := f.folders(t); len(folders) != 0 {
		t.Fatalf("folders left behind = %v, want none", folders)
	}
	if loose := f.looseFiles(t); len(loose) != 0 {
		t.Fatalf("files left behind = %v, want none", loose)
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries = %+v, want none", entries)
	}
}

func TestRepositoryFolderCreate_AFailedEntryWriteWhoseCleanupAlsoFailsReportsBothErrorsAndLeavesTheFolder(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	registerFailure := errors.New("catalog register failed")
	cleanupFailure := errors.New("folder removal failed")
	f.catalog.registerErr = registerFailure

	_, err := f.repositoryFolder(failingRemover(cleanupFailure)).Create(context.Background(), CreateRepoRequest{Name: "widgets"})

	if !errors.Is(err, registerFailure) {
		t.Fatalf("Create = %v, want it to match the register error", err)
	}
	if !errors.Is(err, cleanupFailure) {
		t.Fatalf("Create = %v, want it to match the cleanup error", err)
	}
	if folders := f.folders(t); len(folders) != 1 {
		t.Fatalf("folders after a failed cleanup = %v, want the one stray folder", folders)
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries = %+v, want none", entries)
	}
}

func TestRepositoryFolderCreate_ANameAlreadyCataloguedIsRefusedWithoutASecondFolder(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()
	f.create(t, folder, "widgets")
	foldersBefore := f.folders(t)

	_, err := folder.Create(context.Background(), CreateRepoRequest{Name: "widgets"})

	if !errors.Is(err, ErrRepoAlreadyExists) {
		t.Fatalf("Create of a catalogued name = %v, want ErrRepoAlreadyExists", err)
	}
	foldersAfter := f.folders(t)
	if len(foldersAfter) != 1 || len(foldersBefore) != 1 || foldersAfter[0] != foldersBefore[0] {
		t.Fatalf("folders after refusal = %v, want the original %v only", foldersAfter, foldersBefore)
	}
	if entries := f.entries(t); len(entries) != 1 {
		t.Fatalf("catalog entries = %+v, want the original only", entries)
	}
}

func TestRepositoryFolderCreate_AFailedOpenRemovesTheFolderItMadeAndLeavesNoEntry(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	openFailure := errors.New("open failed")
	openedIn := ""
	folder := NewRepositoryFolder(f.folder, f.catalog, func(path string) (*RepoFile, error) {
		openedIn = filepath.Dir(path)
		return nil, openFailure
	})

	_, err := folder.Create(context.Background(), CreateRepoRequest{Name: "widgets"})

	if !errors.Is(err, openFailure) {
		t.Fatalf("Create = %v, want the open error", err)
	}
	if openedIn == f.folder || filepath.Dir(openedIn) != f.folder {
		t.Fatalf("repo.db opened in %q, want a folder inside %q", openedIn, f.folder)
	}
	if folders := f.folders(t); len(folders) != 0 {
		t.Fatalf("folders left behind = %v, want none", folders)
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries = %+v, want none", entries)
	}
}

func TestRepositoryFolderDelete_RemovesTheWholeFolderAndTheEntry(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()
	repo := f.create(t, folder, "widgets")
	folderName := folderNameOf(t, f.entries(t)[0])
	objectsFile := filepath.Join(f.folder, folderName, "objects-0001.db")
	if err := os.WriteFile(objectsFile, []byte("sealed"), 0o644); err != nil {
		t.Fatalf("plant objects file: %v", err)
	}

	if err := folder.Delete(context.Background(), repo.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := os.Stat(filepath.Join(f.folder, folderName)); !os.IsNotExist(err) {
		t.Fatalf("Stat of the folder after Delete = %v, want it gone with repo.db and the objects file", err)
	}
	if folders := f.folders(t); len(folders) != 0 {
		t.Fatalf("folders after Delete = %v, want none", folders)
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries after Delete = %+v, want none", entries)
	}
}

func TestRepositoryFolderDelete_AFailedFolderRemovalKeepsTheEntryAndTheFolder(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	removalFailure := errors.New("folder removal failed")
	repo := f.create(t, f.repositoryFolder(), "widgets")
	folderName := folderNameOf(t, f.entries(t)[0])

	err := f.repositoryFolder(failingRemover(removalFailure)).Delete(context.Background(), repo.ID)

	if !errors.Is(err, removalFailure) {
		t.Fatalf("Delete = %v, want the removal error", err)
	}
	if _, statErr := os.Stat(repositoryDatabaseIn(f.folder, folderName)); statErr != nil {
		t.Fatalf("Stat of repo.db after failed Delete = %v, want it kept", statErr)
	}
	entries := f.entries(t)
	if len(entries) != 1 || entries[0].ID != repo.ID {
		t.Fatalf("catalog entries after failed Delete = %+v, want the entry kept", entries)
	}
}

func TestRepositoryFolderDelete_AFailedEntryRemovalKeepsTheEntryAndASecondDeleteCompletes(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()
	repo := f.create(t, folder, "widgets")
	folderName := folderNameOf(t, f.entries(t)[0])
	entryRemovalFailure := errors.New("catalog remove failed")
	f.catalog.removeErr = entryRemovalFailure

	err := folder.Delete(context.Background(), repo.ID)

	if !errors.Is(err, entryRemovalFailure) {
		t.Fatalf("Delete = %v, want the entry removal error", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.folder, folderName)); !os.IsNotExist(statErr) {
		t.Fatalf("Stat of the folder after failed entry removal = %v, want it already gone", statErr)
	}
	entries := f.entries(t)
	if len(entries) != 1 || entries[0].ID != repo.ID {
		t.Fatalf("catalog entries after failed entry removal = %+v, want the entry kept", entries)
	}

	f.catalog.removeErr = nil
	if err := folder.Delete(context.Background(), repo.ID); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries after second Delete = %+v, want none", entries)
	}
}

func TestRepositoryFolderDelete_AnUnknownIDIsRefusedAndTouchesNothing(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()
	repo := f.create(t, folder, "widgets")
	folderName := folderNameOf(t, f.entries(t)[0])

	err := folder.Delete(context.Background(), "no-such-repository")

	if !errors.Is(err, ErrRepoNotInitialised) {
		t.Fatalf("Delete of an unknown id = %v, want ErrRepoNotInitialised", err)
	}
	if _, statErr := os.Stat(repositoryDatabaseIn(f.folder, folderName)); statErr != nil {
		t.Fatalf("Stat of repo.db after refused Delete = %v, want it kept", statErr)
	}
	entries := f.entries(t)
	if len(entries) != 1 || entries[0].ID != repo.ID {
		t.Fatalf("catalog entries after refused Delete = %+v, want the existing entry", entries)
	}
}

func TestRepositoryFolderPurge_RemovesTheFolderAndTheEntryLikeDelete(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()
	repo := f.create(t, folder, "widgets")
	folderName := folderNameOf(t, f.entries(t)[0])

	if err := folder.Purge(context.Background(), repo.ID); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	if _, err := os.Stat(filepath.Join(f.folder, folderName)); !os.IsNotExist(err) {
		t.Fatalf("Stat of the folder after Purge = %v, want it gone", err)
	}
	if entries := f.entries(t); len(entries) != 0 {
		t.Fatalf("catalog entries after Purge = %+v, want none", entries)
	}
}

func TestRepositoryFolderDelete_LeavesTheOtherRepositorysFolderAndEntryIntact(t *testing.T) {
	f := newRepositoryFolderFixture(t)
	folder := f.repositoryFolder()
	doomed := f.create(t, folder, "widgets")
	kept := f.create(t, folder, "gadgets")
	var keptEntry RepositoryCatalogEntry
	for _, entry := range f.entries(t) {
		if entry.ID == kept.ID {
			keptEntry = entry
		}
	}

	if err := folder.Delete(context.Background(), doomed.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	keptFolder := folderNameOf(t, keptEntry)
	if folders := f.folders(t); len(folders) != 1 || folders[0] != keptFolder {
		t.Fatalf("folders after Delete = %v, want only %q", folders, keptFolder)
	}
	entries := f.entries(t)
	if len(entries) != 1 || entries[0].ID != kept.ID || entries[0].Name != "gadgets" {
		t.Fatalf("catalog entries after Delete = %+v, want only gadgets", entries)
	}
	rf, err := f.open(repositoryDatabaseIn(f.folder, keptFolder))
	if err != nil {
		t.Fatalf("open kept repo.db: %v", err)
	}
	defer rf.Close()
	repos, err := rf.ListRepositories(context.Background())
	if err != nil || len(repos) != 1 || repos[0].ID != kept.ID {
		t.Fatalf("kept repo.db ListRepositories = %+v (err=%v), want the one repository %s", repos, err, kept.ID)
	}
}
