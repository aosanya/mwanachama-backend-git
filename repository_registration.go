package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const repositoryFileSuffix = ".db"

const repositoryJournalSuffix = "-journal"

type RegistrationCheck func(ctx context.Context, fileName string) (bool, error)

type RegisteredFileOpener[T any] struct {
	folder     string
	registered RegistrationCheck
	open       func(path string) (T, error)
}

func NewRegisteredFileOpener[T any](folder string, registered RegistrationCheck, open func(path string) (T, error)) *RegisteredFileOpener[T] {
	return &RegisteredFileOpener[T]{folder: folder, registered: registered, open: open}
}

func isRepositoryFileName(name string) bool {
	return strings.HasSuffix(name, repositoryFileSuffix)
}

func isPlainRepositoryFolderName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || isRepositoryFileName(name) {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return filepath.Base(name) == name
}

func repositoryStoreNameError(name string) error {
	if isRepositoryFileName(name) {
		if !isPlainRepositoryFileName(name) {
			return fmt.Errorf("repository file name %q must be a plain name ending in %s", name, repositoryFileSuffix)
		}
		return nil
	}
	if !isPlainRepositoryFolderName(name) {
		return fmt.Errorf("repository folder name %q must be a plain name that does not start with a dot or end in %s", name, repositoryFileSuffix)
	}
	return nil
}

func repositoryStorePath(folder, name string) string {
	if isRepositoryFileName(name) {
		return filepath.Join(folder, name)
	}
	return filepath.Join(folder, name, repoDatabaseName)
}

func requireRepositoryDatabaseFile(path string) error {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return repositoryUnreadable(fmt.Errorf("%w: %s", ErrRepoDatabaseMissing, path))
		}
		return err
	}
	return nil
}

func isPlainRepositoryFileName(fileName string) bool {
	if !strings.HasSuffix(fileName, repositoryFileSuffix) {
		return false
	}
	if strings.ContainsAny(fileName, `/\`) || strings.Contains(fileName, "..") {
		return false
	}
	return filepath.Base(fileName) == fileName
}

func (o *RegisteredFileOpener[T]) Open(ctx context.Context, name string) (T, error) {
	var zero T
	if err := repositoryStoreNameError(name); err != nil {
		return zero, err
	}
	ok, err := o.registered(ctx, name)
	if err != nil {
		return zero, fmt.Errorf("check registration of %s: %w", name, err)
	}
	if !ok {
		return zero, ErrRepositoryNotRegistered
	}
	path := repositoryStorePath(o.folder, name)
	if !isRepositoryFileName(name) {
		if err := requireRepositoryDatabaseFile(path); err != nil {
			return zero, err
		}
	}
	return o.open(path)
}

func (o *RegisteredFileOpener[T]) ListRegistered(ctx context.Context) ([]string, error) {
	entries, err := os.ReadDir(o.folder)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read repository folder: %w", err)
	}
	names := []string{}
	for _, entry := range entries {
		if !isListableRepositoryEntry(entry) {
			continue
		}
		ok, err := o.registered(ctx, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("check registration of %s: %w", entry.Name(), err)
		}
		if ok {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

func isListableRepositoryEntry(entry os.DirEntry) bool {
	if entry.IsDir() {
		return isPlainRepositoryFolderName(entry.Name())
	}
	return entry.Type().IsRegular() && isRepositoryFileName(entry.Name())
}
