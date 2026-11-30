package mwanachamagit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-shared/spec"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const oldFileRegistrySuffix = "_" + spec.NameRegistrySuffix

var ErrOldFileHoldsNoRepository = errors.New("the file holds no repository")

func openOldFileReadOnlyDatabase(path string) (*gorm.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return gorm.Open(sqlite.Open(objectstoreURI(path, objectstoreModeReadOnly)), &gorm.Config{})
}

func closeOldFileDatabase(db *gorm.DB) {
	if handle, err := db.DB(); err == nil {
		_ = handle.Close()
	}
}

func OldRepositoryFileInstance(path string) (string, error) {
	db, err := openOldFileReadOnlyDatabase(path)
	if err != nil {
		return "", err
	}
	defer closeOldFileDatabase(db)
	var names []string
	err = db.Raw(`SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE ? ESCAPE '\' ORDER BY name`, `%\_spec\_table\_names`).Scan(&names).Error
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", ErrOldFileHoldsNoRepository
	}
	return strings.TrimSuffix(names[0], oldFileRegistrySuffix), nil
}

func OldRepositoryFileEntry(ctx context.Context, path string, s *spec.Spec) (RepositoryCatalogEntry, error) {
	db, err := openOldFileReadOnlyDatabase(path)
	if err != nil {
		return RepositoryCatalogEntry{}, err
	}
	defer closeOldFileDatabase(db)
	manager, err := NewGitManager(db, s, nil, nil, nil, withSingleRepository())
	if err != nil {
		return RepositoryCatalogEntry{}, err
	}
	m := manager.(*gitManager)
	var repo models.Repository
	found := m.db.WithContext(ctx).Table(m.tables.Repositories).Where("NOT deleted").Order("created_at").Limit(1).Find(&repo)
	if found.Error != nil {
		return RepositoryCatalogEntry{}, found.Error
	}
	if found.RowsAffected == 0 {
		return RepositoryCatalogEntry{}, ErrOldFileHoldsNoRepository
	}
	info, err := os.Stat(path)
	if err != nil {
		return RepositoryCatalogEntry{}, err
	}
	return RepositoryCatalogEntry{ID: repo.ID, Name: repo.Name, FileName: filepath.Base(path), SizeBytes: info.Size()}, nil
}
