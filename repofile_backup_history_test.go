package mwanachamagit

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	backupHistoryTestPattern = "history-%04d.db"
	backupHistoryTestGlob    = "history-[0-9][0-9][0-9][0-9].db"
	backupHistorySegmentDDL  = `CREATE TABLE IF NOT EXISTS history_segment (
  number INTEGER PRIMARY KEY,
  row_count INTEGER NOT NULL,
  bytes INTEGER NOT NULL,
  sealed INTEGER NOT NULL,
  pending INTEGER NOT NULL,
  vacuum_due INTEGER NOT NULL)`
)

type backupHistorySpec struct {
	number  int
	sealed  bool
	pending bool
}

var backupHistorySpecs = []backupHistorySpec{
	{number: 1, sealed: true},
	{number: 2, sealed: true},
	{number: 3, pending: true},
}

type backupHistoryTables struct {
	commits string
	all     []string
}

func backupHistoryTableNames(t *testing.T, repoPath string) backupHistoryTables {
	t.Helper()
	rf := openRepoFileForTest(t, repoPath)
	defer closeRepoFileForTest(t, rf)
	set := transportManager(t, rf).tables
	return backupHistoryTables{
		commits: set.Commits,
		all:     []string{set.Commits, set.CommitParents, set.Trees, set.TreeBlobs, set.TreeSubtrees},
	}
}

func backupHistoryFileName(number int) string {
	return fmt.Sprintf(backupHistoryTestPattern, number)
}

func backupHistoryDDL(t *testing.T, repoPath string, tables []string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+repoPath+"?mode=ro")
	if err != nil {
		t.Fatalf("open %s: %v", repoPath, err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND tbl_name IN (?, ?, ?, ?, ?) ORDER BY type DESC, name`,
		tables[0], tables[1], tables[2], tables[3], tables[4])
	if err != nil {
		t.Fatalf("read index DDL: %v", err)
	}
	defer rows.Close()
	var ddl []string
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			t.Fatalf("scan index DDL: %v", err)
		}
		ddl = append(ddl, statement)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read index DDL: %v", err)
	}
	return ddl
}

func backupWriteHistoryFile(t *testing.T, dir string, spec backupHistorySpec, tables backupHistoryTables, ddl []string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, backupHistoryFileName(spec.number)))
	if err != nil {
		t.Fatalf("open history file %d: %v", spec.number, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, statement := range ddl {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("history file %d: %v", spec.number, err)
		}
	}
	quoted := strings.ReplaceAll(filepath.Join(dir, repoDatabaseName), "'", "''")
	if _, err := db.Exec(fmt.Sprintf("ATTACH DATABASE '%s' AS src", quoted)); err != nil {
		t.Fatalf("attach repo.db: %v", err)
	}
	copyRows := fmt.Sprintf(`INSERT INTO "%s" SELECT * FROM src."%s" LIMIT 1 OFFSET %d`, tables.commits, tables.commits, spec.number-1)
	if _, err := db.Exec(copyRows); err != nil {
		t.Fatalf("history file %d: copy commit rows: %v", spec.number, err)
	}
}

func backupSaveHistorySegments(t *testing.T, dir string, specs []backupHistorySpec) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, repoDatabaseName))
	if err != nil {
		t.Fatalf("open repo.db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(backupHistorySegmentDDL); err != nil {
		t.Fatalf("create history_segment: %v", err)
	}
	for _, spec := range specs {
		info, err := os.Stat(filepath.Join(dir, backupHistoryFileName(spec.number)))
		if err != nil {
			t.Fatalf("stat history file %d: %v", spec.number, err)
		}
		_, err = db.Exec(`INSERT INTO history_segment (number, row_count, bytes, sealed, pending, vacuum_due) VALUES (?, 1, ?, ?, ?, 0)`,
			spec.number, info.Size(), backupFlag(spec.sealed), backupFlag(spec.pending))
		if err != nil {
			t.Fatalf("save history_segment %d: %v", spec.number, err)
		}
	}
}

func backupFlag(on bool) int {
	if on {
		return 1
	}
	return 0
}

func backupSeedFolderWithHistory(t *testing.T, root, name, label string) backupSeededFolder {
	t.Helper()
	seeded := backupSeedFolder(t, root, name, label, 3)
	dir := filepath.Join(root, name)
	repoPath := filepath.Join(dir, repoDatabaseName)
	tables := backupHistoryTableNames(t, repoPath)
	ddl := backupHistoryDDL(t, repoPath, tables.all)
	for _, spec := range backupHistorySpecs {
		backupWriteHistoryFile(t, dir, spec, tables, ddl)
	}
	backupSaveHistorySegments(t, dir, backupHistorySpecs)
	return seeded
}

func backupHistoryCommitRows(t *testing.T, repoPath, historyPath string) int {
	t.Helper()
	tables := backupHistoryTableNames(t, repoPath)
	db, err := sql.Open("sqlite", "file:"+historyPath+"?mode=ro")
	if err != nil {
		t.Fatalf("open %s: %v", historyPath, err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM "%s"`, tables.commits)).Scan(&count); err != nil {
		t.Fatalf("count commits in %s: %v", filepath.Base(historyPath), err)
	}
	return count
}

func backupRestoreFolder(t *testing.T, backupRoot, targetRoot, name string) {
	t.Helper()
	backupCopyFolderFiles(t, filepath.Join(backupRoot, name), filepath.Join(targetRoot, name))
}

func backupCopyFolderFiles(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dstDir, err)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatalf("read %s: %v", srcDir, err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(srcDir, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dstDir, entry.Name()), data, 0o644); err != nil {
			t.Fatalf("copy %s: %v", entry.Name(), err)
		}
	}
}

func backupAssertSameBytes(t *testing.T, label, wantPath, gotPath string) {
	t.Helper()
	want, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("%s: read %s: %v", label, wantPath, err)
	}
	got, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatalf("%s: read %s: %v", label, gotPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: %s differs from %s (%d bytes, want %d)", label, gotPath, wantPath, len(got), len(want))
	}
}

func TestFolderBackup_HistoryFilesAreRestoredWithTheWholeFolderAndEverySealedFileIsByteIdentical(t *testing.T) {
	src, dst, restored := t.TempDir(), t.TempDir(), t.TempDir()
	seeded := backupSeedFolderWithHistory(t, src, "alpha-id", "alpha")
	srcDir, restoredDir := filepath.Join(src, seeded.name), filepath.Join(restored, seeded.name)

	backupRunAt(t, src, dst, time.Now())
	backupRestoreFolder(t, dst, restored, seeded.name)

	if got, want := backupTreeNames(t, restored), backupTreeNames(t, src); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored folder holds %v, want every file of the source %v", got, want)
	}
	for _, spec := range backupHistorySpecs {
		name := backupHistoryFileName(spec.number)
		if spec.sealed {
			backupAssertSameBytes(t, "sealed history file", filepath.Join(srcDir, name), filepath.Join(restoredDir, name))
		}
		if got, want := backupHistoryCommitRows(t, filepath.Join(restoredDir, repoDatabaseName), filepath.Join(restoredDir, name)),
			backupHistoryCommitRows(t, filepath.Join(srcDir, repoDatabaseName), filepath.Join(srcDir, name)); got != want {
			t.Fatalf("%s holds %d commit rows after the restore, want %d", name, got, want)
		}
	}
	objectsFiles := backupObjectsFileNumbers(t, srcDir)
	for _, name := range objectsFiles[:len(objectsFiles)-1] {
		backupAssertSameBytes(t, "sealed objects file", filepath.Join(srcDir, name), filepath.Join(restoredDir, name))
	}
	backupAssertFolderOpens(t, "restored folder", restored, seeded)
}

func TestFolderBackup_CopiesRepoDbFirstThenHistoryFilesThenObjectsFiles(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolderWithHistory(t, src, "alpha-id", "alpha")

	status := backupRunAt(t, src, dst, time.Now())

	var listed []string
	for _, file := range status.Files {
		if strings.HasPrefix(file.Name, seeded.name+"/") {
			listed = append(listed, strings.TrimPrefix(file.Name, seeded.name+"/"))
		}
	}
	if len(listed) == 0 || listed[0] != repoDatabaseName {
		t.Fatalf("status lists %v, want %s first", listed, repoDatabaseName)
	}
	historyCount := 0
	for i, name := range listed[1:] {
		isHistory, _ := filepath.Match(backupHistoryTestGlob, name)
		if isHistory {
			historyCount++
			if i != historyCount-1 {
				t.Fatalf("status lists %v, want every history file before the objects files", listed)
			}
		}
	}
	if historyCount != len(backupHistorySpecs) {
		t.Fatalf("status lists %d history files in %v, want %d", historyCount, listed, len(backupHistorySpecs))
	}
	repoCopied := backupModTime(t, filepath.Join(dst, seeded.name, repoDatabaseName))
	var lastHistory time.Time
	for _, spec := range backupHistorySpecs {
		copied := backupModTime(t, filepath.Join(dst, seeded.name, backupHistoryFileName(spec.number)))
		if copied.Before(repoCopied) {
			t.Fatalf("%s was written at %v, before repo.db at %v", backupHistoryFileName(spec.number), copied, repoCopied)
		}
		if copied.After(lastHistory) {
			lastHistory = copied
		}
	}
	for _, name := range backupObjectsFileNumbers(t, filepath.Join(dst, seeded.name)) {
		if copied := backupModTime(t, filepath.Join(dst, seeded.name, name)); copied.Before(lastHistory) {
			t.Fatalf("%s was written at %v, before the last history file at %v", name, copied, lastHistory)
		}
	}
}

func TestFolderBackup_SealedHistoryFileWithIdenticalCopyIsNotWrittenAgain(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolderWithHistory(t, src, "alpha-id", "alpha")
	sealed := filepath.Join(dst, seeded.name, backupHistoryFileName(1))
	backupRunAt(t, src, dst, time.Now())
	before := backupModTime(t, sealed)

	backupRunAt(t, src, dst, time.Now().Add(time.Hour))

	if got := backupModTime(t, sealed); !got.Equal(before) {
		t.Fatalf("sealed history file was rewritten (%v, was %v)", got, before)
	}
}

func TestFolderBackup_SealedHistoryFileWhoseCopyDiffersIsReplaced(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolderWithHistory(t, src, "alpha-id", "alpha")
	name := backupHistoryFileName(2)
	backupRunAt(t, src, dst, time.Now())
	if err := os.WriteFile(filepath.Join(dst, seeded.name, name), []byte("damaged"), 0o644); err != nil {
		t.Fatalf("damage the copy: %v", err)
	}

	backupRunAt(t, src, dst, time.Now().Add(time.Hour))

	backupAssertSameBytes(t, "replaced history file", filepath.Join(src, seeded.name, name), filepath.Join(dst, seeded.name, name))
}

func TestFolderBackup_PendingHistoryFileIsCopiedAsAWholeDatabaseNotSkipped(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolderWithHistory(t, src, "alpha-id", "alpha")
	name := backupHistoryFileName(3)
	backupRunAt(t, src, dst, time.Now())
	if err := os.WriteFile(filepath.Join(dst, seeded.name, name), []byte("damaged"), 0o644); err != nil {
		t.Fatalf("damage the copy: %v", err)
	}

	backupRunAt(t, src, dst, time.Now().Add(time.Hour))

	copied := filepath.Join(dst, seeded.name, name)
	if got, want := backupHistoryCommitRows(t, filepath.Join(dst, seeded.name, repoDatabaseName), copied),
		backupHistoryCommitRows(t, filepath.Join(src, seeded.name, repoDatabaseName), filepath.Join(src, seeded.name, name)); got != want {
		t.Fatalf("pending history file holds %d commit rows in the copy, want %d", got, want)
	}
}

func TestFolderBackup_RepoDbNamingAHistoryFileTheSourceLacksFailsTheRun(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolderWithHistory(t, src, "alpha-id", "alpha")
	lost := backupHistoryFileName(2)
	if err := os.Remove(filepath.Join(src, seeded.name, lost)); err != nil {
		t.Fatalf("remove %s: %v", lost, err)
	}

	status, err := BackupRepositoryFolder(context.Background(), src, dst, time.Now)

	if err == nil || status.Succeeded || !strings.Contains(status.Error, lost) {
		t.Fatalf("BackupRepositoryFolder = %+v, %v, want a failed run naming %s", status, err, lost)
	}
}

func TestFolderBackup_BackupOfARepositoryWithMovedRowsRestoresAndReadsEveryOldCommit(t *testing.T) {
	t.Skip("waits for the move and the reads through history files, TD-7268 and TD-7269")
	f := newHistoryFixture(t)
	f.fillTo(t, historyFillOverBytes)
	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"}); err != nil {
		t.Fatalf("WriteFile past the move mark: %v", err)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Fatalf("the write past the move mark moved no rows")
	}
	before := f.toolAnswers(t)
	f.close(t)
	src, dst, restored := t.TempDir(), t.TempDir(), t.TempDir()
	const name = "alpha-id"
	backupCopyFolderFiles(t, f.dir(), filepath.Join(src, name))

	backupRunAt(t, src, dst, time.Now())
	backupRestoreFolder(t, dst, restored, name)

	f.path = filepath.Join(restored, name, repoDatabaseName)
	f.open(t)
	requireSameAnswers(t, "after the restore of a backup", before, f.toolAnswers(t))
}
