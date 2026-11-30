package mwanachamagit

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/filemode"
)

type indexedFile struct {
	Path string
	SHA  string
}

type headFileState struct {
	HeadCommitID string
	TreeSHA      string
	RowCount     int
	NoRoom       int
}

func headFileKeyColumn(m *gitManager) (string, error) {
	var columns []string
	if err := m.db.Raw("SELECT name FROM pragma_table_info('head_file')").Scan(&columns).Error; err != nil {
		return "", err
	}
	switch {
	case len(columns) == 0:
		return "", errors.New("there is no head_file table")
	case slices.Contains(columns, "branch_key"):
		return "branch_key", nil
	default:
		return "branch_id", nil
	}
}

func headFileBranchRows(m *gitManager, branchID, condition string, args ...any) ([]indexedFile, error) {
	key, err := headFileKeyColumn(m)
	if err != nil {
		return nil, err
	}
	query := "SELECT h.path AS path, lower(hex(h.blob_sha)) AS sha FROM head_file h WHERE h.branch_id = ?"
	if key == "branch_key" {
		query = "SELECT h.path AS path, lower(hex(h.blob_sha)) AS sha FROM head_file h WHERE h.branch_key = (SELECT b.branch_key FROM head_file_branch b WHERE b.branch_id = ?)"
	}
	var rows []struct {
		Path string
		Sha  string
	}
	if err := m.db.Raw(query+condition+" ORDER BY h.path", append([]any{branchID}, args...)...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	files := []indexedFile{}
	for _, r := range rows {
		files = append(files, indexedFile{Path: r.Path, SHA: r.Sha})
	}
	return files, nil
}

func walkedFiles(t *testing.T, m *gitManager, commitID string) []indexedFile {
	t.Helper()
	ctx := context.Background()
	root, err := m.rootTreeOf(ctx, commitID)
	if err != nil {
		t.Fatalf("rootTreeOf %s: %v", commitID, err)
	}
	files := []indexedFile{}
	var walk func(sha, prefix string)
	walk = func(sha, prefix string) {
		entries, err := m.loadTree(ctx, sha)
		if err != nil {
			t.Fatalf("loadTree %s (%q): %v", sha, prefix, err)
		}
		for _, e := range entries {
			if e.Mode == filemode.Dir {
				walk(e.Hash.String(), prefix+e.Name+"/")
				continue
			}
			if isWalkedFile(e.Mode) {
				files = append(files, indexedFile{Path: prefix + e.Name, SHA: e.Hash.String()})
			}
		}
	}
	walk(root, "")
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

func requireIndexed(t *testing.T, rf *RepoFile, branchID, when string) []indexedFile {
	t.Helper()
	m := transportManager(t, rf)
	branch := mergeReload(t, rf, branchID)
	want := walkedFiles(t, m, branch.HeadCommitID)
	got, err := headFileBranchRows(m, branchID, "")
	if err != nil {
		t.Fatalf("%s: head_file of %s: %v; want the %d files at its head", when, branch.Name, err, len(want))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: head_file of %s = %v, want the files at its head %v", when, branch.Name, got, want)
	}
	root, err := m.rootTreeOf(context.Background(), branch.HeadCommitID)
	if err != nil {
		t.Fatalf("%s: rootTreeOf: %v", when, err)
	}
	var states []headFileState
	if err := m.db.Raw("SELECT head_commit_id, tree_sha, row_count, no_room FROM head_file_branch WHERE branch_id = ?", branchID).Scan(&states).Error; err != nil {
		t.Fatalf("%s: head_file_branch of %s: %v", when, branch.Name, err)
	}
	wantState := []headFileState{{HeadCommitID: branch.HeadCommitID, TreeSHA: root, RowCount: len(want)}}
	if !reflect.DeepEqual(states, wantState) {
		t.Fatalf("%s: head_file_branch of %s = %+v, want %+v", when, branch.Name, states, wantState)
	}
	requireFoldRows(t, m, branchID, got, when)
	return got
}

func requireFoldRows(t *testing.T, m *gitManager, branchID string, files []indexedFile, when string) {
	t.Helper()
	var rows []struct{ Folded, Path string }
	query := "SELECT folded, path FROM head_file_fold WHERE branch_key = (SELECT branch_key FROM head_file_branch WHERE branch_id = ?) ORDER BY path"
	if err := m.db.Raw(query, branchID).Scan(&rows).Error; err != nil {
		t.Fatalf("%s: head_file_fold: %v", when, err)
	}
	got := []string{}
	for _, r := range rows {
		got = append(got, r.Path+" -> "+r.Folded)
	}
	want := []string{}
	for _, f := range files {
		if foldPath(f.Path) != f.Path {
			want = append(want, f.Path+" -> "+foldPath(f.Path))
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: head_file_fold = %v, want a folded copy of every file the folding changes %v", when, got, want)
	}
}

func requireNoHeadFileOrphans(t *testing.T, m *gitManager, when string) {
	t.Helper()
	key, err := headFileKeyColumn(m)
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	var orphans int
	query := "SELECT count(*) FROM head_file WHERE " + key + " NOT IN (SELECT " + key + " FROM head_file_branch)"
	if err := m.db.Raw(query).Scan(&orphans).Error; err != nil {
		t.Fatalf("%s: count rows of no branch: %v", when, err)
	}
	if orphans != 0 {
		t.Fatalf("%s: head_file holds %d rows of no branch, want 0", when, orphans)
	}
	var foldOrphans int
	query = "SELECT count(*) FROM head_file_fold WHERE branch_key NOT IN (SELECT branch_key FROM head_file_branch)"
	if err := m.db.Raw(query).Scan(&foldOrphans).Error; err != nil || foldOrphans != 0 {
		t.Fatalf("%s: head_file_fold holds %d rows of no branch (%v), want 0", when, foldOrphans, err)
	}
}

func requireDropped(t *testing.T, rf *RepoFile, branchID, when string) {
	t.Helper()
	m := transportManager(t, rf)
	rows, err := headFileBranchRows(m, branchID, "")
	if err != nil {
		t.Fatalf("%s: head_file of the dropped branch: %v", when, err)
	}
	if len(rows) != 0 {
		t.Fatalf("%s: head_file of the dropped branch = %v, want no rows", when, rows)
	}
	var states int
	if err := m.db.Raw("SELECT count(*) FROM head_file_branch WHERE branch_id = ?", branchID).Scan(&states).Error; err != nil {
		t.Fatalf("%s: head_file_branch of the dropped branch: %v", when, err)
	}
	if states != 0 {
		t.Fatalf("%s: head_file_branch still holds %d rows for the dropped branch, want 0", when, states)
	}
	requireNoHeadFileOrphans(t, m, when)
}
