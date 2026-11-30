package mwanachamagit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type rewrittenEntry struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
}

func rawGitObject(t *testing.T, dir, kind, sha string) []byte {
	t.Helper()
	cmd := exec.Command("git", "cat-file", kind, sha)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git cat-file %s %s: %v", kind, sha, err)
	}
	return out
}

func objectsOfKind(t *testing.T, dir, kind string) []string {
	t.Helper()
	listing := transportGit(t, dir, "rev-list", "--objects", "--all")
	var shas []string
	for _, line := range strings.Split(listing, "\n") {
		sha := strings.Fields(line)
		if len(sha) == 0 {
			continue
		}
		if transportGit(t, dir, "cat-file", "-t", sha[0]) == kind {
			shas = append(shas, sha[0])
		}
	}
	return shas
}

func respelledEntries(t *testing.T, raw string, long bool) string {
	t.Helper()
	var entries []rewrittenEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		t.Fatalf("tree entries %q: %v", raw, err)
	}
	for i := range entries {
		dir := entries[i].Mode == "040000" || entries[i].Mode == "0040000" || entries[i].Mode == "40000"
		switch {
		case dir && long:
			entries[i].Mode = "0040000"
		case dir:
			entries[i].Mode = "040000"
		case long:
			entries[i].Mode = "0100644"
		default:
			entries[i].Mode = "100644"
		}
	}
	out, err := json.Marshal(entries)
	if err != nil {
		t.Fatalf("encode entries: %v", err)
	}
	return string(out)
}

func rewriteAsG136Rows(t *testing.T, m *gitManager, clone string) {
	t.Helper()
	db := m.db.WithContext(context.Background())
	for _, sha := range objectsOfKind(t, clone, "commit") {
		raw := rawGitObject(t, clone, "commit", sha)
		err := db.Table(m.tables.Commits).Where("sha = ?", sha).Updates(map[string]any{
			"data": base64.StdEncoding.EncodeToString(raw), "size": int64(len(raw)),
		}).Error
		if err != nil {
			t.Fatalf("rewrite commit %s: %v", sha, err)
		}
	}
	for i, sha := range objectsOfKind(t, clone, "tree") {
		raw := rawGitObject(t, clone, "tree", sha)
		var rows []models.Tree
		if err := db.Table(m.tables.Trees).Where("sha = ?", sha).Find(&rows).Error; err != nil || len(rows) == 0 {
			t.Fatalf("tree rows of %s: %v %d", sha, err, len(rows))
		}
		for _, row := range rows {
			err := db.Table(m.tables.Trees).Where("id = ?", row.ID).Updates(map[string]any{
				"data":    base64.StdEncoding.EncodeToString(raw),
				"size":    int64(len(raw)),
				"entries": respelledEntries(t, row.Entries, i%2 == 1),
			}).Error
			if err != nil {
				t.Fatalf("rewrite tree %s: %v", sha, err)
			}
		}
	}
}

func requireOldRowsRead(t *testing.T, s fileGitServer, branchID string) {
	t.Helper()
	ctx := context.Background()
	requireEveryDeepFileRead(t, s, branchID)
	for dir, want := range map[string]int{"": 5, "a/b/c": 2, "a/b/c/d/e/f/g/h/i": 1} {
		entries, err := s.rf.ListDirectory(ctx, branchID, dir)
		if err != nil || len(entries) != want {
			t.Errorf("ListDirectory %q = %d entries, %v, want %d", dir, len(entries), err, want)
		}
	}
	log, err := s.rf.Log(ctx, branchID, LogFilter{Path: "a/b/c/f3.txt"})
	if err != nil || len(log) != 1 {
		t.Errorf("Log of a/b/c/f3.txt = %d entries, %v", len(log), err)
	}
	again := s.clone(t, "--branch", "deep")
	transportGit(t, again, "fsck", "--full", "--strict")
	for _, path := range deepFilePaths {
		if got, want := readCloned(t, again, path), "content of "+path+"\n"; got != want {
			t.Errorf("clone %s = %q, want %q", path, got, want)
		}
	}
}

func TestG136Rows_ATreeStoredWithItsRawBytesAndOldModeSpellingsStillReadsAndClones(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)

	clone := s.clone(t, "--branch", "deep")
	rewriteAsG136Rows(t, transportManager(t, s.rf), clone)

	requireOldRowsRead(t, s, branchID)
}

func TestG136Rows_AToolWriteOnTopOfOldRowsKeepsEveryFileAndCloneIdentical(t *testing.T) {
	s := newDeepFileServer(t)
	branchID := pushDeepBranch(t, s)
	toolWriteOnto(t, s, branchID)
	clone := s.clone(t, "--branch", "deep")
	rewriteAsG136Rows(t, transportManager(t, s.rf), clone)

	if _, err := s.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: "a/b/c/d/after.txt", Content: "after\n"}); err != nil {
		t.Fatalf("WriteFile onto old rows: %v", err)
	}
	if _, err := s.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: "a/b/c/f3.txt", Content: "content of a/b/c/f3.txt\n", Message: "same content again"}); err != nil {
		t.Fatalf("WriteFile same content: %v", err)
	}

	requireEveryDeepFileRead(t, s, branchID)
	again := s.clone(t, "--branch", "deep")
	transportGit(t, again, "fsck", "--full", "--strict")
	if got := readCloned(t, again, "a/b/c/d/after.txt"); got != "after\n" {
		t.Errorf("clone after.txt = %q", got)
	}
	tip := transportGit(t, again, "rev-parse", "HEAD")
	branch, err := s.rf.GetBranch(context.Background(), branchID)
	if err != nil || branch.SHA != tip {
		t.Errorf("branch tip %q, clone tip %q, %v", branch.SHA, tip, err)
	}
}
