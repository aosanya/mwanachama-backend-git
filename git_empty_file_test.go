package mwanachamagit

import (
	"context"
	"testing"
)

const emptyFilePath = "keep/.gitkeep"

func requireEmptyFile(t *testing.T, name string, manager GitManager, branchID string) {
	t.Helper()
	blob, err := manager.ReadFile(context.Background(), branchID, emptyFilePath)
	if err != nil {
		t.Errorf("%s: ReadFile %s: %v, want an empty file", name, emptyFilePath, err)
		return
	}
	if blob.Content != "" || blob.Size != 0 || blob.Path != emptyFilePath {
		t.Errorf("%s: ReadFile = content %q size %d path %q, want an empty file at %s", name, blob.Content, blob.Size, blob.Path, emptyFilePath)
	}
}

func TestEmptyFile_AFileSavedEmptyReadsAsEmptyOnItsBranchAndANewOne(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.write(t, s.branchID, emptyFilePath, "", "add an empty file")
		requireEmptyFile(t, s.name, s.manager, s.branchID)
		requireEmptyFile(t, s.name+", new branch", s.manager, s.branch(t, "topic"))
	}
}

func TestEmptyFile_AFileSavedOverWithNothingReadsAsEmpty(t *testing.T) {
	for _, s := range nestedStorages(t) {
		s.write(t, s.branchID, emptyFilePath, "something\n", "add a file")
		s.write(t, s.branchID, emptyFilePath, "", "empty the file")
		requireEmptyFile(t, s.name, s.manager, s.branchID)
	}
}

func TestEmptyFile_APushedEmptyFileReadsAsEmpty(t *testing.T) {
	transportRequireGit(t)
	s := newFileGitServer(t)
	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "topic")
	transportCommit(t, work, emptyFilePath, "", "add an empty file")
	transportGit(t, work, "push", "origin", "topic")
	topic, err := s.rf.GetBranchByName(context.Background(), s.repo, "topic")
	if err != nil {
		t.Fatalf("GetBranchByName: %v", err)
	}
	requireEmptyFile(t, "repository folder", s.rf, topic.ID)
}

func TestEmptyFile_AConvertedEmptyFileReadsAsEmptyBeforeAndAfterConversion(t *testing.T) {
	ctx := context.Background()
	f := buildOldRepositoryFile(t)
	m, db := openOldFileManager(t, f.path)
	main, err := m.defaultBranch(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("default branch: %v", err)
	}
	oldFileWriter{t: t, m: m, db: db, repo: f.repo}.write(main.ID, emptyFilePath, "")
	requireEmptyFile(t, "old repository file", m, main.ID)
	closeOldFileManager(t, db)

	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	requireEmptyFile(t, "converted folder", openConvertedFolder(t, f, requireFolderEntry(t, f)), main.ID)
}
