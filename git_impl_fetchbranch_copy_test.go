package mwanachamagit

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func pushOwnFileToFeature(t *testing.T, imp importedTransport, content string) {
	t.Helper()
	transportGit(t, imp.src.WorkingCopy, "checkout", "feature")
	transportCommit(t, imp.src.WorkingCopy, "own.txt", content, "own file")
	transportGit(t, imp.src.WorkingCopy, "push", "origin", "feature")
}

func cloneFolderEntries(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(os.TempDir(), "mwanachama-backend-git-clones"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read clone folder: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func TestTwoRepositoriesFetchingABranchOfTheSameNameAtTheSameTimeEachKeepTheirOwnCopy(t *testing.T) {
	keepCloneCopiesApart(t)
	first := importTransportSource(t)
	second := importTransportSource(t)
	pushOwnFileToFeature(t, first, "from the first\n")
	pushOwnFileToFeature(t, second, "from the second\n")
	ctx := context.Background()

	firstJob, err := first.rf.FetchBranch(ctx, FetchBranchRequest{RepoID: first.repo.ID, BranchID: first.feature.ID})
	if err != nil {
		t.Fatalf("FetchBranch of the first: %v", err)
	}
	secondJob, err := second.rf.FetchBranch(ctx, FetchBranchRequest{RepoID: second.repo.ID, BranchID: second.feature.ID})
	if err != nil {
		t.Fatalf("FetchBranch of the second: %v", err)
	}
	firstFinal := waitFetchJobDone(t, first.rf, firstJob.ID)
	secondFinal := waitFetchJobDone(t, second.rf, secondJob.ID)

	if firstFinal.Status != fetchJobStatusCompleted || secondFinal.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch statuses = %q (%s) and %q (%s), want both completed",
			firstFinal.Status, firstFinal.ErrorMessage, secondFinal.Status, secondFinal.ErrorMessage)
	}
	firstRepo, err := first.rf.GetRepository(ctx, first.repo.ID)
	if err != nil {
		t.Fatalf("GetRepository of the first: %v", err)
	}
	secondRepo, err := second.rf.GetRepository(ctx, second.repo.ID)
	if err != nil {
		t.Fatalf("GetRepository of the second: %v", err)
	}
	if firstRepo.BareClonePath == secondRepo.BareClonePath {
		t.Errorf("both repositories keep their fetched copy in %q", firstRepo.BareClonePath)
	}
	for name, want := range map[string]struct {
		imp     importedTransport
		content string
	}{
		"first":  {first, "from the first\n"},
		"second": {second, "from the second\n"},
	} {
		blob, err := want.imp.rf.ReadFile(ctx, want.imp.feature.ID, "own.txt")
		if err != nil || blob.Content != want.content {
			t.Errorf("the %s repository reads own.txt = %q, %v; want %q", name, blob.Content, err, want.content)
		}
	}
}

func TestAFetchThatFailsLeavesNoCopyBehind(t *testing.T) {
	keepCloneCopiesApart(t)
	imp := importTransportSource(t)
	statement := "CREATE TRIGGER refuse_head BEFORE UPDATE OF head_commit_id ON " + imp.m.tables.Branches +
		" BEGIN SELECT RAISE(ABORT, 'row refused by test'); END"
	if _, err := imp.rf.sql.Exec(statement); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	before := cloneFolderEntries(t)

	job, err := imp.rf.FetchBranch(context.Background(), FetchBranchRequest{RepoID: imp.repo.ID, BranchID: imp.feature.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	final := waitFetchJobDone(t, imp.rf, job.ID)

	if final.Status != fetchJobStatusFailed {
		t.Fatalf("fetch status = %q, want failed", final.Status)
	}
	after := cloneFolderEntries(t)
	if len(after) != len(before) {
		t.Errorf("copies before the fetch %v, after the failed fetch %v", before, after)
	}
}
