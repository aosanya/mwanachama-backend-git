//go:build g142red

package mwanachamagit

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func tamperedDeepServer(t *testing.T) (fileGitServer, string, string) {
	t.Helper()
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)
	return s, branchID, s.clone(t, "--branch", "deep")
}

func cloneFails(t *testing.T, s fileGitServer, branch string) bool {
	t.Helper()
	parent := t.TempDir()
	_, err := transportGitMayFail(parent, "clone", "--branch", branch, s.url, "copy")
	if err != nil {
		return true
	}
	_, err = transportGitMayFail(filepath.Join(parent, "copy"), "fsck", "--full", "--strict")
	return err != nil
}

func TestTamperedTrees_AnAlteredTreeEntryIsRefusedOnReadAndOnClone(t *testing.T) {
	s, branchID, clone := tamperedDeepServer(t)
	m := transportManager(t, s.rf)
	folder := transportGit(t, clone, "rev-parse", "HEAD:a/b/c")
	f3 := transportGit(t, clone, "rev-parse", "HEAD:a/b/c/f3.txt")
	f4 := transportGit(t, clone, "rev-parse", "HEAD:a/b/c/d/f4.txt")

	var rows []models.Tree
	if err := m.db.Table(m.tables.Trees).Where("sha = ?", folder).Find(&rows).Error; err != nil || len(rows) == 0 {
		t.Fatalf("tree rows of a/b/c: %v, %d", err, len(rows))
	}
	for _, row := range rows {
		forged := strings.ReplaceAll(row.Entries, f3, f4)
		if forged == row.Entries {
			t.Fatalf("tree a/b/c entries %s do not name %s", row.Entries, f3)
		}
		if err := m.db.Table(m.tables.Trees).Where("id = ?", row.ID).Update("entries", forged).Error; err != nil {
			t.Fatalf("forge entries: %v", err)
		}
	}

	if _, err := s.rf.ReadFile(context.Background(), branchID, "a/b/c/f3.txt"); !errors.Is(err, ErrContentTampered) {
		t.Errorf("ReadFile under a forged tree = %v, want ErrContentTampered", err)
	}
	if !cloneFails(t, s, "deep") {
		t.Errorf("a clone served a forged tree")
	}
}

func TestTamperedTrees_AnAlteredCommitMessageIsRefusedByLog(t *testing.T) {
	s, branchID, _ := tamperedDeepServer(t)
	m := transportManager(t, s.rf)
	branch, err := s.rf.GetBranch(context.Background(), branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if err := m.db.Table(m.tables.Commits).Where("sha = ?", branch.SHA).Update("message", "forged message").Error; err != nil {
		t.Fatalf("forge message: %v", err)
	}

	if _, err := s.rf.Log(context.Background(), branchID, LogFilter{}); !errors.Is(err, ErrContentTampered) {
		t.Errorf("Log over a forged commit = %v, want ErrContentTampered", err)
	}
}

func TestTamperedTrees_AnAlteredCommitAuthorIsRefusedOnClone(t *testing.T) {
	s, branchID, _ := tamperedDeepServer(t)
	m := transportManager(t, s.rf)
	branch, err := s.rf.GetBranch(context.Background(), branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if err := m.db.Table(m.tables.Commits).Where("sha = ?", branch.SHA).Update("author_email", "forger@example.com").Error; err != nil {
		t.Fatalf("forge author: %v", err)
	}

	again := s.clone(t, "--branch", "deep")
	if got := transportGit(t, again, "rev-parse", "HEAD"); got == branch.SHA {
		t.Errorf("a clone served the commit %s whose author was forged", got)
	}
}
