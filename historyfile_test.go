package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func historyStoreRepo(t *testing.T) (*historyFixture, []string) {
	t.Helper()
	f := newHistoryFixture(t)
	ddl, err := historyIndexDDL(context.Background(), f.rf.sql, f.tables)
	if err != nil {
		t.Fatalf("historyIndexDDL: %v", err)
	}
	return f, ddl
}

func TestHistoryFile_IsCreatedWithTheFiveIndexTablesAndTheirIndexes(t *testing.T) {
	f, ddl := historyStoreRepo(t)
	path := HistoryFilePath(f.dir(), 1)

	if err := createHistoryFile(path, historyFileMaxBytes, ddl); err != nil {
		t.Fatalf("createHistoryFile: %v", err)
	}

	db := historyOpenRaw(t, path, objectstoreModeReadOnly)
	defer db.Close()
	for _, table := range historyIndexTables(f.tables) {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			t.Errorf("table %s in the new history file: %v", table, err)
		}
	}
	var indexes int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'index' AND sql IS NOT NULL").Scan(&indexes); err != nil {
		t.Fatalf("count indexes: %v", err)
	}
	if indexes == 0 {
		t.Errorf("the new history file has no secondary index, want the ones repo.db has")
	}
	if !strings.HasSuffix(path, "history-0001.db") {
		t.Errorf("history file path = %s, want history-0001.db", path)
	}
}

func TestHistoryFile_CreatingAnExistingFileKeepsItsRows(t *testing.T) {
	f, ddl := historyStoreRepo(t)
	path := HistoryFilePath(f.dir(), 1)
	if err := createHistoryFile(path, historyFileMaxBytes, ddl); err != nil {
		t.Fatalf("createHistoryFile: %v", err)
	}
	db := historyOpenRaw(t, path, objectstoreModeReadWrite)
	if _, err := db.Exec(fmt.Sprintf("INSERT INTO %s (tree_id, blob_id) VALUES ('t', 'b')", f.tables.TreeBlobs)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	_ = db.Close()

	if err := createHistoryFile(path, historyFileMaxBytes, ddl); err != nil {
		t.Fatalf("createHistoryFile again: %v", err)
	}

	db = historyOpenRaw(t, path, objectstoreModeReadOnly)
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM " + f.tables.TreeBlobs).Scan(&n); err != nil || n != 1 {
		t.Errorf("rows after a second create = %d, %v; want 1", n, err)
	}
}

func TestHistoryFile_AFileFillsToItsCapAndRefusesMore(t *testing.T) {
	f, ddl := historyStoreRepo(t)
	path := HistoryFilePath(f.dir(), 1)
	const smallCap = 64 * repoFilePageBytes
	if err := createHistoryFile(path, smallCap, ddl); err != nil {
		t.Fatalf("createHistoryFile: %v", err)
	}
	db, err := openObjectstoreDatabase(path, objectstoreModeReadWrite, smallCap/repoFilePageBytes)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	var refusal error
	for i := 0; i < 10000 && refusal == nil; i++ {
		_, refusal = db.Exec(fmt.Sprintf("INSERT INTO %s (tree_id, blob_id) VALUES (?, ?)", f.tables.TreeBlobs), fmt.Sprintf("tree-%06d", i), strings.Repeat("b", 64))
	}

	if !databaseIsFull(refusal) {
		t.Fatalf("filling a history file past its cap answered %v, want SQLite's full refusal", refusal)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > smallCap {
		t.Errorf("history file is %d bytes, %v; want at most %d", info.Size(), err, smallCap)
	}
}

func TestHistoryFile_SegmentsAreSavedAndListedInNumberOrder(t *testing.T) {
	f, _ := historyStoreRepo(t)
	ctx := context.Background()
	if err := createHistorySegmentTable(f.rf.sql); err != nil {
		t.Fatalf("createHistorySegmentTable: %v", err)
	}
	want := []historySegment{
		{number: 1, rowCount: 10, bytes: 4096, sealed: true},
		{number: 2, rowCount: 3, bytes: 8192, pending: true, vacuumDue: true},
	}
	for i := len(want) - 1; i >= 0; i-- {
		if err := saveHistorySegmentRow(f.rf.sql, want[i]); err != nil {
			t.Fatalf("save segment %d: %v", want[i].number, err)
		}
	}
	want[1].pending = false
	if err := saveHistorySegmentRow(f.rf.sql, want[1]); err != nil {
		t.Fatalf("save segment 2 again: %v", err)
	}

	got, err := loadHistorySegments(ctx, f.rf.sql)
	if err != nil {
		t.Fatalf("loadHistorySegments: %v", err)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("segments = %+v, want %+v", got, want)
	}
}

func TestHistoryFile_ASealedFileIsReadOnlyThroughItsReader(t *testing.T) {
	f, ddl := historyStoreRepo(t)
	ctx := context.Background()
	path := HistoryFilePath(f.dir(), 1)
	if err := createHistoryFile(path, historyFileMaxBytes, ddl); err != nil {
		t.Fatalf("createHistoryFile: %v", err)
	}
	if err := saveHistorySegmentRow(f.rf.sql, historySegment{number: 1, sealed: true}); err != nil {
		t.Fatalf("save segment: %v", err)
	}
	files := newHistoryFiles(f.dir())
	defer files.Close()

	dbs, err := files.databases(ctx, transportManager(t, f.rf).db)
	if err != nil || len(dbs) != 1 {
		t.Fatalf("databases = %d, %v; want 1", len(dbs), err)
	}
	err = dbs[0].Exec(fmt.Sprintf("INSERT INTO %s (tree_id, blob_id) VALUES ('t', 'b')", f.tables.TreeBlobs)).Error
	if err == nil {
		t.Errorf("a write through the reader of a sealed history file was taken")
	}
}

func TestHistoryFile_AMissingFileNamedByASegmentAnswersPlainly(t *testing.T) {
	f, _ := historyStoreRepo(t)
	if err := saveHistorySegmentRow(f.rf.sql, historySegment{number: 3, sealed: true}); err != nil {
		t.Fatalf("save segment: %v", err)
	}
	files := newHistoryFiles(f.dir())
	defer files.Close()

	_, err := files.databases(context.Background(), transportManager(t, f.rf).db)

	if !errors.Is(err, ErrHistoryFileMissing) || !errors.Is(err, ErrRepositoryUnreadable) {
		t.Fatalf("databases with history-0003.db missing = %v, want ErrHistoryFileMissing behind ErrRepositoryUnreadable", err)
	}
	if err.Error() != ErrRepositoryUnreadable.Error() {
		t.Errorf("answer = %q, want %q", err.Error(), ErrRepositoryUnreadable.Error())
	}
	if _, statErr := os.Stat(HistoryFilePath(f.dir(), 3)); !os.IsNotExist(statErr) {
		t.Errorf("a read created history-0003.db")
	}
}

func TestHistoryFile_DatabasesListNewestFirst(t *testing.T) {
	f, ddl := historyStoreRepo(t)
	for number := 1; number <= 3; number++ {
		path := HistoryFilePath(f.dir(), number)
		if err := createHistoryFile(path, historyFileMaxBytes, ddl); err != nil {
			t.Fatalf("createHistoryFile %d: %v", number, err)
		}
		db := historyOpenRaw(t, path, objectstoreModeReadWrite)
		if _, err := db.Exec(fmt.Sprintf("INSERT INTO %s (tree_id, blob_id) VALUES (?, 'b')", f.tables.TreeBlobs), fmt.Sprint(number)); err != nil {
			t.Fatalf("insert: %v", err)
		}
		_ = db.Close()
		if err := saveHistorySegmentRow(f.rf.sql, historySegment{number: number, sealed: number < 3}); err != nil {
			t.Fatalf("save segment: %v", err)
		}
	}
	files := newHistoryFiles(f.dir())
	defer files.Close()

	dbs, err := files.databases(context.Background(), transportManager(t, f.rf).db)
	if err != nil {
		t.Fatalf("databases: %v", err)
	}
	var order []string
	for _, db := range dbs {
		var tree string
		if err := db.Table(f.tables.TreeBlobs).Limit(1).Pluck("tree_id", &tree).Error; err != nil {
			t.Fatalf("read: %v", err)
		}
		order = append(order, tree)
	}
	if strings.Join(order, ",") != "3,2,1" {
		t.Errorf("history files read in order %v, want 3,2,1", order)
	}
}
