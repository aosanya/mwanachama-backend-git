package mwanachamagit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

const (
	objectsFileGlob       = "objects-[0-9][0-9][0-9][0-9].db"
	journalFileSuffix     = "-journal"
	sealedSegmentsQuery   = "SELECT number, sealed FROM object_segment"
	segmentTableCheckSQL  = "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'object_segment'"
	repositoryFolderLabel = "BackupRepositoryFolder %s"
)

type backupSegment struct {
	number int
	sealed bool
}

func backupRepositoryDirectory(ctx context.Context, srcRoot, dstRoot, name string, status *BackupStatus) []error {
	srcDir, dstDir := filepath.Join(srcRoot, name), filepath.Join(dstRoot, name)
	names, err := repositoryDatabaseNames(srcDir)
	if err != nil {
		return []error{fmt.Errorf(repositoryFolderLabel+": %w", name, err)}
	}
	if len(names) == 0 {
		return nil
	}
	if names[0] != repoDatabaseName {
		return []error{fmt.Errorf(repositoryFolderLabel+": %s is missing, so %d database files were not copied", name, repoDatabaseName, len(names))}
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return []error{fmt.Errorf(repositoryFolderLabel+": %w", name, err)}
	}
	prefix := name + "/"
	if failures := backupOneFile(ctx, srcDir, dstDir, repoDatabaseName, prefix, status); len(failures) > 0 {
		return failures
	}
	return backupObjectsFiles(ctx, srcDir, dstDir, name, status)
}

func backupObjectsFiles(ctx context.Context, srcDir, dstDir, name string, status *BackupStatus) []error {
	segments, err := readBackupSegments(filepath.Join(dstDir, repoDatabaseName))
	if err != nil {
		return []error{fmt.Errorf(repositoryFolderLabel+": %w", name, err)}
	}
	names, err := repositoryDatabaseNames(srcDir)
	if err != nil {
		return []error{fmt.Errorf(repositoryFolderLabel+": %w", name, err)}
	}
	sealed := map[string]bool{}
	for _, segment := range segments {
		sealed[filepath.Base(ObjectsFilePath(srcDir, segment.number))] = segment.sealed
	}
	var failures []error
	copied := map[string]bool{}
	for _, fileName := range names {
		if fileName == repoDatabaseName {
			continue
		}
		if err := backupObjectsFile(ctx, srcDir, dstDir, fileName, sealed[fileName], name+"/", status); err != nil {
			failures = append(failures, err...)
			continue
		}
		copied[fileName] = true
	}
	for _, segment := range segments {
		if fileName := filepath.Base(ObjectsFilePath(srcDir, segment.number)); !copied[fileName] {
			failures = append(failures, fmt.Errorf(repositoryFolderLabel+": repo.db names %s and the copy does not hold it", name, fileName))
		}
	}
	return failures
}

func backupObjectsFile(ctx context.Context, srcDir, dstDir, fileName string, sealed bool, statusPrefix string, status *BackupStatus) []error {
	srcPath, dstPath := filepath.Join(srcDir, fileName), filepath.Join(dstDir, fileName)
	if !sealed || fileExists(srcPath+journalFileSuffix) {
		return backupOneFile(ctx, srcDir, dstDir, fileName, statusPrefix, status)
	}
	if err := copySealedFile(srcPath, dstPath); err != nil {
		return []error{fmt.Errorf("BackupRepoFile %s: %w", srcPath, err)}
	}
	return recordBackedUpFile(dstPath, statusPrefix+fileName, status)
}

func repositoryDatabaseNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && isRepositoryDatabaseName(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == repoDatabaseName) != (names[j] == repoDatabaseName) {
			return names[i] == repoDatabaseName
		}
		return names[i] < names[j]
	})
	return names, nil
}

func isRepositoryDatabaseName(name string) bool {
	if name == repoDatabaseName {
		return true
	}
	matched, _ := filepath.Match(objectsFileGlob, name)
	return matched
}

func readBackupSegments(repoDatabasePath string) (segments []backupSegment, err error) {
	db, err := sql.Open("sqlite", "file:"+repoDatabasePath+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := db.Close(); err == nil {
			err = closeErr
		}
	}()
	var tables int
	if err := db.QueryRow(segmentTableCheckSQL).Scan(&tables); err != nil || tables == 0 {
		return nil, err
	}
	rows, err := db.Query(sealedSegmentsQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var segment backupSegment
		if err := rows.Scan(&segment.number, &segment.sealed); err != nil {
			return nil, err
		}
		segments = append(segments, segment)
	}
	return segments, rows.Err()
}

func copySealedFile(srcPath, dstPath string) (err error) {
	same, err := sameFileContent(srcPath, dstPath)
	if err != nil || same {
		return err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), backupTempPattern)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dstPath)
}

func sameFileContent(srcPath, dstPath string) (bool, error) {
	dstDigest, err := fileDigest(dstPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	srcDigest, err := fileDigest(srcPath)
	if err != nil {
		return false, err
	}
	return srcDigest == dstDigest, nil
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
