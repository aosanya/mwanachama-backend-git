package mwanachamagit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	objectsRepoBinaryBytes     = 12288
	objectsRepoTextBytes       = 6000
	objectsRepoProbeBytes      = 96
	objectsRepoProbeStride     = 768
	objectsRepoSelectBlobBytes = "SELECT data FROM object_all WHERE sha = ?"
	objectsRepoStopCommitsName = "stop_commits"
	objectsRepoStopMessage     = "stopped before the repo.db commit"
)

type objectsRepo struct {
	rf   *RepoFile
	m    *gitManager
	dir  string
	repo models.Repository
	main models.Branch
	url  string
}

const objectsRepoPushedBranch = "pushed"

func newObjectsRepo(t *testing.T) objectsRepo {
	t.Helper()
	transportRequireGit(t)
	dir := t.TempDir()
	rf := openRepoFileForTest(t, filepath.Join(dir, repoDatabaseName))
	t.Cleanup(func() { _ = rf.Close() })
	m := transportManager(t, rf)
	ctx := context.Background()
	repo, err := rf.InitRepo(ctx, CreateRepoRequest{Name: featureRepoName})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := rf.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v (%d branches)", err, len(branches))
	}
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return objectsRepo{rf: rf, m: m, dir: dir, repo: repo, main: branches[0], url: srv.URL}
}

func (o objectsRepo) cloneWorkingCopy(t *testing.T) string {
	t.Helper()
	parent := t.TempDir()
	transportGit(t, parent, "clone", o.url, "copy")
	return filepath.Join(parent, "copy")
}

func (o objectsRepo) writeText(t *testing.T, branchID, path, content string) {
	t.Helper()
	_, err := o.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: path, Content: content})
	if err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func (o objectsRepo) readContent(t *testing.T, branchID, path string) models.Blob {
	t.Helper()
	blob, err := o.rf.ReadFile(context.Background(), branchID, path)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", path, err)
	}
	return blob
}

func (o objectsRepo) pushBranch(t *testing.T, files map[string]string) models.Branch {
	t.Helper()
	work := o.cloneWorkingCopy(t)
	transportGit(t, work, "checkout", "-b", objectsRepoPushedBranch)
	for path, content := range files {
		transportCommit(t, work, path, content, "add "+path)
	}
	transportGit(t, work, "push", "origin", objectsRepoPushedBranch)
	branch, err := o.rf.GetBranchByName(context.Background(), o.repo.ID, objectsRepoPushedBranch)
	if err != nil {
		t.Fatalf("GetBranchByName %s: %v", objectsRepoPushedBranch, err)
	}
	return branch
}

func (o objectsRepo) objectCopies(t *testing.T, sha string) [][]byte {
	t.Helper()
	return objectCopiesIn(t, o.dir, sha)
}

func objectCopiesIn(t *testing.T, dir, sha string) [][]byte {
	t.Helper()
	store := openObjectstoreTestStore(t, dir)
	key, err := hex.DecodeString(sha)
	if err != nil {
		t.Fatalf("decode sha %s: %v", sha, err)
	}
	var copies [][]byte
	err = store.QueryAll(objectsRepoSelectBlobBytes, []any{key}, func(rows *sql.Rows) error {
		for rows.Next() {
			var data []byte
			if err := rows.Scan(&data); err != nil {
				return err
			}
			copies = append(copies, data)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("query objects files: %v", err)
	}
	return copies
}

func randomObjectsBytes(seed int64, size int) []byte {
	data := make([]byte, size)
	rand.New(rand.NewSource(seed)).Read(data)
	return data
}

func randomObjectsText(seed int64, size int) string {
	letters := []byte("abcdefghijklmnopqrstuvwxyz     \n")
	source := rand.New(rand.NewSource(seed))
	text := make([]byte, size)
	for i := range text {
		text[i] = letters[source.Intn(len(letters))]
	}
	return string(text)
}

func probesOf(data []byte) [][]byte {
	var probes [][]byte
	for offset := 0; offset+objectsRepoProbeBytes <= len(data); offset += objectsRepoProbeStride {
		probes = append(probes, data[offset:offset+objectsRepoProbeBytes])
	}
	return probes
}

func probesFoundIn(haystack, data []byte) (found, total int) {
	for _, probe := range probesOf(data) {
		total++
		raw := bytes.Count(haystack, probe)
		copied := bytes.Count(haystack, []byte(base64.StdEncoding.EncodeToString(probe)))
		if raw+copied > 0 {
			found++
		}
	}
	return found, total
}

func TestFileBytesExistOnceRawInTheObjectsFilesAndNowhereInRepoDB(t *testing.T) {
	o := newObjectsRepo(t)
	binary := randomObjectsBytes(136, objectsRepoBinaryBytes)
	pushedText := randomObjectsText(1360, objectsRepoTextBytes)
	writtenText := randomObjectsText(1361, objectsRepoTextBytes)

	o.writeText(t, o.main.ID, "README.md", "# widgets\n")
	pushed := o.pushBranch(t, map[string]string{"pushed.txt": pushedText, "blob.bin": string(binary)})
	o.writeText(t, pushed.ID, "written.txt", writtenText)

	files := map[string][]byte{
		"pushed.txt":  []byte(pushedText),
		"blob.bin":    binary,
		"written.txt": []byte(writtenText),
	}

	if got := o.readContent(t, pushed.ID, "pushed.txt").Content; got != pushedText {
		t.Errorf("pushed.txt reads back %d bytes, want the %d pushed", len(got), len(pushedText))
	}
	blobRead := o.readContent(t, pushed.ID, "blob.bin")
	if decoded, err := base64.StdEncoding.DecodeString(blobRead.Content); blobRead.Encoding != "base64" || err != nil || !bytes.Equal(decoded, binary) {
		t.Errorf("blob.bin does not read back as the pushed bytes (encoding %q, decode error %v)", blobRead.Encoding, err)
	}
	if got := o.readContent(t, pushed.ID, "written.txt").Content; got != writtenText {
		t.Errorf("written.txt reads back %d bytes, want the %d written", len(got), len(writtenText))
	}

	repoDatabase, err := os.ReadFile(filepath.Join(o.dir, repoDatabaseName))
	if err != nil {
		t.Fatalf("read repo.db: %v", err)
	}
	for name, raw := range files {
		copies := o.objectCopies(t, gitBlobSHA(raw))
		if len(copies) != 1 {
			t.Errorf("%s: the objects files hold %d copies of its bytes, want exactly 1", name, len(copies))
		} else if !bytes.Equal(copies[0], raw) {
			t.Errorf("%s: the copy in the objects files is not the raw bytes of the file", name)
		}
		if found, total := probesFoundIn(repoDatabase, raw); found > 0 {
			t.Errorf("%s: %d of %d probes of its bytes (raw or base64) are in repo.db, want none", name, found, total)
		}
	}
}

func TestAWriteThatStopsBeforeRepoDBCommitsLeavesTheRepositoryReadable(t *testing.T) {
	o := newObjectsRepo(t)
	ctx := context.Background()
	earlier := map[string]string{
		"earlier.txt":    randomObjectsText(2001, 400),
		"docs/notes.txt": randomObjectsText(2002, 400),
	}
	for path, content := range earlier {
		o.writeText(t, o.main.ID, path, content)
	}
	headBefore, err := o.rf.GetBranch(ctx, o.main.ID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}

	stopCommits := "CREATE TRIGGER " + objectsRepoStopCommitsName + " BEFORE INSERT ON " + o.m.tables.Commits +
		" BEGIN SELECT RAISE(ABORT, '" + objectsRepoStopMessage + "'); END"
	if err := o.m.db.Exec(stopCommits).Error; err != nil {
		t.Fatalf("install the failing hook: %v", err)
	}

	failedContent := randomObjectsText(2003, 900)
	_, err = o.rf.WriteFile(ctx, WriteFileRequest{BranchID: o.main.ID, Path: "failed.txt", Content: failedContent})
	if err == nil || !strings.Contains(err.Error(), objectsRepoStopMessage) {
		t.Fatalf("the write must stop at the failing hook, got %v", err)
	}

	headAfter, err := o.rf.GetBranch(ctx, o.main.ID)
	if err != nil {
		t.Fatalf("GetBranch after the stopped write: %v", err)
	}
	if headAfter.SHA != headBefore.SHA {
		t.Errorf("the branch moved to %s although repo.db did not commit, want it at %s", headAfter.SHA, headBefore.SHA)
	}
	if copies := o.objectCopies(t, gitBlobSHA([]byte(failedContent))); len(copies) != 1 {
		t.Errorf("the stopped write left %d copies of its bytes in the objects files, want 1 (bytes go in before repo.db commits)", len(copies))
	}
	for path, content := range earlier {
		if got := o.readContent(t, o.main.ID, path).Content; got != content {
			t.Errorf("%s no longer reads back after the stopped write", path)
		}
	}
	cloned := o.cloneWorkingCopy(t)
	for path, content := range earlier {
		got, err := os.ReadFile(filepath.Join(cloned, path))
		if err != nil || string(got) != content {
			t.Errorf("clone after the stopped write: %s = %d bytes, error %v, want its %d bytes", path, len(got), err, len(content))
		}
	}
	if _, err := os.Stat(filepath.Join(cloned, "failed.txt")); err == nil {
		t.Errorf("clone after the stopped write holds failed.txt, which never committed")
	}

	if err := o.m.db.Exec("DROP TRIGGER " + objectsRepoStopCommitsName).Error; err != nil {
		t.Fatalf("remove the failing hook: %v", err)
	}
	o.writeText(t, o.main.ID, "failed.txt", failedContent)
	if got := o.readContent(t, o.main.ID, "failed.txt").Content; got != failedContent {
		t.Errorf("the retried write reads back %d bytes, want the %d written", len(got), len(failedContent))
	}
	if copies := o.objectCopies(t, gitBlobSHA([]byte(failedContent))); len(copies) != 1 {
		t.Errorf("after the retry the objects files hold %d copies of its bytes, want 1", len(copies))
	}
}

func TestAMergedFileIsStoredOnceRawInTheObjectsFiles(t *testing.T) {
	rf, repo, def := conflictOpen(t, nil)
	conflictWrite(t, rf, def.ID, conflictPath, conflictBase)
	feature := conflictBranchFrom(t, rf, repo.ID, def.ID, "feature/a")
	conflictWrite(t, rf, feature.ID, conflictPath, conflictReplaceLine(conflictBase, 1, "top from branch"))
	conflictWrite(t, rf, def.ID, conflictPath, conflictReplaceLine(conflictBase, 9, "bottom from default"))
	if _, err := rf.MergeBranch(context.Background(), feature.ID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}

	merged := conflictRead(t, rf, def.ID, conflictPath)
	dir := filepath.Dir(rf.Path())
	copies := objectCopiesIn(t, dir, gitBlobSHA([]byte(merged)))
	if len(copies) != 1 || !bytes.Equal(copies[0], []byte(merged)) {
		t.Errorf("the objects files hold %d copies of the merged file, want 1 holding its bytes", len(copies))
	}
	repoDatabase, err := os.ReadFile(rf.Path())
	if err != nil {
		t.Fatalf("read repo.db: %v", err)
	}
	if bytes.Contains(repoDatabase, []byte("top from branch")) {
		t.Errorf("repo.db holds text of the merged file, want it only in the objects files")
	}
}

func TestARepositoryNotNamedRepoDBMustBeConvertedBeforeItStoresOrReadsBytes(t *testing.T) {
	o := newObjectsRepo(t)
	o.writeText(t, o.main.ID, "kept.txt", "kept")
	if err := o.rf.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	oldLayout := filepath.Join(t.TempDir(), "old-layout.db")
	if err := os.Rename(filepath.Join(o.dir, repoDatabaseName), oldLayout); err != nil {
		t.Fatalf("rename into the old layout: %v", err)
	}
	old := openRepoFileForTest(t, oldLayout)
	t.Cleanup(func() { _ = old.Close() })
	ctx := context.Background()

	if _, err := old.WriteFile(ctx, WriteFileRequest{BranchID: o.main.ID, Path: "new.txt", Content: "new"}); !errors.Is(err, ErrRepositoryMustBeConverted) {
		t.Errorf("WriteFile on an old-layout file = %v, want ErrRepositoryMustBeConverted", err)
	}
	if _, err := old.ReadFile(ctx, o.main.ID, "kept.txt"); !errors.Is(err, ErrRepositoryMustBeConverted) {
		t.Errorf("ReadFile on an old-layout file = %v, want ErrRepositoryMustBeConverted", err)
	}
	if _, err := old.Log(ctx, o.main.ID, LogFilter{}); err != nil {
		t.Errorf("Log on an old-layout file needs no file bytes and must still work: %v", err)
	}
	if _, err := os.Stat(ObjectsFilePath(filepath.Dir(oldLayout), firstObjectsFileNumber)); err == nil {
		t.Errorf("an old-layout file got an objects file beside it")
	}
}

func TestATamperedObjectIsRefusedOnReadAndOnClone(t *testing.T) {
	o := newObjectsRepo(t)
	content := randomObjectsText(3001, 500)
	o.writeText(t, o.main.ID, "tampered.txt", content)
	sha := gitBlobSHA([]byte(content))
	key, err := hex.DecodeString(sha)
	if err != nil {
		t.Fatalf("decode sha: %v", err)
	}
	objectsDB, err := sql.Open("sqlite", ObjectsFilePath(o.dir, firstObjectsFileNumber))
	if err != nil {
		t.Fatalf("open objects file: %v", err)
	}
	defer objectsDB.Close()
	forged := []byte(randomObjectsText(3002, 500))
	if _, err := objectsDB.Exec("UPDATE object SET data = ? WHERE sha = ?", forged, key); err != nil {
		t.Fatalf("forge the object: %v", err)
	}

	if _, err := o.rf.ReadFile(context.Background(), o.main.ID, "tampered.txt"); !errors.Is(err, ErrContentTampered) {
		t.Errorf("ReadFile of a forged object = %v, want ErrContentTampered", err)
	}
	parent := t.TempDir()
	if _, err := transportGitMayFail(parent, "clone", o.url, "copy"); err == nil {
		t.Errorf("a clone served a forged object")
	}
}

func TestGraphResultsCarryTheTextOfFilesKeptInTheObjectsFiles(t *testing.T) {
	o := newObjectsRepo(t)
	content := randomObjectsText(3003, 300)
	o.writeText(t, o.main.ID, "graph.txt", content)

	result, err := o.rf.QueryGraph(context.Background(), QueryGraphRequest{BranchID: o.main.ID})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	if len(result.Nodes) != 1 || result.Nodes[0].Properties["content"] != content {
		t.Errorf("QueryGraph nodes = %+v, want one blob whose content is the written text", result.Nodes)
	}
}
