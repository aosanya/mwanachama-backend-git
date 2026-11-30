package mwanachamagit

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func graphPaths(t *testing.T, rf *RepoFile, req QueryGraphRequest) []string {
	t.Helper()
	req.Limit = 1000
	result, err := rf.QueryGraph(context.Background(), req)
	if err != nil {
		t.Fatalf("QueryGraph %+v: %v", req, err)
	}
	paths := []string{}
	for _, node := range result.Nodes {
		paths = append(paths, node.Properties["path"].(string))
	}
	slices.Sort(paths)
	return paths
}

func graphRepoWithFolders(t *testing.T, folders, perFolder int) (*RepoFile, string) {
	t.Helper()
	rf, _, main := newFeatureRepo(t)
	var files []featureFile
	for f := 0; f < folders; f++ {
		for i := 0; i < perFolder; i++ {
			files = append(files, featureFile{Path: fmt.Sprintf("d%02d/f%03d.md", f, i), Content: fmt.Sprintf("file %d of %d", i, f)})
		}
	}
	files = append(files, featureFile{Path: "Docs/Upper.go", Content: "upper\n"}, featureFile{Path: "docs/lower.go", Content: "lower\n"}, featureFile{Path: "docs/notes.txt", Content: "notes\n"})
	writeFeatureFiles(t, rf, main.ID, files)
	return rf, main.ID
}

func TestHeadFileGraph_AFolderFilterOnAFreshBranchOpensNoTree(t *testing.T) {
	rf, main := graphRepoWithFolders(t, 16, 12)
	m := transportManager(t, rf)
	requireIndexed(t, rf, main, "before the query")
	opens := countTreeOpens(t, m)
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"d03/"}})
	if n := opens.count(); n != 0 {
		t.Errorf("a folder filter on a fresh branch opened %d trees, want none", n)
	}
	var want []string
	for i := 0; i < 12; i++ {
		want = append(want, fmt.Sprintf("d03/f%03d.md", i))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folder d03/ = %v, want %v", got, want)
	}
}

func TestHeadFileGraph_AFolderSearchIgnoresCapitalsAndAFileTypeIsASuffix(t *testing.T) {
	rf, main := graphRepoWithFolders(t, 2, 2)
	cases := []struct {
		name string
		req  QueryGraphRequest
		want []string
	}{
		{"folder in capitals", QueryGraphRequest{BranchID: main, Folders: []string{"DOCS/"}}, []string{"Docs/Upper.go", "docs/lower.go", "docs/notes.txt"}},
		{"folder in small letters", QueryGraphRequest{BranchID: main, Folders: []string{"docs/"}}, []string{"Docs/Upper.go", "docs/lower.go", "docs/notes.txt"}},
		{"two folders", QueryGraphRequest{BranchID: main, Folders: []string{"d00/", "D01/f001"}}, []string{"d00/f000.md", "d00/f001.md", "d01/f001.md"}},
		{"a folder and one inside it", QueryGraphRequest{BranchID: main, Folders: []string{"d0", "d00/"}}, []string{"d00/f000.md", "d00/f001.md", "d01/f000.md", "d01/f001.md"}},
		{"a suffix", QueryGraphRequest{BranchID: main, FileTypes: []string{".go"}}, []string{"Docs/Upper.go", "docs/lower.go"}},
		{"a folder and a suffix", QueryGraphRequest{BranchID: main, Folders: []string{"docs/"}, FileTypes: []string{".txt", ".go"}}, []string{"Docs/Upper.go", "docs/lower.go", "docs/notes.txt"}},
		{"the root", QueryGraphRequest{BranchID: main, Folders: []string{""}, FileTypes: []string{".txt"}}, []string{"docs/notes.txt"}},
		{"nothing", QueryGraphRequest{BranchID: main, Folders: []string{"missing/"}}, []string{}},
	}
	for _, c := range cases {
		if got := graphPaths(t, rf, c.req); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHeadFileGraph_ABranchWithoutAFreshListAnswersTheSameFromTheTrees(t *testing.T) {
	rf, main := graphRepoWithFolders(t, 4, 3)
	m := transportManager(t, rf)
	requireIndexed(t, rf, main, "before the query")
	requests := []QueryGraphRequest{
		{BranchID: main, Folders: []string{"d01/", "DOCS/"}},
		{BranchID: main, FileTypes: []string{".go"}},
		{BranchID: main, Folders: []string{"d0"}, FileTypes: []string{".md"}},
		{BranchID: main},
	}
	var fresh [][]string
	for _, req := range requests {
		fresh = append(fresh, graphPaths(t, rf, req))
	}
	for _, statement := range []string{"UPDATE head_file_branch SET head_commit_id = 'stale'"} {
		if err := m.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	opens := countTreeOpens(t, m)
	for i, req := range requests {
		stale := graphPaths(t, rf, req)
		if !reflect.DeepEqual(stale, fresh[i]) {
			t.Errorf("request %d answered %v from the trees, %v from the list", i, stale, fresh[i])
		}
	}
	if opens.count() == 0 {
		t.Errorf("a stale list answered without reading any tree")
	}
}

func TestHeadFileGraph_ADefaultBranchWithoutAListGetsItBackFromAQuery(t *testing.T) {
	rf, main := graphRepoWithFolders(t, 2, 2)
	m := transportManager(t, rf)
	for _, statement := range []string{"DELETE FROM head_file", "DELETE FROM head_file_branch"} {
		if err := m.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"d00/"}}); len(got) != 2 {
		t.Fatalf("folder d00/ without a list = %v, want its two files", got)
	}
	requireIndexed(t, rf, main, "after the query")
}

func TestHeadFileGraph_ABranchWrittenAfterTheListWasBuiltAnswersWithItsNewFile(t *testing.T) {
	rf, main := graphRepoWithFolders(t, 2, 2)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "d00/new.md", Content: "new\n"}})
	headFileDelete(t, rf, main, "d00/f000.md")
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"d00/"}})
	if want := []string{"d00/f001.md", "d00/new.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("folder d00/ = %v, want %v", got, want)
	}
}
