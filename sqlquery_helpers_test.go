package mwanachamagit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const sqlQueryDirMode = "040000"

const sqlQueryDeepest = "d1/d2/d3/d4/d5/d6/d7/d8/d9"

type sqlQueryRow struct {
	Path string
	Mode string
	SHA  string
}

type sqlQuerySource struct {
	rf       *RepoFile
	branchID string
	checkout string
}

func sqlQueryFiles() []featureFile {
	paths := []string{
		"top.txt",
		"d1.txt",
		"d1/side.txt",
		"d1/f1.txt",
		"d1/d2/other/o.txt",
		"d1/d2/d3/side.txt",
		"d1/d2/d3/d4/f4.txt",
		sqlQueryDeepest + "/f9.txt",
		sqlQueryDeepest + "/g9.txt",
	}
	files := make([]featureFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, featureFile{Path: p, Content: "content of " + p + "\n"})
	}
	return files
}

func sqlQueryPushedFiles() []featureFile {
	paths := []string{
		"p1/x1.txt",
		"p1/p2/p3/p4/x4.txt",
		"q1/q2/q3/q4/q5/q6/q7/q8/q9/x9.txt",
		"d1/d2/d3/d4/f4.txt",
	}
	files := make([]featureFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, featureFile{Path: p, Content: "pushed " + p + "\n"})
	}
	return files
}

func sqlQueryFolders() []string {
	return []string{
		"",
		"d1",
		"d1/d2",
		"d1/d2/d3",
		"d1/d2/d3/d4",
		"d1/d2/d3/d4/d5/d6/d7/d8",
		sqlQueryDeepest,
	}
}

func sqlQueryPushedFolders() []string {
	return []string{
		"p1",
		"p1/p2/p3/p4",
		"q1/q2/q3/q4/q5/q6/q7/q8/q9",
	}
}

func sqlQueryRun(t *testing.T, s sqlQuerySource, query, dir string) []sqlQueryRow {
	t.Helper()
	segments := []string{}
	if trimmed := strings.Trim(dir, "/"); trimmed != "" {
		segments = strings.Split(trimmed, "/")
	}
	encoded, err := json.Marshal(segments)
	if err != nil {
		t.Fatalf("encode folder %q: %v", dir, err)
	}
	tables := transportManager(t, s.rf).tables
	rows, err := s.rf.sql.Query(sqlQueryFor(query, tables), s.branchID, string(encoded))
	if err != nil {
		t.Fatalf("query folder %q: %v", dir, err)
	}
	defer rows.Close()
	var out []sqlQueryRow
	for rows.Next() {
		var r sqlQueryRow
		if err := rows.Scan(&r.Path, &r.Mode, &r.SHA); err != nil {
			t.Fatalf("scan folder %q: %v", dir, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows of folder %q: %v", dir, err)
	}
	return out
}

func sqlQueryGitTree(t *testing.T, s sqlQuerySource, dir string, recursive bool) []sqlQueryRow {
	t.Helper()
	args := []string{"ls-tree"}
	if recursive {
		args = append(args, "-r")
	}
	rev := "HEAD"
	if trimmed := strings.Trim(dir, "/"); trimmed != "" {
		rev = "HEAD:" + trimmed
	}
	out := transportGit(t, s.checkout, append(args, rev)...)
	var rows []sqlQueryRow
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		meta, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			t.Fatalf("git ls-tree line %q", line)
		}
		rows = append(rows, sqlQueryRow{Path: name, Mode: fields[0], SHA: fields[2]})
	}
	return sortedSQLQueryRows(rows)
}

func sortedSQLQueryRows(rows []sqlQueryRow) []sqlQueryRow {
	out := append([]sqlQueryRow{}, rows...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func sqlQueryWalkedPaths(t *testing.T, s sqlQuerySource, dir string, wantDirs bool) []string {
	t.Helper()
	entries, err := s.rf.ListDirectory(context.Background(), s.branchID, dir)
	if err != nil {
		t.Fatalf("ListDirectory %q: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		rel := e.Name
		if e.IsDir {
			deeper := sqlQueryWalkedPaths(t, s, strings.Trim(dir+"/"+e.Name, "/"), wantDirs)
			for _, p := range deeper {
				out = append(out, e.Name+"/"+p)
			}
			if wantDirs {
				out = append(out, rel)
			}
			continue
		}
		if !wantDirs {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

func sqlQueryPaths(rows []sqlQueryRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Path)
	}
	sort.Strings(out)
	return out
}

func requireSQLQueryRows(t *testing.T, what string, got, want []sqlQueryRow) {
	t.Helper()
	got, want = sortedSQLQueryRows(got), sortedSQLQueryRows(want)
	if len(got) != len(want) {
		t.Errorf("%s: %d rows %v, want %d rows %v", what, len(got), got, len(want), want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: row %d = %v, want %v", what, i, got[i], want[i])
		}
	}
}

func requireSQLQueryPaths(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func requireFolderListingAgrees(t *testing.T, s sqlQuerySource, dir string) {
	t.Helper()
	got := sqlQueryRun(t, s, sqlFolderListing, dir)
	if len(got) == 0 {
		t.Errorf("folder %q: the query listed nothing", dir)
	}
	requireSQLQueryRows(t, "folder "+dir+" against git ls-tree", got, sqlQueryGitTree(t, s, dir, false))
	entries, err := s.rf.ListDirectory(context.Background(), s.branchID, dir)
	if err != nil {
		t.Fatalf("ListDirectory %q: %v", dir, err)
	}
	var listed, queried []string
	for _, e := range entries {
		kind := "file"
		if e.IsDir {
			kind = "dir"
		}
		listed = append(listed, kind+" "+e.Name)
	}
	for _, r := range got {
		kind := "file"
		if r.Mode == sqlQueryDirMode {
			kind = "dir"
		}
		queried = append(queried, kind+" "+r.Path)
	}
	sort.Strings(listed)
	sort.Strings(queried)
	requireSQLQueryPaths(t, "folder "+dir+" against ListDirectory", queried, listed)
}

func requireRecursiveListingAgrees(t *testing.T, s sqlQuerySource, dir string) {
	t.Helper()
	got := sqlQueryRun(t, s, sqlRecursiveListing, dir)
	if len(got) == 0 {
		t.Errorf("under %q: the query listed no file", dir)
	}
	requireSQLQueryRows(t, "under "+dir+" against git ls-tree -r", got, sqlQueryGitTree(t, s, dir, true))
	requireSQLQueryPaths(t, "under "+dir+" against ListDirectory", sqlQueryPaths(got), sqlQueryWalkedPaths(t, s, dir, false))
}

func requireNothingListed(t *testing.T, s sqlQuerySource, dir string) {
	t.Helper()
	if got := sqlQueryRun(t, s, sqlFolderListing, dir); len(got) != 0 {
		t.Errorf("folder listing of %q = %v, want nothing", dir, got)
	}
	if got := sqlQueryRun(t, s, sqlRecursiveListing, dir); len(got) != 0 {
		t.Errorf("recursive listing of %q = %v, want nothing", dir, got)
	}
	if _, err := s.rf.ListDirectory(context.Background(), s.branchID, dir); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("ListDirectory %q: %v, want ErrFileNotFound", dir, err)
	}
}

type sqlQueryRepo struct {
	rf   *RepoFile
	main models.Branch
	url  string
}

func newSQLQueryRepo(t *testing.T) sqlQueryRepo {
	t.Helper()
	transportRequireGit(t)
	rf, _, mainBranch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, mainBranch.ID, sqlQueryFiles())
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return sqlQueryRepo{rf: rf, main: mainBranch, url: srv.URL}
}

func (r sqlQueryRepo) cloneInto(t *testing.T, args ...string) string {
	t.Helper()
	parent := t.TempDir()
	transportGit(t, parent, append(append([]string{"clone"}, args...), r.url, "copy")...)
	return filepath.Join(parent, "copy")
}

func (r sqlQueryRepo) mainSource(t *testing.T) sqlQuerySource {
	t.Helper()
	return sqlQuerySource{rf: r.rf, branchID: r.main.ID, checkout: r.cloneInto(t)}
}

func (r sqlQueryRepo) pushedSource(t *testing.T) sqlQuerySource {
	t.Helper()
	work := r.cloneInto(t)
	transportGit(t, work, "checkout", "-b", "pushed")
	for _, f := range sqlQueryPushedFiles() {
		transportCommit(t, work, f.Path, f.Content, "add "+f.Path)
	}
	transportGit(t, work, "push", "origin", "pushed")
	branch, err := r.rf.GetBranchByName(context.Background(), r.main.RepositoryID, "pushed")
	if err != nil {
		t.Fatalf("GetBranchByName pushed: %v", err)
	}
	return sqlQuerySource{rf: r.rf, branchID: branch.ID, checkout: work}
}
