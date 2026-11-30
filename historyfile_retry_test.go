package mwanachamagit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const historyBigMessageBytes = 150_000

func historyBigMessage() string { return historyMessageOf(historyBigMessageBytes) }

func historyMessageOf(bytes int) string { return "big " + strings.Repeat("m", bytes) }

func transportCommitLongMessage(t *testing.T, dir, path, content, message string) string {
	t.Helper()
	messageFile := filepath.Join(t.TempDir(), "message.txt")
	for name, text := range map[string]string{filepath.Join(dir, path): content, messageFile: message} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatalf("write %s: %v", filepath.Base(name), err)
		}
	}
	transportGit(t, dir, "add", path)
	transportGit(t, dir, "commit", "-F", messageFile)
	return transportGit(t, dir, "rev-parse", "HEAD")
}

func (f *historyFixture) leaveNoFreeRoom(t *testing.T) {
	t.Helper()
	f.fillTo(t, historyFillUnderBytes)
	f.capPagesAt(t, 0)
}

func (f *historyFixture) commitRowsWithMessage(t *testing.T, message string) int {
	t.Helper()
	var n int
	q := fmt.Sprintf("SELECT count(*) FROM main.%s WHERE instr(message, ?) = 1", f.tables.Commits)
	if err := f.rf.sql.QueryRow(q, strings.TrimSpace(message)+"%").Scan(&n); err != nil {
		t.Fatalf("count commits: %v", err)
	}
	return n
}

func TestHistoryRetry_AWriteRefusedAsFullUnderTheMoveMarkIsTriedAgainAfterTheMove(t *testing.T) {
	f := newHistoryFixture(t)
	f.leaveNoFreeRoom(t)
	if files := f.historyFiles(t); len(files) != 0 {
		t.Fatalf("history files before the write: %v", files)
	}
	message := historyBigMessage()

	written, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n", Message: message})

	if err != nil {
		t.Fatalf("a write refused as full under the move mark answered %v, want it taken on the second try", err)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file, so the first try was not refused")
	}
	branch, err := f.rf.GetBranch(context.Background(), f.trigger.ID)
	if err != nil || branch.HeadCommitID != written.ID {
		t.Errorf("head = %q, %v; want %q", branch.HeadCommitID, err, written.ID)
	}
	if n := f.commitRowsWithMessage(t, message); n > 1 {
		t.Errorf("%d commit rows for one write", n)
	}
}

func TestHistoryRetry_APushRefusedAsFullUnderTheMoveMarkIsTriedAgainAfterTheMove(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	parent := t.TempDir()
	transportGit(t, parent, "clone", f.serve(t), "copy")
	work := filepath.Join(parent, "copy")
	transportGit(t, work, "checkout", "-b", "pushed")
	tip := transportCommitLongMessage(t, work, "e.txt", "epsilon\n", historyBigMessage())
	f.leaveNoFreeRoom(t)

	out, err := transportGitMayFail(work, "push", "origin", "pushed")

	if err != nil {
		t.Fatalf("push refused as full under the move mark: %v\n%s", err, out)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file, so the first try was not refused")
	}
	branch, err := f.rf.GetBranchByName(context.Background(), f.repoID, "pushed")
	if err != nil || branch.SHA != tip {
		t.Errorf("pushed branch = %q, %v; want %s", branch.SHA, err, tip)
	}
}
