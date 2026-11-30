package mwanachamagit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func filePathsAround(t *testing.T, s fileGitServer, branchID, fileID string, depth int) []string {
	t.Helper()
	result, err := s.rf.GetNeighborhood(context.Background(), branchID, fileID, depth)
	if err != nil {
		t.Fatalf("GetNeighborhood depth %d: %v", depth, err)
	}
	var files GraphResult
	for _, n := range result.Nodes {
		if n.TypeID == "Blob" {
			files.Nodes = append(files.Nodes, n)
		}
	}
	return nodePaths(files)
}

func TestGraphAnswers_ANeighbourhoodOnAPushedHeadFollowsTheFolders(t *testing.T) {
	s := newDeepFileServer(t)
	deep := pushDeepBranch(t, s)
	f3 := blobOnBranch(t, s.rf, deep, "a/b/c/f3.txt")

	for depth, want := range map[int][]string{
		1: {"a/b/c/f3.txt"},
		3: {"a/b/c/d/f4.txt", "a/b/c/f3.txt"},
	} {
		if got := filePathsAround(t, s, deep, f3.ID, depth); !equalStrings(got, want) {
			t.Errorf("files at depth %d from a/b/c/f3.txt on a pushed head = %v, want %v", depth, got, want)
		}
	}
}

func TestGraphAnswers_ANeighbourhoodOnAToolWrittenHeadReachesEveryFileThroughTheRoot(t *testing.T) {
	s := newDeepFileServer(t)
	deep := pushDeepBranch(t, s)
	toolWriteOnto(t, s, deep)
	f3 := blobOnBranch(t, s.rf, deep, "a/b/c/f3.txt")

	want := append([]string{"README.md", deepToolFilePath}, deepFilePaths...)
	got := filePathsAround(t, s, deep, f3.ID, 2)
	if len(got) != len(want) {
		t.Errorf("files at depth 2 from a/b/c/f3.txt after a tool write = %v, want all of %v", got, want)
	}
}

func TestGraphAnswers_AReferenceThatEndsOnACommitIsStillWalked(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	commits := writeFeatureFiles(t, rf, branch.ID, []featureFile{{Path: "a.md", Content: "a"}})
	a := blobOnBranch(t, rf, branch.ID, "a.md")
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: a.ID, RelationshipName: "references", ToEntityID: commits[0].ID})

	around, err := rf.GetNeighborhood(ctx, branch.ID, a.ID, 1)
	if err != nil {
		t.Fatalf("GetNeighborhood: %v", err)
	}
	if !graphHasEdge(around, "references", a.ID, commits[0].ID) {
		t.Errorf("edges from the file = %+v, want the references edge to the commit", around.Edges)
	}
	fromCommit, err := rf.GetNeighborhood(ctx, branch.ID, commits[0].ID, 1)
	if err != nil {
		t.Fatalf("GetNeighborhood from the commit: %v", err)
	}
	if !graphHasEdge(fromCommit, "references", a.ID, commits[0].ID) {
		t.Errorf("edges from the commit = %+v, want the references edge", fromCommit.Edges)
	}
}

func TestGraphAnswers_NoEdgesIsAnEmptyListOnTheWire(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{{Path: "a.md", Content: "a"}})
	a := blobOnBranch(t, rf, branch.ID, "a.md")
	kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "topic"})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: a.ID, RelationshipName: "tagged_with", ToEntityID: kw.ID})

	queried, err := rf.QueryGraph(ctx, QueryGraphRequest{BranchID: branch.ID})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	searched, err := rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: branch.ID, Keywords: []string{kw.ID}})
	if err != nil {
		t.Fatalf("SearchByKeywords: %v", err)
	}
	for name, result := range map[string]GraphResult{"QueryGraph": queried, "SearchByKeywords": searched} {
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if strings.Contains(string(raw), "null,") || result.Edges == nil {
			t.Errorf("%s with no references: edges = %#v, want an empty list", name, result.Edges)
		}
	}
}
