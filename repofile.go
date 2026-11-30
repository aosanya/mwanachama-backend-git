package mwanachamagit

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-shared/events"
	"github.com/aosanya/mwanachama-backend-shared/spec"
)

const repoFileBusyTimeoutMillis = 10000

type RepoFile struct {
	GitManager
	path     string
	sql      *sql.DB
	objects  *ObjectStore
	history  *historyFiles
	fileRows *fileRowFiles
}

func withSingleRepository() Option {
	return func(m *gitManager) { m.singleRepository = true }
}

func OpenRepoFile(
	path string,
	s *spec.Spec,
	pub events.Publisher,
	locker RefLocker,
	searcher BlobSearcher,
	opts ...Option,
) (*RepoFile, error) {
	db, err := gorm.Open(sqlite.Open(repoFileDSN(path)), &gorm.Config{})
	if err != nil {
		return nil, openRepoFileFailed(path, "open", err)
	}
	handle, err := db.DB()
	if err != nil {
		return nil, openRepoFileFailed(path, "open", err)
	}
	handle.SetMaxOpenConns(1)
	if err := Provision(db, s); err != nil {
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "provision", err)
	}
	objects, bytesHome, err := openBlobBytes(path)
	if err != nil {
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "blob bytes", err)
	}
	if err := createHeadFileTablesFor(path, handle); err != nil {
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "head files", err)
	}
	history, err := openHistoryFiles(path, handle)
	if err != nil {
		closeObjectStore(objects)
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "history files", err)
	}
	fileRows, err := openFileRowFiles(path, handle)
	if err != nil {
		closeObjectStore(objects)
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "file rows", err)
	}
	searcher, err = folderSearcherWhenNoneGiven(path, s, searcher)
	if err != nil {
		closeObjectStore(objects)
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "file search", err)
	}
	opts = append(opts, withSingleRepository(), withBlobBytes(bytesHome), withHistoryFiles(history), withFileRowFiles(fileRows))
	if filepath.Base(path) == repoDatabaseName {
		opts = append(opts, withHeadFileIndex())
	}
	manager, err := NewGitManager(db, s, pub, locker, searcher, opts...)
	if err != nil {
		closeObjectStore(objects)
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "manager", err)
	}
	if err := finishHalfDoneMoves(manager); err != nil {
		closeObjectStore(objects)
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "history files", err)
	}
	if err := removeHeadFilesOfGoneBranches(manager); err != nil {
		closeObjectStore(objects)
		_ = handle.Close()
		return nil, openRepoFileFailed(path, "head files", err)
	}
	return &RepoFile{GitManager: manager, path: path, sql: handle, objects: objects, history: history, fileRows: fileRows}, nil
}

func createHeadFileTablesFor(path string, handle *sql.DB) error {
	if filepath.Base(path) != repoDatabaseName {
		return nil
	}
	return createHeadFileTables(handle)
}

func removeHeadFilesOfGoneBranches(manager GitManager) error {
	m, ok := manager.(*gitManager)
	if !ok {
		return nil
	}
	return m.removeHeadFilesOfGoneBranches(context.Background())
}

func finishHalfDoneMoves(manager GitManager) error {
	m, ok := manager.(*gitManager)
	if !ok {
		return nil
	}
	return m.finishHalfDoneMoves(context.Background())
}

func openHistoryFiles(path string, handle *sql.DB) (*historyFiles, error) {
	if filepath.Base(path) != repoDatabaseName {
		return nil, nil
	}
	if err := createHistorySegmentTable(handle); err != nil {
		return nil, err
	}
	return newHistoryFiles(filepath.Dir(path)), nil
}

func withHistoryFiles(history *historyFiles) Option {
	return func(m *gitManager) { m.history = history }
}

func openRepoFileFailed(path, step string, err error) error {
	return repositoryUnreadable(fmt.Errorf("OpenRepoFile %s: %s: %w", path, step, err))
}

func openBlobBytes(path string) (*ObjectStore, blobBytes, error) {
	if filepath.Base(path) != repoDatabaseName {
		return nil, unconvertedBlobBytes{}, nil
	}
	store, err := OpenObjectStore(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	return store, objectBlobBytes{store: store}, nil
}

func folderSearcherWhenNoneGiven(path string, s *spec.Spec, searcher BlobSearcher) (BlobSearcher, error) {
	if searcher != nil || filepath.Base(path) != repoDatabaseName {
		return searcher, nil
	}
	return NewRepositoryFolderSearcher(filepath.Dir(path), s)
}

func closeObjectStore(store *ObjectStore) {
	if store != nil {
		_ = store.Close()
	}
}

func (r *RepoFile) Path() string { return r.path }

func (r *RepoFile) Close() error {
	if r.history != nil {
		_ = r.history.Close()
	}
	if r.fileRows != nil {
		_ = r.fileRows.Close()
	}
	var objectsErr error
	if r.objects != nil {
		objectsErr = r.objects.Close()
	}
	if err := r.sql.Close(); err != nil {
		return err
	}
	return objectsErr
}
