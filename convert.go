package mwanachamagit

import (
	"context"
	"errors"

	"github.com/aosanya/mwanachama-backend-shared/spec"
)

var ErrRepositoryUpToDate = errors.New("the repository is already up to date; nothing was changed")

var ErrRepositoryCopyFailed = errors.New("the repository could not be copied; the original is unchanged")

type ConvertedFile struct {
	Name  string
	Bytes int64
}

type ConvertedRepository struct {
	ID         string
	Name       string
	FolderName string
	Files      []ConvertedFile
	Blobs      int
	Stubs      int
}

type RepositoryFilePlan struct {
	Commits      int
	Trees        int
	Blobs        int
	Stubs        int
	BlobBytes    int64
	ObjectsFiles int
	HashFailures []string
}

type ConvertOption func(*converter)

type converter struct{}

func ConvertRepositoryFile(ctx context.Context, oldPath, folder string, catalog RepositoryCatalog, s *spec.Spec, opts ...ConvertOption) (ConvertedRepository, error) {
	return ConvertedRepository{}, nil
}

func InspectRepositoryFile(ctx context.Context, oldPath string, s *spec.Spec) (RepositoryFilePlan, error) {
	return RepositoryFilePlan{}, nil
}
