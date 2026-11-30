package mwanachamagit

import (
	"context"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func dropRegeneratableRawBytes(t *testing.T, m *gitManager) {
	t.Helper()
	ctx := context.Background()
	var treeRows []models.Tree
	if err := m.db.Table(m.tables.Trees).Where("data <> ''").Find(&treeRows).Error; err != nil {
		t.Fatalf("tree rows: %v", err)
	}
	for _, row := range treeRows {
		entries, err := checkedTreeEntries(row)
		if err != nil || !treeRegenerates(row.SHA, entries) {
			continue
		}
		spelled, _ := treeEntriesJSON(entries)
		if err := m.db.Table(m.tables.Trees).Where("id = ?", row.ID).Updates(map[string]any{"data": "", "entries": spelled}).Error; err != nil {
			t.Fatalf("drop tree data: %v", err)
		}
	}
	var commitRows []models.Commit
	if err := m.db.Table(m.tables.Commits).Where("data <> ''").Find(&commitRows).Error; err != nil {
		t.Fatalf("commit rows: %v", err)
	}
	links, err := m.commitLinksOf(ctx, commitRows)
	if err != nil {
		t.Fatalf("commitLinksOf: %v", err)
	}
	for _, row := range commitRows {
		if !commitRegenerates(row, links[row.ID].treeSHA, links[row.ID].parentSHAs) {
			continue
		}
		if err := m.db.Table(m.tables.Commits).Where("id = ?", row.ID).Update("data", "").Error; err != nil {
			t.Fatalf("drop commit data: %v", err)
		}
	}
}

func TestCloneRegenerated_TreesAndCommitsWithoutRawBytesCloneByteIdentical(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	shas := craftCommitChain(t, work, "crafted")
	transportGit(t, work, "push", "origin", "crafted")
	toolWriteOnto(t, s, mustBranchID(t, s, "crafted"))
	m := transportManager(t, s.rf)

	dropRegeneratableRawBytes(t, m)
	var bareTrees, bareCommits int64
	m.db.Table(m.tables.Trees).Where("data = '' AND entries <> ''").Count(&bareTrees)
	m.db.Table(m.tables.Commits).Where("data = '' AND tree_id <> ''").Count(&bareCommits)
	if bareTrees == 0 || bareCommits == 0 {
		t.Fatalf("%d trees and %d commits keep no raw bytes, want some of each", bareTrees, bareCommits)
	}
	again := s.clone(t, "--branch", "crafted")
	transportGit(t, again, "fsck", "--full", "--strict")
	for i, sha := range shas {
		if got, want := catCommit(t, again, sha), catCommit(t, work, sha); got != want {
			t.Errorf("%s commit %s differs when served from its fields", craftedCommits[i].label, sha)
		}
	}
	if got := readCloned(t, again, deepToolFilePath); got != "tool\n" {
		t.Errorf("clone %s = %q", deepToolFilePath, got)
	}
}

func TestCloneRegenerated_ACommitWithNoTreeIsNotServedAndTheCloneStopsAtItsParent(t *testing.T) {
	s := newFileGitServer(t)
	m := transportManager(t, s.rf)
	dropRegeneratableRawBytes(t, m)
	head := models.Commit{}
	if err := m.db.Table(m.tables.Commits).Where("sha = ?", mustTip(t, s)).First(&head).Error; err != nil {
		t.Fatalf("head row: %v", err)
	}
	if err := m.db.Table(m.tables.Commits).Where("id = ?", head.ID).Update("tree_id", "").Error; err != nil {
		t.Fatalf("unlink tree: %v", err)
	}
	if _, ok, err := m.storedCommitBytes(context.Background(), head.SHA); ok || err != nil {
		t.Errorf("a commit with no tree was served: %v", err)
	}
	again := s.clone(t)
	if got := transportGit(t, again, "rev-parse", "HEAD"); got == head.SHA {
		t.Errorf("a clone was given the head commit %s although it has no tree", got)
	}
}

func mustTip(t *testing.T, s fileGitServer) string {
	t.Helper()
	branch, err := s.rf.GetBranch(context.Background(), s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	return branch.SHA
}
