package mwanachamagit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	fileLimitBytes     = 32 << 20
	fileLimitMessage   = "32 MiB"
	mergeHalfBytes     = 18 << 20
	mergeLineBytes     = 1023
	mergeBaseDocument  = "top\nmiddle\nbottom\n"
	mergedDocumentPath = "doc.txt"
)

func repeatedText(bytes int) string {
	return strings.Repeat("x", bytes)
}

func lineBlock(letter string, bytes int) string {
	line := strings.Repeat(letter, mergeLineBytes) + "\n"
	return strings.Repeat(line, bytes/len(line))
}

func headOf(t *testing.T, m *gitManager, branchID string) string {
	t.Helper()
	branch, err := m.GetBranch(context.Background(), branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	return branch.HeadCommitID
}

func TestFileLimit_WriteFileRefusesAFileOverThirtyTwoMiBAndTheBranchStaysWhereItWas(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	_, branch := mbRepo(t, m, "limit")
	mbCommit(t, m, branch.ID, "small.txt", "small")
	before := headOf(t, m, branch.ID)

	_, err := m.WriteFile(ctx, WriteFileRequest{BranchID: branch.ID, Path: "huge.txt", Content: repeatedText(fileLimitBytes + 1)})

	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("WriteFile err = %v, want ErrFileTooLarge", err)
	}
	if !strings.Contains(err.Error(), fileLimitMessage) || !strings.Contains(err.Error(), "huge.txt") {
		t.Errorf("message = %q, want the file name and %q", err.Error(), fileLimitMessage)
	}
	if after := headOf(t, m, branch.ID); after != before {
		t.Errorf("branch moved from %s to %s", before, after)
	}
	if _, err := m.ReadFile(ctx, branch.ID, "huge.txt"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("ReadFile huge.txt err = %v, want ErrFileNotFound", err)
	}
}

func TestFileLimit_WriteFileAcceptsAFileOfExactlyThirtyTwoMiB(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	_, branch := mbRepo(t, m, "limit-edge")

	if _, err := m.WriteFile(ctx, WriteFileRequest{BranchID: branch.ID, Path: "edge.txt", Content: repeatedText(fileLimitBytes)}); err != nil {
		t.Fatalf("WriteFile of exactly 32 MiB: %v", err)
	}
}

func TestFileLimit_MergeRefusesAResultOverThirtyTwoMiBAndTheDefaultBranchStaysWhereItWas(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	repo, main := mbRepo(t, m, "limit-merge")
	mbCommit(t, m, main.ID, mergedDocumentPath, mergeBaseDocument)
	source, err := m.CreateBranch(ctx, CreateBranchRequest{RepositoryID: repo.ID, Name: "source"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	mbCommit(t, m, main.ID, mergedDocumentPath, lineBlock("a", mergeHalfBytes)+"middle\nbottom\n")
	mbCommit(t, m, source.ID, mergedDocumentPath, "top\nmiddle\n"+lineBlock("b", mergeHalfBytes))
	before := headOf(t, m, main.ID)

	_, err = m.MergeBranch(ctx, source.ID)

	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("MergeBranch err = %v, want ErrFileTooLarge", err)
	}
	if !strings.Contains(err.Error(), fileLimitMessage) || !strings.Contains(err.Error(), mergedDocumentPath) {
		t.Errorf("message = %q, want the file name and %q", err.Error(), fileLimitMessage)
	}
	if after := headOf(t, m, main.ID); after != before {
		t.Errorf("default branch moved from %s to %s", before, after)
	}
	var blobs []models.Blob
	if err := m.db.Table(m.tables.Blobs).Where("size > ?", fileLimitBytes).Find(&blobs).Error; err != nil || len(blobs) != 0 {
		t.Errorf("a blob over the limit was stored: %d rows (err=%v)", len(blobs), err)
	}
}
