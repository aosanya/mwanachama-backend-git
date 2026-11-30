//go:build g142red

package mwanachamagit

import (
	"context"
	"testing"
)

func linkRows(t *testing.T, m *gitManager) (int64, int64) {
	t.Helper()
	return countRows(t, m, m.tables.TreeBlobs), countRows(t, m, m.tables.TreeSubtrees)
}

func folderWithPushWriteAndTwoMerges(t *testing.T) (fileGitServer, string) {
	t.Helper()
	s := newDeepFileServer(t)
	ctx := context.Background()
	deep := pushDeepBranch(t, s)
	toolWriteOnto(t, s, deep)
	side, err := s.rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: s.repo, Name: "side"})
	if err != nil {
		t.Fatalf("CreateBranch side: %v", err)
	}
	if _, err := s.rf.WriteFile(ctx, WriteFileRequest{BranchID: side.ID, Path: "side/x/y/z.txt", Content: "side\n"}); err != nil {
		t.Fatalf("WriteFile side: %v", err)
	}
	for _, id := range []string{side.ID, deep} {
		if _, err := s.rf.MergeBranch(ctx, id); err != nil {
			t.Fatalf("MergeBranch %s: %v", id, err)
		}
	}
	return s, deep
}

func TestNoTreeLinks_ARepositoryFolderWritesNoTreeBlobAndNoTreeSubtreeRows(t *testing.T) {
	s, _ := folderWithPushWriteAndTwoMerges(t)
	m := transportManager(t, s.rf)

	blobs, subtrees := linkRows(t, m)
	if blobs != 0 || subtrees != 0 {
		t.Errorf("tree_blob rows = %d, tree_subtree rows = %d, want 0 and 0", blobs, subtrees)
	}
}

func TestNoTreeLinks_ReadsListsDiffsAndClonesAnswerWithTheLinkTablesDropped(t *testing.T) {
	s, _ := folderWithPushWriteAndTwoMerges(t)
	m := transportManager(t, s.rf)
	ctx := context.Background()
	for _, table := range []string{m.tables.TreeBlobs, m.tables.TreeSubtrees} {
		if err := m.db.Migrator().DropTable(table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}

	for _, path := range append([]string{"README.md", "side/x/y/z.txt", deepToolFilePath}, deepFilePaths...) {
		if _, err := s.rf.ReadFile(ctx, s.main, path); err != nil {
			t.Errorf("ReadFile %s with the link tables dropped: %v", path, err)
		}
	}
	for _, dir := range []string{"", "a/b/c", "a/b/c/d/e/f/g/h/i", "side/x"} {
		if _, err := s.rf.ListDirectory(ctx, s.main, dir); err != nil {
			t.Errorf("ListDirectory %q with the link tables dropped: %v", dir, err)
		}
	}
	if _, err := s.rf.WriteFile(ctx, WriteFileRequest{BranchID: s.main, Path: "a/b/c/d/after.txt", Content: "after\n"}); err != nil {
		t.Errorf("WriteFile with the link tables dropped: %v", err)
	}
	if _, err := s.rf.Diff(ctx, s.main, s.main); err != nil {
		t.Errorf("Diff with the link tables dropped: %v", err)
	}
	fresh := s.clone(t)
	transportGit(t, fresh, "fsck", "--full", "--strict")
	for _, path := range deepFilePaths {
		if got, want := readCloned(t, fresh, path), "content of "+path+"\n"; got != want {
			t.Errorf("clone %s = %q, want %q", path, got, want)
		}
	}
}

func TestNoTreeLinks_TheSharedDatabaseManagerStillFillsBothTables(t *testing.T) {
	m := newTestManager(t)
	ctx := context.Background()
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: "widgets"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := m.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v", err)
	}
	for _, f := range nestedFiles {
		if _, err := m.WriteFile(ctx, WriteFileRequest{BranchID: branches[0].ID, Path: f.Path, Content: f.Content}); err != nil {
			t.Fatalf("WriteFile %s: %v", f.Path, err)
		}
	}
	if blobs, _ := linkRows(t, m); blobs == 0 {
		t.Errorf("the shared manager wrote no tree_blob rows")
	}
}
