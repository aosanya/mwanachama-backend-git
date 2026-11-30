package mwanachamagit

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/aosanya/mwanachama-backend-git/models"
)

var repositoryFetchLocks sync.Map

func lockRepositoryFetch(repoID string) func() {
	entry, _ := repositoryFetchLocks.LoadOrStore(repoID, &sync.Mutex{})
	lock := entry.(*sync.Mutex)
	lock.Lock()
	var once sync.Once
	return func() { once.Do(lock.Unlock) }
}

func (m *gitManager) carryOverOlderCopy(ctx context.Context, repoID, newCopy string) (string, func(), error) {
	release := lockRepositoryFetch(repoID)
	var repoRow models.Repository
	if err := m.db.WithContext(ctx).Table(m.tables.Repositories).Where("id = ?", repoID).First(&repoRow).Error; err != nil {
		release()
		return "", func() {}, err
	}
	older := repoRow.BareClonePath
	if older == "" || older == newCopy {
		return "", release, nil
	}
	if err := copyMissingObjects(older, newCopy); err != nil {
		release()
		return "", func() {}, err
	}
	return older, release, nil
}

func copyMissingObjects(fromCopy, toCopy string) error {
	fromObjects := filepath.Join(fromCopy, "objects")
	if _, err := os.Stat(fromObjects); err != nil {
		return nil
	}
	return filepath.WalkDir(fromObjects, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(fromCopy, path)
		if err != nil {
			return err
		}
		return copyFileUnlessPresent(path, filepath.Join(toCopy, relative))
	})
}

func copyFileUnlessPresent(from, to string) error {
	if _, err := os.Stat(to); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if err != nil {
		return err
	}
	if _, err := io.Copy(target, source); err != nil {
		_ = target.Close()
		return err
	}
	return target.Close()
}

func removeSupersededCopy(older, current string) {
	if older == "" || older == current || filepath.Dir(older) != clonesRoot() {
		return
	}
	removeFetchCopy(older)
}
