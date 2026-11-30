package mwanachamagit

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
)

const twelveDeep = "d1/d2/d3/d4/d5/d6/d7/d8/d9/d10/d11/f12.txt"

func blobHashOf(text string) plumbing.Hash {
	return plumbing.ComputeHash(plumbing.BlobObject, []byte(text))
}

func walkedTree(t *testing.T, m *gitManager, paths ...string) string {
	t.Helper()
	root := ""
	for _, p := range paths {
		h := blobHashOf(p)
		_, sha, err := m.replaceAt(context.Background(), root, p, &h)
		if err != nil {
			t.Fatalf("replaceAt %s: %v", p, err)
		}
		root = sha
	}
	return root
}

func filePaths(t *testing.T, m *gitManager, root string) []string {
	t.Helper()
	files, err := m.filesUnder(context.Background(), root)
	if err != nil {
		t.Fatalf("filesUnder: %v", err)
	}
	var paths []string
	for _, f := range files {
		if f.sha != blobHashOf(f.path).String() {
			t.Errorf("%s names %s, want the hash of its own path", f.path, f.sha)
		}
		paths = append(paths, f.path)
	}
	sort.Strings(paths)
	return paths
}

func TestTreeWalk_FilesAtDepthOneThreeAndTwelveAreFoundAndListed(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	paths := []string{"top.txt", "a/b/c.txt", twelveDeep, "a/b/other.txt"}
	root := walkedTree(t, m, paths...)

	for _, p := range paths {
		entry, err := m.fileAt(ctx, root, p)
		if err != nil || entry.Hash != blobHashOf(p) || entry.Mode != filemode.Regular {
			t.Errorf("fileAt %s = %+v, %v", p, entry, err)
		}
	}
	sort.Strings(paths)
	if got := filePaths(t, m, root); strings.Join(got, ",") != strings.Join(paths, ",") {
		t.Errorf("filesUnder = %v, want %v", got, paths)
	}
	listed, err := m.treeAt(ctx, root, "a/b")
	if err != nil || len(listed) != 2 {
		t.Errorf("treeAt a/b = %+v, %v", listed, err)
	}
}

func TestTreeWalk_MissingPathsFoldersAndPathsThroughAFileAreNotFiles(t *testing.T) {
	m := treeRowsManager(t)
	root := walkedTree(t, m, "top.txt", "a/b/c.txt")
	for _, p := range []string{"missing.txt", "a", "a/b", "a/missing/c.txt", "top.txt/inside", ""} {
		if _, err := m.fileAt(context.Background(), root, p); !errors.Is(err, ErrFileNotFound) {
			t.Errorf("fileAt %q = %v, want ErrFileNotFound", p, err)
		}
	}
	if _, err := m.treeAt(context.Background(), root, "top.txt"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("treeAt of a file = %v, want ErrFileNotFound", err)
	}
}

func TestTreeWalk_ReplacingAFileRewritesOnlyTheTreesOnItsPath(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	root := walkedTree(t, m, "top.txt", "one/x.txt", "a/b/c/d.txt", "a/h.txt")
	before := countRows(t, m, m.tables.Trees)
	changed := blobHashOf("changed")
	_, newRoot, err := m.replaceAt(ctx, root, "a/b/c/d.txt", &changed)
	if err != nil {
		t.Fatalf("replaceAt: %v", err)
	}
	if added := countRows(t, m, m.tables.Trees) - before; added != 4 {
		t.Errorf("replacing a file three folders deep added %d trees, want 4", added)
	}
	oldOne, _ := m.treeAt(ctx, root, "one")
	newOne, _ := m.treeAt(ctx, newRoot, "one")
	if len(oldOne) != 1 || len(newOne) != 1 || oldOne[0].Hash != newOne[0].Hash {
		t.Errorf("an untouched folder changed")
	}
	if entry, err := m.fileAt(ctx, newRoot, "a/b/c/d.txt"); err != nil || entry.Hash != changed {
		t.Errorf("fileAt after replace = %+v, %v", entry, err)
	}
}

func TestTreeWalk_AnExecutableKeepsItsModeWhenRewritten(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	exec := blobHashOf("run")
	_, root, err := m.storeTreeEntries(ctx, nil)
	if err != nil {
		t.Fatalf("empty tree: %v", err)
	}
	_, root, err = m.replaceAt(ctx, root, "run.sh", &exec)
	if err != nil {
		t.Fatalf("replaceAt: %v", err)
	}
	entries, _ := m.loadTree(ctx, root)
	entries[0].Mode = filemode.Executable
	_, root, _ = m.storeTreeEntries(ctx, entries)
	again := blobHashOf("run again")
	_, root, err = m.replaceAt(ctx, root, "run.sh", &again)
	if err != nil {
		t.Fatalf("replaceAt: %v", err)
	}
	if entry, err := m.fileAt(ctx, root, "run.sh"); err != nil || entry.Mode != filemode.Executable {
		t.Errorf("rewritten executable = %+v, %v", entry, err)
	}
}

func TestTreeWalk_DeletingTheLastFileOfAFolderDropsTheFolderAndAnEmptyRootStays(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	root := walkedTree(t, m, "top.txt", "a/b/c/only.txt")
	_, afterDelete, err := m.replaceAt(ctx, root, "a/b/c/only.txt", nil)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := filePaths(t, m, afterDelete); strings.Join(got, ",") != "top.txt" {
		t.Errorf("files after delete = %v", got)
	}
	if _, err := m.treeAt(ctx, afterDelete, "a"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("the emptied folder a still exists: %v", err)
	}
	_, empty, err := m.replaceAt(ctx, afterDelete, "top.txt", nil)
	if err != nil || empty != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" {
		t.Errorf("deleting the last file = %s, %v, want the empty tree", empty, err)
	}
	if entries, err := m.loadTree(ctx, empty); err != nil || len(entries) != 0 {
		t.Errorf("empty tree = %+v, %v", entries, err)
	}
	for _, p := range []string{"top.txt", "a/b/c/only.txt", "nope/x"} {
		if _, _, err := m.replaceAt(ctx, empty, p, nil); !errors.Is(err, ErrFileNotFound) {
			t.Errorf("deleting missing %s = %v, want ErrFileNotFound", p, err)
		}
	}
}

func TestTreeWalk_AFileInTheWayOrAFolderAtThePathIsRefused(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	root := walkedTree(t, m, "top.txt", "a/b/c.txt")
	h := blobHashOf("x")
	if _, _, err := m.replaceAt(ctx, root, "top.txt/inside.txt", &h); !errors.Is(err, errPathThroughFile) {
		t.Errorf("writing through a file = %v, want errPathThroughFile", err)
	}
	if _, _, err := m.replaceAt(ctx, root, "a/b", &h); !errors.Is(err, errFolderAtPath) {
		t.Errorf("writing over a folder = %v, want errFolderAtPath", err)
	}
	if _, _, err := m.replaceAt(ctx, root, "a/b", nil); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("deleting a folder as a file = %v, want ErrFileNotFound", err)
	}
	for _, err := range []error{errPathThroughFile, errFolderAtPath} {
		for _, word := range []string{"repo.db", "objects", "segment", "convert", "database"} {
			if strings.Contains(err.Error(), word) {
				t.Errorf("%q names %q", err, word)
			}
		}
	}
}
