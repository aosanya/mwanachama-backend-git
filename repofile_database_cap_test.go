package mwanachamagit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	databaseCapBytes     = 40000000
	databaseCapPages     = 9765
	capFillFileBytes     = 3 << 20
	capFillFileCount     = 16
	scratchRowBytes      = 1 << 20
	scratchRowCount      = 60
	databaseFullFragment = "full"
)

func databaseFilesUnder(t *testing.T, dir string) map[string]int64 {
	t.Helper()
	sizes := map[string]int64{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(path, ".db") {
			sizes[path] = info.Size()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return sizes
}

func liftDatabaseCap(t *testing.T, rf *RepoFile) {
	t.Helper()
	if _, err := rf.sql.Exec("PRAGMA max_page_count = 1000000"); err != nil {
		t.Fatalf("lift page cap: %v", err)
	}
}

func requireEveryDatabaseWithinTheCap(t *testing.T, dir string) {
	t.Helper()
	sizes := databaseFilesUnder(t, dir)
	if len(sizes) == 0 {
		t.Fatalf("no database file under %s", dir)
	}
	for path, size := range sizes {
		if size > databaseCapBytes {
			t.Errorf("%s is %d bytes, want at most %d", filepath.Base(path), size, databaseCapBytes)
		}
	}
}

func TestDatabaseCap_EveryConnectionTheModuleOpensCarriesThePageCap(t *testing.T) {
	rf := openRepoFileForTest(t, filepath.Join(t.TempDir(), "cap.db"))
	defer closeRepoFileForTest(t, rf)

	var pages int
	if err := rf.sql.QueryRow("PRAGMA max_page_count").Scan(&pages); err != nil {
		t.Fatalf("read max_page_count: %v", err)
	}

	if pages != databaseCapPages {
		t.Fatalf("max_page_count = %d, want %d", pages, databaseCapPages)
	}
}

func TestDatabaseCap_ADirectInsertPastTheCapIsRefusedBySQLite(t *testing.T) {
	dir := t.TempDir()
	rf := openRepoFileForTest(t, filepath.Join(dir, "cap.db"))
	defer closeRepoFileForTest(t, rf)
	if _, err := rf.sql.Exec("CREATE TABLE scratch (body BLOB)"); err != nil {
		t.Fatalf("create scratch: %v", err)
	}

	var refusal error
	for i := 0; i < scratchRowCount && refusal == nil; i++ {
		_, refusal = rf.sql.Exec("INSERT INTO scratch (body) VALUES (zeroblob(?))", scratchRowBytes)
	}

	if refusal == nil {
		t.Fatalf("inserted %d MiB with no refusal", scratchRowCount)
	}
	if !strings.Contains(refusal.Error(), databaseFullFragment) {
		t.Fatalf("refusal = %v, want SQLite's database-full error", refusal)
	}
	requireEveryDatabaseWithinTheCap(t, dir)
}

func TestDatabaseCap_FilesWrittenPastOneDatabaseFileGoToTheNextObjectsFileAndEveryFileStaysWithinTheCap(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	rf := openRepoFileForTest(t, filepath.Join(dir, repoDatabaseName))
	defer closeRepoFileForTest(t, rf)
	repo, err := rf.InitRepo(ctx, CreateRepoRequest{Name: "full"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := rf.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v", err)
	}
	branch := branches[0]

	contents := map[string]string{}
	for i := 0; i < capFillFileCount; i++ {
		path := fmt.Sprintf("bulk/file-%02d.txt", i)
		contents[path] = bigText(int64(i+1), capFillFileBytes)
		if _, err := rf.WriteFile(ctx, WriteFileRequest{BranchID: branch.ID, Path: path, Content: contents[path]}); err != nil {
			t.Fatalf("WriteFile %s: %v", path, err)
		}
	}

	for path, want := range contents {
		blob, err := rf.ReadFile(ctx, branch.ID, path)
		if err != nil || blob.Content != want {
			t.Errorf("%s does not read back after %d MiB were written (error %v)", path, capFillFileCount*capFillFileBytes>>20, err)
		}
	}
	objectsFiles := 0
	for path := range databaseFilesUnder(t, dir) {
		if strings.HasPrefix(filepath.Base(path), "objects-") {
			objectsFiles++
		}
	}
	if objectsFiles < 2 {
		t.Errorf("%d MiB of files filled %d objects files, want at least 2", capFillFileCount*capFillFileBytes>>20, objectsFiles)
	}
	requireEveryDatabaseWithinTheCap(t, dir)
}
