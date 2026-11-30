package mwanachamagit

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
)

var errHeadMoveRefused = errors.New("head move refused")

func refuseEveryHeadMove(t *testing.T, m *gitManager) {
	t.Helper()
	err := m.db.Callback().Update().Before("gorm:begin_transaction").Register("deleteedges:refuse", func(db *gorm.DB) {
		values, ok := db.Statement.Dest.(map[string]any)
		if ok && values["head_commit_id"] != nil {
			_ = db.AddError(errHeadMoveRefused)
		}
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
}

func TestDeleteFile_ARefusedDeleteKeepsTheTagsAndReferencesOfTheFile(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: "testrepo"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branch, err := m.CreateBranch(ctx, CreateBranchRequest{RepositoryID: repo.ID, Name: "task-refused-delete"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	guide := writeTestFile(t, m, branch.ID, "docs/guide.md", "# Guide")
	other := writeTestFile(t, m, branch.ID, "docs/other.md", "# Other")
	keyword, err := m.CreateKeyword(ctx, CreateKeywordRequest{Name: "guide"})
	if err != nil {
		t.Fatalf("CreateKeyword: %v", err)
	}
	for _, edge := range []CreateEdgeRequest{
		{BranchID: branch.ID, FromEntityID: guide, ToEntityID: keyword.ID, RelationshipName: "tagged_with"},
		{BranchID: branch.ID, FromEntityID: guide, ToEntityID: other, RelationshipName: "references", Properties: map[string]any{"descriptor": "depends_on"}},
	} {
		if err := m.CreateEdge(ctx, edge); err != nil {
			t.Fatalf("CreateEdge %s: %v", edge.RelationshipName, err)
		}
	}

	refuseEveryHeadMove(t, m)
	if _, err := m.DeleteFile(ctx, DeleteFileRequest{BranchID: branch.ID, Path: "docs/guide.md"}); err == nil {
		t.Fatalf("DeleteFile answered success although every head move was refused")
	}

	if _, err := m.ReadFile(ctx, branch.ID, "docs/guide.md"); err != nil {
		t.Fatalf("the file after the refused delete: %v", err)
	}
	if got := countTaggedWith(t, m, guide, branch.ID); got != 1 {
		t.Errorf("tags of the file after a refused delete = %d, want 1", got)
	}
	if got := countReferences(t, m, guide, branch.ID); got != 1 {
		t.Errorf("references of the file after a refused delete = %d, want 1", got)
	}
}

func TestRepoFileDeleteFile_ARefusedDeleteKeepsTheTagsAndReferencesOfTheFile(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "docs/guide.md", Content: "# Guide"},
		{Path: "docs/other.md", Content: "# Other"},
	})
	guide := blobOnBranch(t, rf, branch.ID, "docs/guide.md")
	other := blobOnBranch(t, rf, branch.ID, "docs/other.md")
	keyword := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "guide"})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: guide.ID, ToEntityID: keyword.ID, RelationshipName: "tagged_with"})
	mustCreateEdge(t, rf, CreateEdgeRequest{
		BranchID: branch.ID, FromEntityID: guide.ID, ToEntityID: other.ID,
		RelationshipName: "references", Properties: map[string]any{"descriptor": "depends_on"},
	})

	m := transportManager(t, rf)
	refuseEveryHeadMove(t, m)
	if _, err := rf.DeleteFile(ctx, DeleteFileRequest{BranchID: branch.ID, Path: "docs/guide.md"}); err == nil {
		t.Fatalf("DeleteFile answered success although every head move was refused")
	}

	blobOnBranch(t, rf, branch.ID, "docs/guide.md")
	if got := countTaggedWith(t, m, guide.ID, branch.ID); got != 1 {
		t.Errorf("tags of the file after a refused delete = %d, want 1", got)
	}
	if got := countReferences(t, m, guide.ID, branch.ID); got != 1 {
		t.Errorf("references of the file after a refused delete = %d, want 1", got)
	}
}
