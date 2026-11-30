package mwanachamagit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
)

var ErrRepositoryNotCatalogued = errors.New("repository not catalogued")

var ErrRepositoryAlreadyCatalogued = errors.New("repository already catalogued")

type RepositoryCatalogEntry struct {
	ID           string
	Name         string
	FileName     string
	FolderName   string
	SizeBytes    int64
	LastCommitAt string
}

type repositoryCatalogDocument struct {
	FileName     string `json:"file_name,omitempty"`
	FolderName   string `json:"folder_name,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	LastCommitAt string `json:"last_commit_at"`
}

var ErrRepositoryEntryNamesFileAndFolder = errors.New("repository catalog entry names both a file and a folder")

func (e RepositoryCatalogEntry) StoreName() string {
	if e.FolderName != "" {
		return e.FolderName
	}
	return e.FileName
}

func (e RepositoryCatalogEntry) Document() string {
	raw, err := json.Marshal(repositoryCatalogDocument{
		FileName:     e.FileName,
		FolderName:   e.FolderName,
		SizeBytes:    e.SizeBytes,
		LastCommitAt: e.LastCommitAt,
	})
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func ParseRepositoryCatalogDocument(id, name, document string) (RepositoryCatalogEntry, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(document)))
	decoder.DisallowUnknownFields()
	var parsed repositoryCatalogDocument
	if err := decoder.Decode(&parsed); err != nil {
		return RepositoryCatalogEntry{}, err
	}
	if parsed.FileName != "" && parsed.FolderName != "" {
		return RepositoryCatalogEntry{}, ErrRepositoryEntryNamesFileAndFolder
	}
	return RepositoryCatalogEntry{
		ID:           id,
		Name:         name,
		FileName:     parsed.FileName,
		FolderName:   parsed.FolderName,
		SizeBytes:    parsed.SizeBytes,
		LastCommitAt: parsed.LastCommitAt,
	}, nil
}

type RepositoryCatalog interface {
	Register(ctx context.Context, entry RepositoryCatalogEntry) error
	Update(ctx context.Context, id string, sizeBytes int64, lastCommitAt string) error
	List(ctx context.Context) ([]RepositoryCatalogEntry, error)
	Lookup(ctx context.Context, id string) (RepositoryCatalogEntry, error)
	Remove(ctx context.Context, id string) error
}
