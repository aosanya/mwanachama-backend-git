package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	largeFillBytes      = 39_000_000
	largeFileRowBytes   = 395
	largeFillBatchRows  = 5000
	largeFillPathPrefix = "large/"
	largeUnmovableBytes = 30_600_000
	largeFolderCapBytes = 40_000_000
)

func (f *historyFixture) insertFillerFileRows(from, rows int) error {
	tx, err := f.rf.sql.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(fmt.Sprintf(
		"INSERT INTO %s (id, sha, path, name, extension, size, encoding, created_at, deleted) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		f.tables.Blobs))
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for i := from; i < from+rows; i++ {
		id := fmt.Sprintf("b%07d-0000-4000-8000-%012d", i/1_000_000, i)
		sha := fmt.Sprintf("%040x", i+1)
		name := fmt.Sprintf("file%07d.go", i)
		path := fmt.Sprintf("%sdir%03d/sub%03d/%s", largeFillPathPrefix, i%1000, (i/1000)%1000, name)
		if _, err := stmt.Exec(id, sha, path, name, "go", 1200, "utf-8", "2026-11-30T00:00:00Z", false); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = stmt.Close()
	return tx.Commit()
}

func (f *historyFixture) fillFileRowsTo(t *testing.T, target int64) int {
	t.Helper()
	inserted := 0
	for {
		size := f.databaseBytes(t)
		if size >= target {
			return inserted
		}
		rows := int((target-size)/largeFileRowBytes) + 1
		if rows > largeFillBatchRows {
			rows = largeFillBatchRows
		}
		if err := f.insertFillerFileRows(inserted, rows); err != nil {
			t.Fatalf("fill repository with file rows: %v", err)
		}
		inserted += rows
	}
}

func (f *historyFixture) databaseFiles(t *testing.T) map[string]int64 {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(f.dir(), "*.db"))
	if err != nil {
		t.Fatalf("glob database files: %v", err)
	}
	sizes := map[string]int64{}
	for _, name := range names {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatalf("stat %s: %v", filepath.Base(name), err)
		}
		sizes[filepath.Base(name)] = info.Size()
	}
	return sizes
}

func (f *historyFixture) fillerFileRowsHeldBy(t *testing.T, path string) int {
	t.Helper()
	db := historyOpenRaw(t, path, objectstoreModeReadOnly)
	defer db.Close()
	var tables int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", f.tables.Blobs).Scan(&tables); err != nil {
		t.Fatalf("look for the file table in %s: %v", filepath.Base(path), err)
	}
	if tables == 0 {
		return 0
	}
	var n int
	if err := db.QueryRow(fmt.Sprintf("SELECT count(*) FROM %s WHERE path LIKE ?", f.tables.Blobs), largeFillPathPrefix+"%").Scan(&n); err != nil {
		t.Fatalf("count file rows in %s: %v", filepath.Base(path), err)
	}
	return n
}

func (f *historyFixture) fillerFileRowsByFile(t *testing.T) map[string]int {
	t.Helper()
	held := map[string]int{}
	for name := range f.databaseFiles(t) {
		if name == filepath.Base(f.path) {
			continue
		}
		if n := f.fillerFileRowsHeldBy(t, filepath.Join(f.dir(), name)); n > 0 {
			held[name] = n
		}
	}
	var inMain int
	if err := f.rf.sql.QueryRow(fmt.Sprintf("SELECT count(*) FROM main.%s WHERE path LIKE ?", f.tables.Blobs), largeFillPathPrefix+"%").Scan(&inMain); err != nil {
		t.Fatalf("count file rows in the main file: %v", err)
	}
	if inMain > 0 {
		held[filepath.Base(f.path)] = inMain
	}
	return held
}

func requireEveryDatabaseFileUnderTheCap(t *testing.T, when string, sizes map[string]int64) {
	t.Helper()
	for name, size := range sizes {
		if size > largeFolderCapBytes {
			t.Errorf("%s: %s is %d bytes, over %d", when, name, size, largeFolderCapBytes)
		}
	}
}

func TestLarge_AWriteIntoARepositoryWhoseFileRowsAloneNearlyFillTheMainFileLeavesItUnderTheMoveMark(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillFileRowsTo(t, largeFillBytes)
	before := f.toolAnswers(t)

	written, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"})

	if err != nil {
		t.Fatalf("a write into a repository of about 98,000 file versions answered %v, want it taken", err)
	}
	if size := f.databaseBytes(t); size >= historyMoveAtBytes {
		t.Errorf("the main file holds %d bytes after the write, want under %d", size, historyMoveAtBytes)
	}
	requireSameAnswers(t, "after the write", before, f.toolAnswers(t))
	branch, err := f.rf.GetBranch(context.Background(), f.trigger.ID)
	if err != nil || branch.HeadCommitID != written.ID {
		t.Errorf("head = %q, %v; want %q", branch.HeadCommitID, err, written.ID)
	}
}

func TestLarge_FileRowsAreSpreadOverFilesThatEachStayUnderTheCapAndNoneIsLost(t *testing.T) {
	f := newHistoryFixture(t)
	inserted := f.fillFileRowsTo(t, largeFillBytes)

	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"}); err != nil {
		t.Fatalf("write: %v", err)
	}

	requireEveryDatabaseFileUnderTheCap(t, "after the write", f.databaseFiles(t))
	held := f.fillerFileRowsByFile(t)
	total := 0
	names := make([]string, 0, len(held))
	for name, n := range held {
		total += n
		names = append(names, name)
	}
	sort.Strings(names)
	if total != inserted {
		t.Errorf("%d of %d file rows are held after the write, in %v", total, inserted, held)
	}
	if len(held) < 2 {
		t.Errorf("the file rows sit in %v, want them in numbered files beside the main file, each under %d bytes", names, largeFolderCapBytes)
	}
	if n := held[filepath.Base(f.path)]; n > 0 {
		t.Errorf("%d file rows stay in the main file", n)
	}
}

func TestLarge_APushIntoSuchARepositoryIsTakenAndACloneReturnsItsFiles(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	parent := t.TempDir()
	transportGit(t, parent, "clone", f.serve(t), "copy")
	work := filepath.Join(parent, "copy")
	transportGit(t, work, "checkout", "-b", "pushed")
	transportCommit(t, work, "e.txt", "epsilon\n", "add e")
	f.fillFileRowsTo(t, largeFillBytes)

	out, err := transportGitMayFail(work, "push", "origin", "pushed")

	if err != nil {
		t.Fatalf("a push into a repository of about 98,000 file versions failed: %s", out)
	}
	if size := f.databaseBytes(t); size >= historyMoveAtBytes {
		t.Errorf("the main file holds %d bytes after the push, want under %d", size, historyMoveAtBytes)
	}
	requireEveryDatabaseFileUnderTheCap(t, "after the push", f.databaseFiles(t))
	again := t.TempDir()
	transportGit(t, again, "clone", "--branch", "pushed", f.serve(t), "again")
	content, readErr := os.ReadFile(filepath.Join(again, "again", "e.txt"))
	if readErr != nil || string(content) != "epsilon\n" {
		t.Errorf("e.txt in a new clone = %q, %v; want %q", content, readErr, "epsilon\n")
	}
	if !strings.Contains(transportGit(t, filepath.Join(again, "again"), "log", "--format=%s", "pushed"), "add e") {
		t.Errorf("the pushed commit is not in the new clone")
	}
}

func TestLarge_PastTheCeilingANewSaveIsRefusedInPlainWordsAndReadsStillAnswer(t *testing.T) {
	f := newHistoryFixture(t)
	headTree := f.head().TreeID
	for f.databaseBytes(t) < largeUnmovableBytes {
		if err := f.insertFillerLinks(headTree, historyFillBatchRows); err != nil {
			t.Fatalf("fill the head tree with links: %v", err)
		}
	}
	before := f.toolAnswers(t)

	_, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n"})

	if !errors.Is(err, ErrRepositoryFull) {
		t.Fatalf("a save into a repository whose live heads alone hold %d bytes answered %v, want %v", largeUnmovableBytes, err, ErrRepositoryFull)
	}
	for _, word := range lastResortWords {
		assertWordAbsent(t, "the refusal", err.Error(), word)
	}
	requireSameAnswers(t, "after the refusal", before, f.toolAnswers(t))
}

func TestLarge_OnlyTheDefaultBranchKeepsItsQuickListInAVeryLargeRepository(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillFileRowsTo(t, largeFillBytes)
	ctx := context.Background()
	for _, branchID := range []string{f.trigger.ID, f.main.ID, f.early.ID} {
		if _, err := f.rf.WriteFile(ctx, WriteFileRequest{BranchID: branchID, Path: "g.txt", Content: "gamma\n"}); err != nil {
			t.Fatalf("write to %s: %v", branchID, err)
		}
	}

	var listed []string
	if err := transportManager(t, f.rf).db.Raw("SELECT branch_id FROM head_file_branch WHERE row_count > 0 ORDER BY branch_id").Scan(&listed).Error; err != nil {
		t.Fatalf("branches with a quick list: %v", err)
	}

	if len(listed) != 1 || listed[0] != f.main.ID {
		t.Errorf("branches with a quick list = %v, want only the default branch %s", listed, f.main.ID)
	}
}
