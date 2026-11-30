package mwanachamagit

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

const (
	objectstoreTestFilesForQuery   = 12
	objectstoreTestTooManyAttached = "too many attached databases"
	objectstoreTestAllRowsQuery    = "SELECT segment, sha FROM object_all ORDER BY segment"
)

type objectstoreTestRow struct {
	segment int
	sha     string
}

func storeWithOneObjectPerFile(t *testing.T, dir string, files int) (*ObjectStore, []objectstoreTestObject) {
	t.Helper()
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestOneObjectFile))
	objects := make([]objectstoreTestObject, 0, files)
	for seed := int64(1); seed <= int64(files); seed++ {
		object := newObjectstoreTestObject(seed, objectstoreTestObjectBytes)
		putObjectstoreTestObject(t, store, object)
		objects = append(objects, object)
	}
	if segments := objectstoreTestSegments(t, store); len(segments) != files {
		t.Fatalf("want %d objects files, got %d", files, len(segments))
	}
	return store, objects
}

func collectObjectstoreTestRows(rows *sql.Rows) ([]objectstoreTestRow, error) {
	var collected []objectstoreTestRow
	for rows.Next() {
		var row objectstoreTestRow
		var raw []byte
		if err := rows.Scan(&row.segment, &raw); err != nil {
			return nil, err
		}
		row.sha = fmt.Sprintf("%x", raw)
		collected = append(collected, row)
	}
	return collected, rows.Err()
}

func TestObjectStore_QueryAllReturnsEveryRowOfTwelveFilesTenAtATime(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, objects := storeWithOneObjectPerFile(t, dir, objectstoreTestFilesForQuery)

	var all []objectstoreTestRow
	var batchSizes []int
	err := store.QueryAll(objectstoreTestAllRowsQuery, nil, func(rows *sql.Rows) error {
		batch, err := collectObjectstoreTestRows(rows)
		batchSizes = append(batchSizes, len(batch))
		all = append(all, batch...)
		return err
	})
	if err != nil {
		t.Fatalf("query all: %v", err)
	}
	if len(all) != objectstoreTestFilesForQuery {
		t.Fatalf("want %d rows, got %d", objectstoreTestFilesForQuery, len(all))
	}
	if len(batchSizes) != 2 || batchSizes[0] != objectsFileMaxAttached || batchSizes[1] != objectstoreTestFilesForQuery-objectsFileMaxAttached {
		t.Fatalf("want batches of 10 then 2, got %v", batchSizes)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].segment < all[j].segment })
	for i, row := range all {
		if row.segment != i+1 || row.sha != objects[i].sha {
			t.Fatalf("row %d is segment %d sha %s, want segment %d sha %s", i, row.segment, row.sha, i+1, objects[i].sha)
		}
	}
}

func TestObjectStore_AttachingEleventhFileInOneStatementFails(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	storeWithOneObjectPerFile(t, dir, objectstoreTestFilesForQuery)

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var failure error
	for number := 1; number <= objectsFileMaxAttached+1 && failure == nil; number++ {
		_, failure = db.Exec(fmt.Sprintf("ATTACH DATABASE ? AS o%d", number), ObjectsFilePath(dir, number))
	}
	if failure == nil || !strings.Contains(failure.Error(), objectstoreTestTooManyAttached) {
		t.Fatalf("want %q on the 11th attach, got %v", objectstoreTestTooManyAttached, failure)
	}
}

func TestObjectStore_QueryAllPassesArgumentsToEveryBatch(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, objects := storeWithOneObjectPerFile(t, dir, objectstoreTestFilesForQuery)

	var found []objectstoreTestRow
	err := store.QueryAll("SELECT segment, sha FROM object_all WHERE segment >= ?", []any{objectstoreTestFilesForQuery}, func(rows *sql.Rows) error {
		batch, err := collectObjectstoreTestRows(rows)
		found = append(found, batch...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].sha != objects[objectstoreTestFilesForQuery-1].sha {
		t.Fatalf("want only the last file's row, got %+v", found)
	}
}

func TestObjectStore_QueryAllStopsAtTheFirstMergeError(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, _ := storeWithOneObjectPerFile(t, dir, objectstoreTestFilesForQuery)
	stop := errors.New("stop")
	calls := 0
	err := store.QueryAll(objectstoreTestAllRowsQuery, nil, func(rows *sql.Rows) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("want the merge error after 1 call, got %v after %d", err, calls)
	}
}

func TestObjectStore_QueryAllWithNoObjectsFilesCallsNothing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	calls := 0
	err := store.QueryAll(objectstoreTestAllRowsQuery, nil, func(rows *sql.Rows) error {
		calls++
		return nil
	})
	if err != nil || calls != 0 {
		t.Fatalf("want no error and no calls, got %v and %d calls", err, calls)
	}
}

func TestObjectStore_QueryAllOverAMissingFileIsAnErrorAndCreatesNothing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, _ := storeWithOneObjectPerFile(t, dir, 3)
	if err := os.Remove(ObjectsFilePath(dir, 2)); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err := store.QueryAll(objectstoreTestAllRowsQuery, nil, func(rows *sql.Rows) error {
		calls++
		return nil
	})
	if !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("want ErrObjectsFileMissing, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("a batch with a missing file must not run, merge was called %d times", calls)
	}
	if objectstoreTestFileExists(ObjectsFilePath(dir, 2)) {
		t.Fatal("the missing objects file was created again")
	}
}

func TestObjectStore_QueryAllOpensTheFilesReadOnly(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store, _ := storeWithOneObjectPerFile(t, dir, 2)
	before := objectstoreTestChecksum(t, ObjectsFilePath(dir, 1))
	err := store.QueryAll("DELETE FROM o1.object", nil, func(rows *sql.Rows) error {
		for rows.Next() {
		}
		return rows.Err()
	})
	if err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("a write through the helper must fail as read only, got %v", err)
	}
	if after := objectstoreTestChecksum(t, ObjectsFilePath(dir, 1)); after != before {
		t.Fatal("a sealed file changed through the helper")
	}
}
