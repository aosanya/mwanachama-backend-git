package mwanachamagit

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"github.com/aosanya/mwanachama-backend-shared/spec"
)

const targetLockName = ".copying.lock"

const targetLockAttempts = 5

var ErrAnotherCopyRunning = errors.New("another copy into the same place is running; wait for it to finish and try again; nothing was changed")

func lockTargetFolder(folder string) (func(), error) {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(folder, targetLockName)
	for attempt := 0; attempt < targetLockAttempts; attempt++ {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = file.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, convertRefusal{ErrAnotherCopyRunning}
			}
			return nil, err
		}
		if lockFileIsCurrent(file, path) {
			return func() {
				_ = os.Remove(path)
				_ = file.Close()
			}, nil
		}
		_ = file.Close()
	}
	return nil, convertRefusal{ErrAnotherCopyRunning}
}

func lockFileIsCurrent(file *os.File, path string) bool {
	held, err := file.Stat()
	if err != nil {
		return false
	}
	current, err := os.Stat(path)
	return err == nil && os.SameFile(held, current)
}

func refuseRepositoryAlreadyInTarget(ctx context.Context, target, ownName, repoID string, s *spec.Spec) error {
	listed, err := os.ReadDir(target)
	if err != nil {
		return err
	}
	for _, entry := range listed {
		if !entry.IsDir() || entry.Name() == ownName || !isPlainRepositoryFolderName(entry.Name()) {
			continue
		}
		path := filepath.Join(target, entry.Name())
		if !fileExists(filepath.Join(path, repoDatabaseName)) {
			continue
		}
		if folderHoldsRepository(ctx, path, repoID, s) {
			slog.Default().Warn("the target folder already holds the repository and is left as it is", "folder", path)
			return convertRefusal{ErrRepositoryUpToDate}
		}
	}
	return nil
}

func folderHoldsRepository(ctx context.Context, folder, repoID string, s *spec.Spec) bool {
	file, err := openOldFile(ctx, filepath.Join(folder, repoDatabaseName), s)
	if err != nil {
		slog.Default().Warn("a folder beside it could not be read and was skipped", "folder", folder, "error", err.Error())
		return false
	}
	defer func() { _ = file.close() }()
	repo, err := file.defaultRepository(ctx)
	return err == nil && repo.ID == repoID
}
