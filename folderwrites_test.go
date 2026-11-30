package mwanachamagit

import (
	"context"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func TestFolderWrites_TreesOfAFileMapAreStoredOncePerFolderInGitOrder(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	files := map[string]plumbing.Hash{"a.txt": blobHashOf("a.txt"), "a/b.txt": blobHashOf("a/b.txt"), twelveDeep: blobHashOf(twelveDeep)}
	_, root, err := m.storeTreesOfFiles(ctx, files)
	if err != nil {
		t.Fatalf("storeTreesOfFiles: %v", err)
	}
	if got := filePaths(t, m, root); len(got) != 3 {
		t.Errorf("files = %v", got)
	}
	entries, _ := m.loadTree(ctx, root)
	if len(entries) != 3 || entries[0].Name != "a.txt" || entries[1].Name != "a" {
		t.Errorf("root entries not in git order: %+v", entries)
	}
}

func TestFolderWrites_ACommitStoredFromItsObjectKeepsNoRawBytesAndIsServed(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	ctx := context.Background()
	head := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "keep.txt", Content: "keep\n"}})[0]
	branch, err := rf.GetBranch(ctx, main.ID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	repo, err := rf.GetRepository(ctx, branch.RepositoryID)
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	change := pathChange{
		branch: branch, repo: repo, path: "a/b/new.txt", blobHash: blobHashOf("new"),
		parentIDs: []string{head.ID}, parentSHAs: []plumbing.Hash{plumbing.NewHash(head.SHA)},
		authorName: botAuthorName, authorEmail: botAuthorEmail, message: "new\n", commitTime: time.Unix(1700000000, 0).UTC(),
	}
	row, err := m.commitFolderChange(ctx, change)
	if err != nil {
		t.Fatalf("commitFolderChange: %v", err)
	}
	if row.Data != "" || row.TreeID == "" {
		t.Errorf("commit row data %q tree %q, want fields only", row.Data, row.TreeID)
	}
	if _, ok, err := m.storedCommitBytes(ctx, row.SHA); !ok || err != nil {
		t.Errorf("the commit is not served from its fields: %v", err)
	}
	root, err := m.rootTreeOf(ctx, row.ID)
	if err != nil {
		t.Fatalf("rootTreeOf: %v", err)
	}
	for _, path := range []string{"keep.txt", "a/b/new.txt"} {
		if _, err := m.fileAt(ctx, root, path); err != nil {
			t.Errorf("fileAt %s: %v", path, err)
		}
	}
	change.remove, change.path = true, "missing.txt"
	if _, err := m.commitFolderChange(ctx, change); err != ErrFileNotFound {
		t.Errorf("deleting a missing file = %v, want ErrFileNotFound", err)
	}
}

func TestFolderWrites_AStubRootIsRebuiltFromItsOldLinks(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	ctx := context.Background()
	head := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "x/y.txt", Content: "y\n"}})[0]
	var tree models.Tree
	if err := m.db.Table(m.tables.Trees).Where("id = ?", head.TreeID).First(&tree).Error; err != nil {
		t.Fatalf("root row: %v", err)
	}
	if err := m.db.Table(m.tables.Trees).Where("sha = ?", tree.SHA).Updates(map[string]any{"data": "", "entries": ""}).Error; err != nil {
		t.Fatalf("make stub: %v", err)
	}
	blobs, err := m.blobsForFiles(ctx, []treeFile{{path: "x/y.txt", sha: plumbing.ComputeHash(plumbing.BlobObject, []byte("y\n")).String()}})
	if err != nil || len(blobs) != 1 || blobs[0].ID == "" {
		t.Fatalf("blob row of x/y.txt: %v %+v", err, blobs)
	}
	if err := m.db.Table(m.tables.TreeBlobs).Create(&models.TreeBlob{TreeID: tree.ID, BlobID: blobs[0].ID}).Error; err != nil {
		t.Fatalf("link the stub as G136 left it: %v", err)
	}
	root, err := m.walkableRootOf(ctx, head.ID)
	if err != nil {
		t.Fatalf("walkableRootOf: %v", err)
	}
	if _, err := m.fileAt(ctx, root, "x/y.txt"); err != nil {
		t.Errorf("fileAt after rebuilding the stub: %v", err)
	}
}
