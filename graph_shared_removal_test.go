package mwanachamagit

import (
	"context"
	"testing"
)

func TestGraphHeadFiles_RemovingAnEdgeFromACopyRemovesItFromTheContent(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "docs/x.md", Content: "same words"},
		{Path: "copy/y.md", Content: "same words"},
		{Path: "target.md", Content: "the target"},
	})
	x := blobOnBranch(t, rf, branch.ID, "docs/x.md")
	y := blobOnBranch(t, rf, branch.ID, "copy/y.md")
	target := blobOnBranch(t, rf, branch.ID, "target.md")
	kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "marked"})
	edges := []struct{ name, to string }{{"tagged_with", kw.ID}, {"depends_on", target.ID}}

	for _, edge := range edges {
		mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: x.ID, RelationshipName: edge.name, ToEntityID: edge.to})
		if err := rf.DeleteEdge(ctx, DeleteEdgeRequest{BranchID: branch.ID, FromEntityID: y.ID, RelationshipName: edge.name, ToEntityID: edge.to}); err != nil {
			t.Fatalf("DeleteEdge %s from the copy: %v", edge.name, err)
		}
	}

	found, err := rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: branch.ID, Keywords: []string{kw.ID}})
	if err != nil {
		t.Fatalf("SearchByKeywords: %v", err)
	}
	if got := nodePaths(found); len(got) != 0 {
		t.Errorf("files still tagged after the tag was removed from the copy: %v", got)
	}
	queried, err := rf.QueryGraph(ctx, QueryGraphRequest{BranchID: branch.ID})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	for _, from := range []string{x.ID, y.ID} {
		if graphHasEdge(queried, "depends_on", from, target.ID) {
			t.Errorf("depends_on from %s is still there after it was removed from the copy", from)
		}
	}
}
