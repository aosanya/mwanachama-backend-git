//go:build g142red

package mwanachamagit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func treeRowsOf(t *testing.T, m *gitManager) []models.Tree {
	t.Helper()
	var rows []models.Tree
	if err := m.db.Table(m.tables.Trees).Find(&rows).Error; err != nil {
		t.Fatalf("read tree rows: %v", err)
	}
	return rows
}

func commitRowsOf(t *testing.T, m *gitManager) []models.Commit {
	t.Helper()
	var rows []models.Commit
	if err := m.db.Table(m.tables.Commits).Find(&rows).Error; err != nil {
		t.Fatalf("read commit rows: %v", err)
	}
	return rows
}

func entryLines(t *testing.T, raw string) []string {
	t.Helper()
	var entries []struct {
		Name string `json:"name"`
		Mode string `json:"mode"`
		SHA  string `json:"sha"`
	}
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		t.Fatalf("tree entries %q: %v", raw, err)
	}
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		mode, err := strconv.ParseUint(e.Mode, 8, 32)
		if err != nil {
			t.Fatalf("entry mode %q: %v", e.Mode, err)
		}
		lines = append(lines, fmt.Sprintf("%06o %s %s", mode, e.SHA, e.Name))
	}
	sort.Strings(lines)
	return lines
}

func listedLines(t *testing.T, clone, sha string) []string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(transportGit(t, clone, "ls-tree", sha), "\n") {
		if line == "" {
			continue
		}
		meta, name, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		mode, err := strconv.ParseUint(fields[0], 8, 32)
		if err != nil {
			t.Fatalf("ls-tree mode %q: %v", fields[0], err)
		}
		lines = append(lines, fmt.Sprintf("%06o %s %s", mode, fields[2], name))
	}
	sort.Strings(lines)
	return lines
}

func requireTreeRowsAreEntries(t *testing.T, m *gitManager, clone string, keepsRaw map[string]bool) {
	t.Helper()
	seen := map[string]bool{}
	for _, row := range treeRowsOf(t, m) {
		if seen[row.SHA] {
			t.Errorf("tree %s has more than one row", row.SHA)
		}
		seen[row.SHA] = true
		if row.Entries == "" {
			t.Errorf("tree %s has no entries", row.SHA)
			continue
		}
		got, want := entryLines(t, row.Entries), listedLines(t, clone, row.SHA)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("tree %s entries = %v, want %v", row.SHA, got, want)
		}
		if keepsRaw[row.SHA] && row.Data == "" {
			t.Errorf("tree %s is irregular and lost its raw bytes", row.SHA)
		}
		if !keepsRaw[row.SHA] && row.Data != "" {
			t.Errorf("tree %s still stores %d bytes of raw data though its entries regenerate it", row.SHA, len(row.Data))
		}
	}
}

func requireCommitRows(t *testing.T, m *gitManager, keepsRaw map[string]bool) {
	t.Helper()
	for _, row := range commitRowsOf(t, m) {
		if row.TreeID == "" {
			continue
		}
		if keepsRaw[row.SHA] && row.Data == "" {
			t.Errorf("commit %s has extra headers and lost its raw bytes", row.SHA)
		}
		if !keepsRaw[row.SHA] && row.Data != "" {
			t.Errorf("commit %s still stores %d bytes of raw data though its fields regenerate it", row.SHA, len(row.Data))
		}
	}
}

func requireCloneMatchesLog(t *testing.T, s fileGitServer, branchName, branchID string) string {
	t.Helper()
	clone := s.clone(t, "--branch", branchName)
	transportGit(t, clone, "fsck", "--full")
	entries, err := s.rf.Log(context.Background(), branchID, LogFilter{})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	var logged []string
	for _, e := range entries {
		logged = append(logged, e.SHA)
	}
	got := strings.Fields(transportGit(t, clone, "rev-list", "HEAD"))
	sort.Strings(got)
	sort.Strings(logged)
	if strings.Join(got, "|") != strings.Join(logged, "|") {
		t.Errorf("clone history = %v, Log = %v", got, logged)
	}
	return clone
}

func TestTreeCommitRows_AToolWriteStoresEntriesAndFieldsAndNoRawBytes(t *testing.T) {
	s := newDeepFileServer(t)
	for _, f := range changedOnlyFiles {
		if _, err := s.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: s.main, Path: f.Path, Content: f.Content, AuthorName: "Cy", AuthorEmail: "cy@example.com"}); err != nil {
			t.Fatalf("WriteFile %s: %v", f.Path, err)
		}
	}
	toolWriteOnto(t, s, s.main)
	m := transportManager(t, s.rf)

	clone := requireCloneMatchesLog(t, s, "main", s.main)
	requireTreeRowsAreEntries(t, m, clone, nil)
	requireCommitRows(t, m, nil)
}

func TestTreeCommitRows_AMergeStoresEntriesAndFieldsAndNoRawBytes(t *testing.T) {
	s := newFileGitServer(t)
	ctx := context.Background()
	first, err := s.rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: s.repo, Name: "first"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	second, err := s.rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: s.repo, Name: "second"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	writeFeatureFiles(t, s.rf, first.ID, []featureFile{{Path: "x/y/z/one.txt", Content: "one\n"}})
	writeFeatureFiles(t, s.rf, second.ID, []featureFile{{Path: "x/w/two.txt", Content: "two\n"}})
	for _, id := range []string{first.ID, second.ID} {
		if _, err := s.rf.MergeBranch(ctx, id); err != nil {
			t.Fatalf("MergeBranch: %v", err)
		}
	}
	m := transportManager(t, s.rf)

	clone := requireCloneMatchesLog(t, s, "main", s.main)
	requireTreeRowsAreEntries(t, m, clone, nil)
	requireCommitRows(t, m, nil)
	if got := readCloned(t, clone, "x/y/z/one.txt") + readCloned(t, clone, "x/w/two.txt"); got != "one\ntwo\n" {
		t.Errorf("merged clone files = %q", got)
	}
}

func TestTreeCommitRows_APushedCommitKeepsRawBytesOnlyWhenItHasExtraHeadersOrAZoneOtherThanUTC(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	shas := craftCommitChain(t, work, "crafted")
	transportGit(t, work, "push", "origin", "crafted")
	m := transportManager(t, s.rf)

	branchID := mustBranchID(t, s, "crafted")
	clone := requireCloneMatchesLog(t, s, "crafted", branchID)
	requireTreeRowsAreEntries(t, m, clone, nil)
	requireCommitRows(t, m, map[string]bool{shas[1]: true, shas[2]: true, shas[3]: true})
}

func TestTreeCommitRows_ATreeWithAZeroPaddedModeKeepsItsRawBytesAndClonesIdentical(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	blob := transportGit(t, work, "rev-parse", "HEAD:README.md")
	inner := gitWithInput(t, work, "100644 inner.txt\x00"+rawSHA(t, blob), "hash-object", "-t", "tree", "-w", "--literally", "--stdin")
	root := gitWithInput(t, work, "040000 padded\x00"+rawSHA(t, inner)+"100644 top.txt\x00"+rawSHA(t, blob), "hash-object", "-t", "tree", "-w", "--literally", "--stdin")
	parent := transportGit(t, work, "rev-parse", "HEAD")
	commit := gitWithInput(t, work, fmt.Sprintf("tree %s\nparent %s\nauthor %s 1700000000 +0000\ncommitter %s 1700000000 +0000\n\nzero padded mode\n", root, parent, craftedPerson, craftedPerson), "hash-object", "-t", "commit", "-w", "--stdin")
	transportGit(t, work, "update-ref", "refs/heads/padded", commit)
	transportGit(t, work, "push", "origin", "padded")
	m := transportManager(t, s.rf)

	clone := s.clone(t, "--branch", "padded")
	if got := transportGit(t, clone, "rev-parse", "HEAD^{tree}"); got != root {
		t.Fatalf("clone tree = %s, want %s", got, root)
	}
	if got := readCloned(t, clone, "padded/inner.txt"); got != "# widgets\n" {
		t.Errorf("clone padded/inner.txt = %q", got)
	}
	var kept []string
	for _, row := range treeRowsOf(t, m) {
		if row.Data != "" {
			kept = append(kept, row.SHA)
		}
	}
	if len(kept) != 1 || kept[0] != root {
		t.Errorf("trees keeping raw bytes = %v, want only %s", kept, root)
	}
	blobRow, err := s.rf.ReadFile(context.Background(), mustBranchID(t, s, "padded"), "padded/inner.txt")
	if err != nil || blobRow.Content != "# widgets\n" {
		t.Errorf("ReadFile padded/inner.txt = %q, %v", blobRow.Content, err)
	}
}

func rawSHA(t *testing.T, hexSHA string) string {
	t.Helper()
	raw, err := hex.DecodeString(hexSHA)
	if err != nil {
		t.Fatalf("decode %s: %v", hexSHA, err)
	}
	return string(raw)
}
