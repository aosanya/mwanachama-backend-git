package mwanachamagit

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	folderBackupObjectsPerRepository = 4
	folderBackupWriterObjectBytes    = 300 << 10
)

type backupSeededFolder struct {
	name     string
	branchID string
	messages []string
	objects  []objectstoreTestObject
}

func backupSeedFolder(t *testing.T, root, name, label string, commits int) backupSeededFolder {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", name, err)
	}
	folder := backupSeededFolder{name: name}
	folder.branchID, folder.messages = backupCommitHistory(t, filepath.Join(dir, repoDatabaseName), label, commits)
	store, err := OpenObjectStore(dir, withObjectFileLimit(objectstoreTestOneObjectFile))
	if err != nil {
		t.Fatalf("OpenObjectStore %s: %v", name, err)
	}
	defer store.Close()
	for seed := int64(0); seed < folderBackupObjectsPerRepository; seed++ {
		object := newObjectstoreTestObject(seed+int64(len(label))*100, objectstoreTestObjectBytes)
		putObjectstoreTestObject(t, store, object)
		folder.objects = append(folder.objects, object)
	}
	return folder
}

func backupCommitHistory(t *testing.T, repoDatabasePath, label string, commits int) (string, []string) {
	t.Helper()
	ctx := context.Background()
	rf := openRepoFileForTest(t, repoDatabasePath)
	defer closeRepoFileForTest(t, rf)
	repo, err := rf.InitRepo(ctx, CreateRepoRequest{Name: label})
	if err != nil {
		t.Fatalf("InitRepo %s: %v", label, err)
	}
	branch := historyDefaultBranch(t, rf, repo.ID)
	var messages []string
	for revision := 1; revision <= commits; revision++ {
		text, err := backupWriteRevision(ctx, rf, branch.ID, label, revision)
		if err != nil {
			t.Fatalf("WriteFile %s revision %d: %v", label, revision, err)
		}
		messages = append(messages, text)
	}
	return branch.ID, messages
}

func backupTreeNames(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() == BackupStatusFileName {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		names = append(names, filepath.ToSlash(relative))
		return err
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	sort.Strings(names)
	return names
}

func backupModTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.ModTime()
}

func backupObjectsFileNumbers(t *testing.T, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "objects-*.db"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	names := make([]string, len(paths))
	for i, path := range paths {
		names[i] = filepath.Base(path)
	}
	sort.Strings(names)
	return names
}

func backupRunAt(t *testing.T, src, dst string, at time.Time) BackupStatus {
	t.Helper()
	status, err := BackupRepositoryFolder(context.Background(), src, dst, func() time.Time { return at })
	if err != nil {
		t.Fatalf("BackupRepositoryFolder: %v", err)
	}
	if !status.Succeeded {
		t.Fatalf("status = %+v, want Succeeded", status)
	}
	return status
}

func backupAssertFolderOpens(t *testing.T, label string, root string, seeded backupSeededFolder) {
	t.Helper()
	dir := filepath.Join(root, seeded.name)
	store, err := OpenObjectStore(dir)
	if err != nil {
		t.Fatalf("%s: OpenObjectStore: %v", label, err)
	}
	defer store.Close()
	for _, object := range seeded.objects {
		got, err := store.Get(object.sha)
		if err != nil {
			t.Fatalf("%s: Get %s: %v", label, object.sha, err)
		}
		if !reflect.DeepEqual(got.Data, object.data) {
			t.Fatalf("%s: object %s differs from the one stored", label, object.sha)
		}
	}
	copied := openRepoFileForTest(t, filepath.Join(dir, repoDatabaseName))
	defer closeRepoFileForTest(t, copied)
	backupAssertSameHistory(t, label, copied, seeded.branchID, backupNewestFirst(seeded.messages))
}

func TestFolderBackup_CopiesRepoDbAndEveryObjectsFileOfEveryRepositoryFolder(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	alpha := backupSeedFolder(t, src, "alpha-id", "alpha", 3)
	beta := backupSeedFolder(t, src, "beta-id", "beta", 5)
	if len(backupObjectsFileNumbers(t, filepath.Join(src, alpha.name))) < 2 {
		t.Fatalf("seeded folder holds fewer than two objects files")
	}

	status := backupRunAt(t, src, dst, time.Now())

	if got, want := backupTreeNames(t, dst), backupTreeNames(t, src); !reflect.DeepEqual(got, want) {
		t.Fatalf("backup holds %v, want the files of the source %v", got, want)
	}
	listed := backupStatusFiles(status)
	for _, name := range backupTreeNames(t, dst) {
		bytes, ok := listed[name]
		if !ok || bytes != backupFileSize(t, filepath.Join(dst, filepath.FromSlash(name))) {
			t.Fatalf("status lists %q as %d bytes (listed %v), want the size of its copy", name, bytes, ok)
		}
	}
	if len(listed) != len(backupTreeNames(t, dst)) {
		t.Fatalf("status lists %d files, want %d", len(listed), len(backupTreeNames(t, dst)))
	}
	backupAssertFolderOpens(t, "alpha copy", dst, alpha)
	backupAssertFolderOpens(t, "beta copy", dst, beta)
}

func TestFolderBackup_CopiesRepoDbBeforeTheObjectsFiles(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolder(t, src, "alpha-id", "alpha", 2)

	status := backupRunAt(t, src, dst, time.Now())

	var inFolder []string
	for _, file := range status.Files {
		if strings.HasPrefix(file.Name, seeded.name+"/") {
			inFolder = append(inFolder, file.Name)
		}
	}
	if len(inFolder) < 3 || inFolder[0] != seeded.name+"/"+repoDatabaseName {
		t.Fatalf("status lists %v, want %s/%s first and the objects files after it", inFolder, seeded.name, repoDatabaseName)
	}
	repoCopied := backupModTime(t, filepath.Join(dst, seeded.name, repoDatabaseName))
	for _, name := range backupObjectsFileNumbers(t, filepath.Join(dst, seeded.name)) {
		if objectsCopied := backupModTime(t, filepath.Join(dst, seeded.name, name)); objectsCopied.Before(repoCopied) {
			t.Fatalf("%s was written at %v, before repo.db at %v", name, objectsCopied, repoCopied)
		}
	}
}

func TestFolderBackup_CopyTakenWhileObjectsAreWrittenHoldsEveryFileRepoDbNames(t *testing.T) {
	ctx := context.Background()
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolder(t, src, "live-id", "live", 2)
	writer, err := OpenObjectStore(filepath.Join(src, seeded.name), withObjectFileLimit(objectstoreTestOneObjectFile))
	if err != nil {
		t.Fatalf("OpenObjectStore: %v", err)
	}
	defer writer.Close()

	stop := make(chan struct{})
	started := make(chan struct{})
	var done sync.WaitGroup
	done.Add(1)
	go func() {
		defer done.Done()
		for seed := int64(1000); ; seed++ {
			select {
			case <-stop:
				return
			default:
			}
			object := newObjectstoreTestObject(seed, folderBackupWriterObjectBytes)
			if err := writer.Put(object.sha, objectstoreTestBlobKind, object.data); err != nil {
				t.Errorf("writer Put: %v", err)
				return
			}
			if seed == 1002 {
				close(started)
			}
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Minute):
		close(stop)
		done.Wait()
		t.Fatalf("writer stored nothing before the backup")
	}
	status, backupErr := BackupRepositoryFolder(ctx, src, dst, time.Now)
	close(stop)
	done.Wait()
	if backupErr != nil || !status.Succeeded {
		t.Fatalf("BackupRepositoryFolder = %+v, %v", status, backupErr)
	}

	copied, err := OpenObjectStore(filepath.Join(dst, seeded.name))
	if err != nil {
		t.Fatalf("OpenObjectStore on the copy: %v", err)
	}
	defer copied.Close()
	segments, err := copied.Segments()
	if err != nil || len(segments) == 0 {
		t.Fatalf("copy segments = %+v, %v", segments, err)
	}
	for _, segment := range segments {
		path := ObjectsFilePath(filepath.Join(dst, seeded.name), segment.Number)
		held := backupCountObjects(t, path)
		if held < segment.ObjectCount {
			t.Fatalf("repo.db of the copy says file %d holds %d objects, the copy of it holds %d", segment.Number, segment.ObjectCount, held)
		}
	}
	backupAssertFolderOpens(t, "live copy", dst, seeded)
}

func backupCountObjects(t *testing.T, path string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer db.Close()
	var count int64
	if err := db.QueryRow("SELECT count(*) FROM object").Scan(&count); err != nil {
		t.Fatalf("count objects in %s: %v", path, err)
	}
	return count
}

func TestFolderBackup_FullObjectsFileWithIdenticalCopyIsNotWrittenAgain(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolder(t, src, "alpha-id", "alpha", 2)
	names := backupObjectsFileNumbers(t, filepath.Join(src, seeded.name))
	full, active := names[0], names[len(names)-1]
	first := backupRunAt(t, src, dst, time.Now())
	fullBefore := backupModTime(t, filepath.Join(dst, seeded.name, full))
	activeBefore := backupModTime(t, filepath.Join(dst, seeded.name, active))

	second := backupRunAt(t, src, dst, time.Now().Add(time.Hour))

	if got := backupModTime(t, filepath.Join(dst, seeded.name, full)); !got.Equal(fullBefore) {
		t.Fatalf("full file %s was rewritten (%v, was %v)", full, got, fullBefore)
	}
	if got := backupModTime(t, filepath.Join(dst, seeded.name, active)); !got.After(activeBefore) {
		t.Fatalf("active file %s was not copied again (%v, was %v)", active, got, activeBefore)
	}
	if !reflect.DeepEqual(backupStatusFiles(second), backupStatusFiles(first)) {
		t.Fatalf("second status lists %v, want the same files as the first %v", backupStatusFiles(second), backupStatusFiles(first))
	}
}

func TestFolderBackup_FullObjectsFileWhoseCopyDiffersIsReplaced(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolder(t, src, "alpha-id", "alpha", 2)
	full := backupObjectsFileNumbers(t, filepath.Join(src, seeded.name))[0]
	backupRunAt(t, src, dst, time.Now())
	copyPath := filepath.Join(dst, seeded.name, full)
	if err := os.WriteFile(copyPath, []byte("damaged"), 0o644); err != nil {
		t.Fatalf("damage the copy: %v", err)
	}

	backupRunAt(t, src, dst, time.Now().Add(time.Hour))

	backupAssertFolderOpens(t, "after the damaged copy was replaced", dst, seeded)
}

func TestFolderBackup_FolderWithObjectsFilesButNoRepoDbFailsTheRunAndOthersAreStillCopied(t *testing.T) {
	ctx := context.Background()
	src, dst := t.TempDir(), t.TempDir()
	good := backupSeedFolder(t, src, "good-id", "good", 2)
	damaged := backupSeedFolder(t, src, "damaged-id", "damaged", 2)
	if err := os.Remove(filepath.Join(src, damaged.name, repoDatabaseName)); err != nil {
		t.Fatalf("remove repo.db: %v", err)
	}

	status, err := BackupRepositoryFolder(ctx, src, dst, time.Now)

	if err == nil || status.Succeeded || !strings.Contains(status.Error, damaged.name) {
		t.Fatalf("BackupRepositoryFolder = %+v, %v, want a failed run naming %s", status, err, damaged.name)
	}
	backupAssertFolderOpens(t, "good copy", dst, good)
}

func TestFolderBackup_RepoDbNamingAnObjectsFileTheSourceLacksFailsTheRun(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolder(t, src, "alpha-id", "alpha", 2)
	lost := backupObjectsFileNumbers(t, filepath.Join(src, seeded.name))[0]
	if err := os.Remove(filepath.Join(src, seeded.name, lost)); err != nil {
		t.Fatalf("remove %s: %v", lost, err)
	}

	status, err := BackupRepositoryFolder(context.Background(), src, dst, time.Now)

	if err == nil || status.Succeeded || !strings.Contains(status.Error, lost) {
		t.Fatalf("BackupRepositoryFolder = %+v, %v, want a failed run naming %s", status, err, lost)
	}
}

func TestFolderBackup_FolderWithNoDatabaseFilesIsSkippedAndSingleFileRepositoriesAreStillCopied(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	seeded := backupSeedFolder(t, src, "alpha-id", "alpha", 2)
	single := backupSeedRepo(t, src, "widgets.db", "widgets", 2)
	if err := os.Mkdir(filepath.Join(src, "lost+found"), 0o700); err != nil {
		t.Fatalf("mkdir lost+found: %v", err)
	}

	status := backupRunAt(t, src, dst, time.Now())

	want := append(backupTreeNames(t, filepath.Join(src, seeded.name)), "widgets.db")
	for i := range want[:len(want)-1] {
		want[i] = seeded.name + "/" + want[i]
	}
	sort.Strings(want)
	if got := backupTreeNames(t, dst); !reflect.DeepEqual(got, want) {
		t.Fatalf("backup holds %v, want %v", got, want)
	}
	if got := len(status.Files); got != len(want) {
		t.Fatalf("status lists %d files, want %d", got, len(want))
	}
	copied := openRepoFileForTest(t, filepath.Join(dst, single.fileName))
	defer closeRepoFileForTest(t, copied)
	backupAssertSameHistory(t, "single file copy", copied, single.branchID, backupNewestFirst(single.messages))
}

func TestFolderBackup_StatusNamesFilesWithTheirFolderSoTwoRepositoriesNeverShareAName(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	backupSeedFolder(t, src, "alpha-id", "alpha", 1)
	backupSeedFolder(t, src, "beta-id", "beta", 1)

	status := backupRunAt(t, src, dst, time.Now())

	if want := len(backupTreeNames(t, src)); len(status.Files) != want {
		t.Fatalf("status lists %d files, want the %d of the source", len(status.Files), want)
	}
	seen := map[string]int{}
	for _, file := range status.Files {
		seen[file.Name]++
		if seen[file.Name] > 1 || !strings.Contains(file.Name, "/") {
			t.Fatalf("status file name %q is not unique or carries no folder: %v", file.Name, fmt.Sprint(status.Files))
		}
	}
}
