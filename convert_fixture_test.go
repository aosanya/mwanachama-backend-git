package mwanachamagit

import (
	"context"
	"encoding/base64"
	"math/rand"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const oldFileRepoName = "widgets"

type oldRepositoryFile struct {
	folder   string
	path     string
	repo     models.Repository
	catalog  *MemoryRepositoryCatalog
	branches map[string]string
	tag      string
	keyword  string
}

type oldFileWriter struct {
	t    *testing.T
	m    *gitManager
	db   *gorm.DB
	repo models.Repository
}

func openOldFileManager(t *testing.T, path string) (*gitManager, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("open old file %s: %v", path, err)
	}
	handle, err := db.DB()
	if err != nil {
		t.Fatalf("old file handle: %v", err)
	}
	handle.SetMaxOpenConns(1)
	s := engineeringSpec(t)
	if err := Provision(db, s); err != nil {
		t.Fatalf("provision old file: %v", err)
	}
	manager, err := NewGitManager(db, s, nil, nil, nil, withSingleRepository())
	if err != nil {
		t.Fatalf("old file manager: %v", err)
	}
	return manager.(*gitManager), db
}

func closeOldFileManager(t *testing.T, db *gorm.DB) {
	t.Helper()
	handle, err := db.DB()
	if err != nil {
		t.Fatalf("old file handle: %v", err)
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("close old file: %v", err)
	}
}

func (w oldFileWriter) write(branchID, path, content string) models.Commit {
	w.t.Helper()
	commit, err := w.m.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: path, Content: content})
	if err != nil {
		w.t.Fatalf("WriteFile %s: %v", path, err)
	}
	return commit
}

func (w oldFileWriter) writeBinary(branchID, path string, raw []byte) models.Commit {
	w.t.Helper()
	commit, err := w.m.WriteFile(context.Background(), WriteFileRequest{
		BranchID: branchID, Path: path, Content: base64.StdEncoding.EncodeToString(raw), Encoding: encodingBase64,
	})
	if err != nil {
		w.t.Fatalf("WriteFile %s: %v", path, err)
	}
	return commit
}

func (w oldFileWriter) branch(name string) models.Branch {
	w.t.Helper()
	branch, err := w.m.CreateBranch(context.Background(), CreateBranchRequest{RepositoryID: w.repo.ID, Name: name})
	if err != nil {
		w.t.Fatalf("CreateBranch %s: %v", name, err)
	}
	return branch
}

func (w oldFileWriter) blobAt(branchID, path string) models.Blob {
	w.t.Helper()
	blob, err := w.m.ReadFile(context.Background(), branchID, path)
	if err != nil {
		w.t.Fatalf("ReadFile %s: %v", path, err)
	}
	return blob
}

func oldFileBinaryBytes() []byte {
	raw := make([]byte, 4096)
	rand.New(rand.NewSource(139)).Read(raw)
	raw[0], raw[1] = 0, 0xff
	return raw
}

func buildOldRepositoryFile(t *testing.T) oldRepositoryFile {
	t.Helper()
	ctx := context.Background()
	folder := t.TempDir()
	path := filepath.Join(folder, "3c9a5d1e-old.db")
	m, db := openOldFileManager(t, path)
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: oldFileRepoName})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	w := oldFileWriter{t: t, m: m, db: db, repo: repo}
	main, err := m.defaultBranch(ctx, repo.ID)
	if err != nil {
		t.Fatalf("default branch: %v", err)
	}

	w.write(main.ID, "README.md", "# widgets\n")
	w.write(main.ID, "a/b/c/d/deep.txt", "four folders down\n")
	w.writeBinary(main.ID, "img/logo.bin", oldFileBinaryBytes())
	w.write(main.ID, "docs/guide.md", "read me first\n")

	feature := w.branch("feature")
	w.write(feature.ID, "a/b/c/d/deep.txt", "four folders down, changed on feature\n")
	w.write(feature.ID, "src/app.go", "package app\n")
	w.write(main.ID, "docs/guide.md", "read me first, changed on main\n")
	if _, err := m.MergeBranch(ctx, feature.ID); err != nil {
		t.Fatalf("MergeBranch feature: %v", err)
	}

	topic := w.branch("topic")
	w.write(topic.ID, "notes/topic.md", "only on topic\n")
	w.write(topic.ID, "a/b/c/d/e/deeper.txt", "five folders down\n")

	head, err := m.GetBranch(ctx, main.ID)
	if err != nil {
		t.Fatalf("GetBranch main: %v", err)
	}
	tag, err := m.CreateTag(ctx, CreateTagRequest{RepositoryID: repo.ID, Name: "v1.0.0", CommitID: head.HeadCommitID, Message: "first release", TaggerName: "release bot"})
	if err != nil {
		t.Fatalf("CreateTag: %v", err)
	}
	if _, err := m.CreateMergeRequest(ctx, CreateMergeRequestRequest{RepositoryID: repo.ID, SourceBranchID: topic.ID, Title: "topic into main"}); err != nil {
		t.Fatalf("CreateMergeRequest: %v", err)
	}
	keyword, err := m.CreateKeyword(ctx, CreateKeywordRequest{Name: "design", Description: "design notes"})
	if err != nil {
		t.Fatalf("CreateKeyword: %v", err)
	}
	deep := w.blobAt(topic.ID, "a/b/c/d/deep.txt")
	notes := w.blobAt(topic.ID, "notes/topic.md")
	if err := m.CreateEdge(ctx, CreateEdgeRequest{BranchID: topic.ID, FromEntityID: deep.ID, RelationshipName: "tagged_with", ToEntityID: keyword.ID}); err != nil {
		t.Fatalf("CreateEdge tagged_with: %v", err)
	}
	if err := m.CreateEdge(ctx, CreateEdgeRequest{BranchID: topic.ID, FromEntityID: notes.ID, RelationshipName: "references", ToEntityID: deep.ID}); err != nil {
		t.Fatalf("CreateEdge references: %v", err)
	}

	branches := map[string]string{}
	listed, err := m.ListBranches(ctx, repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	for _, b := range listed {
		branches[b.Name] = b.SHA
	}
	closeOldFileManager(t, db)

	catalog := NewMemoryRepositoryCatalog()
	if err := catalog.Register(ctx, RepositoryCatalogEntry{ID: repo.ID, Name: repo.Name, FileName: filepath.Base(path), SizeBytes: oldFileSize(t, path)}); err != nil {
		t.Fatalf("register old file: %v", err)
	}
	return oldRepositoryFile{folder: folder, path: path, repo: repo, catalog: catalog, branches: branches, tag: tag.Name, keyword: keyword.ID}
}

func oldFileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Size()
}

func openOldFileReadOnly(t *testing.T, path string) (*gitManager, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(objectstoreURI(path, objectstoreModeReadOnly)), &gorm.Config{})
	if err != nil {
		t.Fatalf("open old file read only %s: %v", path, err)
	}
	manager, err := NewGitManager(db, engineeringSpec(t), nil, nil, nil, withSingleRepository())
	if err != nil {
		t.Fatalf("old file manager: %v", err)
	}
	return manager.(*gitManager), db
}

func referenceRepositoryOf(t *testing.T, f oldRepositoryFile) string {
	t.Helper()
	m, db := openOldFileReadOnly(t, f.path)
	defer closeOldFileManager(t, db)
	dir := t.TempDir()
	repo, err := gogit.PlainInit(dir, true)
	if err != nil {
		t.Fatalf("init reference: %v", err)
	}
	kinds := map[string]gogitplumbing.ObjectType{
		m.tables.Commits: gogitplumbing.CommitObject,
		m.tables.Trees:   gogitplumbing.TreeObject,
		m.tables.Blobs:   gogitplumbing.BlobObject,
	}
	for table, kind := range kinds {
		var encoded []string
		if err := db.Table(table).Where("data <> ''").Pluck("data", &encoded).Error; err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		for _, data := range encoded {
			putReferenceObject(t, repo, kind, data)
		}
	}
	for name, sha := range f.branches {
		setReferenceRef(t, repo, gogitplumbing.NewBranchReferenceName(name), sha)
	}
	var tags []models.Tag
	if err := db.Table(m.tables.Tags).Where("NOT deleted").Find(&tags).Error; err != nil {
		t.Fatalf("read tags: %v", err)
	}
	for _, tag := range tags {
		setReferenceRef(t, repo, gogitplumbing.NewTagReferenceName(tag.Name), tag.SHA)
	}
	return dir
}

func putReferenceObject(t *testing.T, repo *gogit.Repository, kind gogitplumbing.ObjectType, data string) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatalf("decode %s: %v", kind, err)
	}
	obj := repo.Storer.NewEncodedObject()
	obj.SetType(kind)
	w, err := obj.Writer()
	if err != nil {
		t.Fatalf("object writer: %v", err)
	}
	if _, err := w.Write(raw); err != nil {
		t.Fatalf("write object: %v", err)
	}
	_ = w.Close()
	if _, err := repo.Storer.SetEncodedObject(obj); err != nil {
		t.Fatalf("store object: %v", err)
	}
}

func setReferenceRef(t *testing.T, repo *gogit.Repository, name gogitplumbing.ReferenceName, sha string) {
	t.Helper()
	if err := repo.Storer.SetReference(gogitplumbing.NewHashReference(name, gogitplumbing.NewHash(sha))); err != nil {
		t.Fatalf("set %s: %v", name, err)
	}
}

func requireFolderEntry(t *testing.T, f oldRepositoryFile) RepositoryCatalogEntry {
	t.Helper()
	entry, err := f.catalog.Lookup(context.Background(), f.repo.ID)
	if err != nil {
		t.Fatalf("catalog entry of %s: %v", f.repo.ID, err)
	}
	if entry.FolderName == "" || entry.FileName != "" {
		t.Fatalf("catalog entry = %+v, want one naming a folder and no file", entry)
	}
	return entry
}

func openConvertedFolder(t *testing.T, f oldRepositoryFile, entry RepositoryCatalogEntry) *RepoFile {
	t.Helper()
	rf, err := OpenRepoFile(filepath.Join(f.folder, entry.FolderName, repoDatabaseName), engineeringSpec(t), nil, nil, nil)
	if err != nil {
		t.Fatalf("open converted folder: %v", err)
	}
	t.Cleanup(func() { _ = rf.Close() })
	return rf
}

func serveConvertedFolder(t *testing.T, rf *RepoFile) string {
	t.Helper()
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func bareCloneOf(t *testing.T, url string) string {
	t.Helper()
	parent := t.TempDir()
	transportGit(t, parent, "clone", "--bare", url, "copy")
	return filepath.Join(parent, "copy")
}

func requireSameObjectsAt(t *testing.T, clone, reference, ref string) {
	t.Helper()
	got := transportGit(t, clone, "rev-list", "--objects", ref)
	want := transportGit(t, reference, "rev-list", "--objects", ref)
	if got != want {
		t.Errorf("objects at %s differ\nconverted:\n%s\nold file:\n%s", ref, got, want)
		return
	}
	for _, line := range strings.Split(want, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		kind := transportGit(t, reference, "cat-file", "-t", fields[0])
		if transportGit(t, clone, "cat-file", kind, fields[0]) != transportGit(t, reference, "cat-file", kind, fields[0]) {
			t.Errorf("%s %s at %s differs from the old file", kind, fields[0], ref)
		}
	}
}

func sortedBranchNames(branches map[string]string) []string {
	names := make([]string, 0, len(branches))
	for name := range branches {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
