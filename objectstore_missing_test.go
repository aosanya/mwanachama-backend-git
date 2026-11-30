package mwanachamagit

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func fillTwoObjectsFiles(t *testing.T, dir string) (*ObjectStore, objectstoreTestObject, objectstoreTestObject) {
	t.Helper()
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestOneObjectFile))
	inFirstFile := newObjectstoreTestObject(1, objectstoreTestObjectBytes)
	inSecondFile := newObjectstoreTestObject(2, objectstoreTestObjectBytes)
	putObjectstoreTestObject(t, store, inFirstFile)
	putObjectstoreTestObject(t, store, inSecondFile)
	if segments := objectstoreTestSegments(t, store); len(segments) != 2 {
		t.Fatalf("want 2 objects files, got %+v", segments)
	}
	return store, inFirstFile, inSecondFile
}

func objectstoreTestDirectoryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestObjectStore_GetFromAMissingSealedFileIsAnErrorAndCreatesNothing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, inFirstFile, _ := fillTwoObjectsFiles(t, dir)
	namesBefore := objectstoreTestDirectoryNames(t, dir)
	if err := os.Remove(ObjectsFilePath(dir, 1)); err != nil {
		t.Fatal(err)
	}

	_, err := store.Get(inFirstFile.sha)
	if !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("want ErrObjectsFileMissing, got %v", err)
	}
	if errors.Is(err, ErrObjectNotFound) {
		t.Fatal("a missing file is not the same answer as an unknown sha")
	}
	if objectstoreTestFileExists(ObjectsFilePath(dir, 1)) {
		t.Fatal("the missing objects file was created again on a read")
	}
	if got := objectstoreTestDirectoryNames(t, dir); len(got) != len(namesBefore)-1 {
		t.Fatalf("directory had %v, now has %v: only the removed file may differ", namesBefore, got)
	}
}

func TestObjectStore_GetFromAMissingFillingFileIsAnErrorAndCreatesNothing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, _, inSecondFile := fillTwoObjectsFiles(t, dir)
	if err := os.Remove(ObjectsFilePath(dir, 2)); err != nil {
		t.Fatal(err)
	}

	_, err := store.Get(inSecondFile.sha)
	if !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("want ErrObjectsFileMissing, got %v", err)
	}
	if objectstoreTestFileExists(ObjectsFilePath(dir, 2)) {
		t.Fatal("the missing objects file was created again on a read")
	}
}

func TestObjectStore_PutIntoAMissingFillingFileIsAnErrorAndCreatesNothing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, _, _ := fillTwoObjectsFiles(t, dir)
	if err := os.Remove(ObjectsFilePath(dir, 2)); err != nil {
		t.Fatal(err)
	}

	fresh := newObjectstoreTestObject(3, objectstoreTestTinyBytes)
	err := store.Put(fresh.sha, objectstoreTestBlobKind, fresh.data)
	if !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("want ErrObjectsFileMissing, got %v", err)
	}
	if objectstoreTestFileExists(ObjectsFilePath(dir, 2)) {
		t.Fatal("the missing objects file was created again on a write")
	}
	if objectstoreTestFileExists(ObjectsFilePath(dir, 3)) {
		t.Fatal("a third file was started because the second was gone")
	}
}

func TestObjectStore_AnUnknownShaIsNotFoundWhileAFileIsMissing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, _, _ := fillTwoObjectsFiles(t, dir)
	if err := os.Remove(ObjectsFilePath(dir, 1)); err != nil {
		t.Fatal(err)
	}
	_, err := store.Get(newObjectstoreTestObject(99, objectstoreTestTinyBytes).sha)
	if !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("a filter that says no needs no file: want ErrObjectNotFound, got %v", err)
	}
}

func TestObjectStore_OpeningWithoutRepoDatabaseIsAnErrorAndCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenObjectStore(dir)
	if err == nil {
		_ = store.Close()
	}
	if !errors.Is(err, ErrRepoDatabaseMissing) {
		t.Fatalf("want ErrRepoDatabaseMissing, got %v", err)
	}
	if names := objectstoreTestDirectoryNames(t, dir); len(names) != 0 {
		t.Fatalf("a failed open created %v", names)
	}
}

func TestObjectStore_RepoDatabaseRemovedWhileOpenIsAnErrorOnEveryCall(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, inFirstFile, _ := fillTwoObjectsFiles(t, dir)
	if err := os.Remove(filepath.Join(dir, repoDatabaseName)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Get(inFirstFile.sha); !errors.Is(err, ErrRepoDatabaseMissing) {
		t.Fatalf("get: want ErrRepoDatabaseMissing, got %v", err)
	}
	fresh := newObjectstoreTestObject(3, objectstoreTestTinyBytes)
	if err := store.Put(fresh.sha, objectstoreTestBlobKind, fresh.data); !errors.Is(err, ErrRepoDatabaseMissing) {
		t.Fatalf("put: want ErrRepoDatabaseMissing, got %v", err)
	}
	if _, err := store.Segments(); !errors.Is(err, ErrRepoDatabaseMissing) {
		t.Fatalf("segments: want ErrRepoDatabaseMissing, got %v", err)
	}
	if objectstoreTestFileExists(filepath.Join(dir, repoDatabaseName)) {
		t.Fatal("repo.db was created again")
	}
}
