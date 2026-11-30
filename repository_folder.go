package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type RepositoryFolder struct {
	mu         sync.Mutex
	folder     string
	catalog    RepositoryCatalog
	open       func(path string) (*RepoFile, error)
	removeFile func(path string) error
	files      *RepoFiles
}

type RepositoryFolderOption func(*RepositoryFolder)

func withFileRemover(remove func(path string) error) RepositoryFolderOption {
	return func(f *RepositoryFolder) { f.removeFile = remove }
}

func WithRepoFiles(files *RepoFiles) RepositoryFolderOption {
	return func(f *RepositoryFolder) { f.files = files }
}

func NewRepositoryFolder(folder string, catalog RepositoryCatalog, open func(path string) (*RepoFile, error), opts ...RepositoryFolderOption) *RepositoryFolder {
	f := &RepositoryFolder{folder: folder, catalog: catalog, open: open, removeFile: os.RemoveAll}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

func (f *RepositoryFolder) Create(ctx context.Context, req CreateRepoRequest) (models.Repository, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	listed, err := f.catalog.List(ctx)
	if err != nil {
		return models.Repository{}, fmt.Errorf("RepositoryFolder.Create: list catalog: %w", err)
	}
	for _, entry := range listed {
		if entry.Name == req.Name {
			return models.Repository{}, ErrRepoAlreadyExists
		}
	}
	if err := os.MkdirAll(f.folder, 0o755); err != nil {
		return models.Repository{}, fmt.Errorf("RepositoryFolder.Create: make folder: %w", err)
	}

	folderName := newID()
	path := filepath.Join(f.folder, folderName)
	if err := os.Mkdir(path, 0o755); err != nil {
		return models.Repository{}, fmt.Errorf("RepositoryFolder.Create: make repository folder: %w", err)
	}
	repo, err := f.createRepository(ctx, req, folderName, path)
	if err != nil {
		return models.Repository{}, f.withCleanup(path, fmt.Errorf("RepositoryFolder.Create: %w", err))
	}
	return repo, nil
}

func (f *RepositoryFolder) createRepository(ctx context.Context, req CreateRepoRequest, folderName, path string) (models.Repository, error) {
	file, err := f.open(filepath.Join(path, repoDatabaseName))
	if err != nil {
		return models.Repository{}, fmt.Errorf("open %s: %w", repoDatabaseName, err)
	}
	repo, err := file.InitRepo(ctx, req)
	if err != nil {
		return models.Repository{}, errors.Join(fmt.Errorf("init repository: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return models.Repository{}, fmt.Errorf("close %s: %w", repoDatabaseName, err)
	}
	size, err := repositoryFolderBytes(path)
	if err != nil {
		return models.Repository{}, fmt.Errorf("measure %s: %w", folderName, err)
	}
	entry := RepositoryCatalogEntry{ID: repo.ID, Name: repo.Name, FolderName: folderName, SizeBytes: size}
	if err := f.catalog.Register(ctx, entry); err != nil {
		return models.Repository{}, fmt.Errorf("register in catalog: %w", err)
	}
	return repo, nil
}

func (f *RepositoryFolder) withCleanup(path string, cause error) error {
	if err := f.removeFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(cause, fmt.Errorf("remove %s: %w", filepath.Base(path), err))
	}
	return cause
}

func (f *RepositoryFolder) Delete(ctx context.Context, repoID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	entry, err := f.catalog.Lookup(ctx, repoID)
	if errors.Is(err, ErrRepositoryNotCatalogued) {
		return ErrRepoNotInitialised
	}
	if err != nil {
		return fmt.Errorf("RepositoryFolder.Delete: lookup %s: %w", repoID, err)
	}
	storeName := entry.StoreName()
	if err := repositoryStoreNameError(storeName); err != nil {
		return fmt.Errorf("RepositoryFolder.Delete: entry %s: %w", repoID, err)
	}
	if f.files != nil {
		if err := f.files.Evict(storeName); err != nil {
			return fmt.Errorf("RepositoryFolder.Delete: release %s: %w", storeName, err)
		}
	}
	for _, name := range f.removals(storeName) {
		if err := f.removeFile(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("RepositoryFolder.Delete: remove %s: %w", filepath.Base(name), err)
		}
	}
	if err := f.catalog.Remove(ctx, repoID); err != nil && !errors.Is(err, ErrRepositoryNotCatalogued) {
		return fmt.Errorf("RepositoryFolder.Delete: remove catalog entry %s: %w", repoID, err)
	}
	return nil
}

func (f *RepositoryFolder) removals(storeName string) []string {
	path := filepath.Join(f.folder, storeName)
	if isRepositoryFileName(storeName) {
		return []string{path, path + repositoryJournalSuffix}
	}
	return []string{path}
}

func (f *RepositoryFolder) Purge(ctx context.Context, repoID string) error {
	return f.Delete(ctx, repoID)
}
