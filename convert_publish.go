package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const unfinishedMarkName = "unfinished"

func (c *converter) publish(ctx context.Context, run *convertRun, catalog RepositoryCatalog, previous *RepositoryCatalogEntry, working, final string) (ConvertedRepository, error) {
	converted, entry, err := describeConverted(run, previous, working, filepath.Base(final))
	if err == nil {
		err = moveIntoPlaceAsUnfinished(working, final)
	}
	if err != nil {
		_ = os.RemoveAll(working)
		return ConvertedRepository{}, err
	}
	if err := swapCatalogEntry(ctx, catalog, previous, entry); err != nil {
		return ConvertedRepository{}, errors.Join(err, discardFolder(final, working))
	}
	if err := markFinished(final); err != nil {
		return ConvertedRepository{}, errors.Join(err, withdrawCatalogEntry(ctx, catalog, previous, entry))
	}
	return converted, nil
}

func describeConverted(run *convertRun, previous *RepositoryCatalogEntry, working, name string) (ConvertedRepository, RepositoryCatalogEntry, error) {
	size, err := repositoryFolderBytes(working)
	if err != nil {
		return ConvertedRepository{}, RepositoryCatalogEntry{}, err
	}
	files, err := convertedFiles(working)
	if err != nil {
		return ConvertedRepository{}, RepositoryCatalogEntry{}, err
	}
	entry := RepositoryCatalogEntry{ID: run.repo.ID, Name: run.repo.Name, FolderName: name, SizeBytes: size}
	if previous != nil {
		entry.LastCommitAt = previous.LastCommitAt
	}
	return ConvertedRepository{
		ID: entry.ID, Name: entry.Name, FolderName: entry.FolderName, Files: files,
		Blobs: len(run.survey.blobs), Stubs: len(run.survey.stubs),
	}, entry, nil
}

func swapCatalogEntry(ctx context.Context, catalog RepositoryCatalog, previous *RepositoryCatalogEntry, entry RepositoryCatalogEntry) error {
	if previous != nil {
		if err := catalog.Remove(ctx, previous.ID); err != nil && !errors.Is(err, ErrRepositoryNotCatalogued) {
			return err
		}
	}
	err := catalog.Register(ctx, entry)
	if err != nil && previous != nil {
		return errors.Join(err, catalog.Register(ctx, *previous))
	}
	return err
}

func withdrawCatalogEntry(ctx context.Context, catalog RepositoryCatalog, previous *RepositoryCatalogEntry, entry RepositoryCatalogEntry) error {
	if previous != nil {
		return swapCatalogEntry(ctx, catalog, &entry, *previous)
	}
	return catalog.Remove(ctx, entry.ID)
}

func requireNothingOrAnUnfinishedFolder(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	unfinished, err := isUntouchedUnfinishedFolder(path)
	if err != nil || unfinished {
		return err
	}
	if !fileExists(filepath.Join(path, repoDatabaseName)) {
		return fmt.Errorf("%s is already there and is left as it is", path)
	}
	slog.Default().Warn("the folder already holds a repository and is left as it is", "folder", path)
	return convertRefusal{ErrRepositoryUpToDate}
}

func isUntouchedUnfinishedFolder(folder string) (bool, error) {
	recorded, err := os.ReadFile(filepath.Join(folder, unfinishedMarkName))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	current, err := folderFingerprint(folder)
	return err == nil && current == string(recorded), err
}

func folderFingerprint(folder string) (string, error) {
	listed, err := os.ReadDir(folder)
	if err != nil {
		return "", err
	}
	var fingerprint strings.Builder
	for _, entry := range listed {
		if entry.Name() == unfinishedMarkName {
			continue
		}
		digest, err := fileDigest(filepath.Join(folder, entry.Name()))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&fingerprint, "%s %s\n", digest, entry.Name())
	}
	return fingerprint.String(), nil
}

func moveIntoPlaceAsUnfinished(working, final string) error {
	if err := markUnfinished(working); err != nil {
		return err
	}
	if err := os.Rename(working, final); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(final))
}

func markUnfinished(folder string) error {
	fingerprint, err := folderFingerprint(folder)
	if err != nil {
		return err
	}
	mark, err := os.Create(filepath.Join(folder, unfinishedMarkName))
	if err != nil {
		return err
	}
	_, writeErr := mark.WriteString(fingerprint)
	if err := errors.Join(writeErr, mark.Sync(), mark.Close()); err != nil {
		return err
	}
	return syncDirectory(folder)
}

func markFinished(folder string) error {
	if err := os.Remove(filepath.Join(folder, unfinishedMarkName)); err != nil {
		return err
	}
	return syncDirectory(folder)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func discardFolder(path, working string) error {
	if err := os.RemoveAll(working); err != nil {
		return err
	}
	if err := os.Rename(path, working); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(working)
}
