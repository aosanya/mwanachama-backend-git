package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func RepositoryFileAt(path string) RepositoryFile {
	return func(string) (string, int64, error) {
		info, err := os.Stat(path)
		if err != nil {
			return "", 0, fmt.Errorf("RepositoryFileAt %s: %w", filepath.Base(path), err)
		}
		return filepath.Base(path), info.Size(), nil
	}
}

func RepositoryFolderAt(path string) RepositoryFile {
	return func(string) (string, int64, error) {
		total, err := repositoryFolderBytes(path)
		if err != nil {
			return "", 0, fmt.Errorf("RepositoryFolderAt %s: %w", filepath.Base(path), err)
		}
		return filepath.Base(path), total, nil
	}
}

func repositoryFolderBytes(path string) (int64, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += info.Size()
	}
	return total, nil
}

func RepositoryFileInFolder(folder string, catalog RepositoryCatalog) RepositoryFile {
	return func(repoID string) (string, int64, error) {
		entry, err := catalog.Lookup(context.Background(), repoID)
		if err != nil {
			return "", 0, err
		}
		if entry.FolderName != "" {
			return RepositoryFolderAt(filepath.Join(folder, entry.FolderName))(repoID)
		}
		return RepositoryFileAt(filepath.Join(folder, entry.FileName))(repoID)
	}
}
