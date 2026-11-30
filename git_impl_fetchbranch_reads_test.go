package mwanachamagit

import (
	"context"
	"os"
	"testing"
)

func importSourceWithTwoOwnBranches(t *testing.T) importedTransport {
	t.Helper()
	src := newTransportSource(t)
	for branch, file := range map[string]string{"alpha": "alpha.txt", "beta": "beta.txt"} {
		transportGit(t, src.WorkingCopy, "checkout", "-b", branch, "main")
		transportCommit(t, src.WorkingCopy, file, "only on "+branch+"\n", branch+" file")
		transportGit(t, src.WorkingCopy, "push", "origin", branch)
	}
	rf, m := newEmptyTransportFile(t)
	ctx := context.Background()
	job, err := rf.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: src.BareDir, DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	if final := waitImportDone(t, rf, job.ID); final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	repo, err := rf.GetRepositoryByName(ctx, "imported")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	mainBranch, err := rf.GetBranchByName(ctx, repo.ID, "main")
	if err != nil {
		t.Fatalf("GetBranchByName main: %v", err)
	}
	waitBranchFetched(t, m, mainBranch.ID)
	return importedTransport{rf: rf, m: m, src: src, repo: repo, main: mainBranch}
}

func fetchBranchByName(t *testing.T, imp importedTransport, name string) {
	t.Helper()
	ctx := context.Background()
	branch, err := imp.rf.GetBranchByName(ctx, imp.repo.ID, name)
	if err != nil {
		t.Fatalf("GetBranchByName %s: %v", name, err)
	}
	job, err := imp.rf.FetchBranch(ctx, FetchBranchRequest{RepoID: imp.repo.ID, BranchID: branch.ID})
	if err != nil {
		t.Fatalf("FetchBranch %s: %v", name, err)
	}
	if final := waitFetchJobDone(t, imp.rf, job.ID); final.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch of %s = %q (%s), want completed", name, final.Status, final.ErrorMessage)
	}
}

func TestAFileOfAnEarlierFetchedBranchStillReadsAfterAnotherBranchIsFetched(t *testing.T) {
	keepCloneCopiesApart(t)
	imp := importSourceWithTwoOwnBranches(t)
	ctx := context.Background()

	fetchBranchByName(t, imp, "alpha")
	fetchBranchByName(t, imp, "beta")

	alpha, err := imp.rf.GetBranchByName(ctx, imp.repo.ID, "alpha")
	if err != nil {
		t.Fatalf("GetBranchByName alpha: %v", err)
	}
	beta, err := imp.rf.GetBranchByName(ctx, imp.repo.ID, "beta")
	if err != nil {
		t.Fatalf("GetBranchByName beta: %v", err)
	}
	for name, want := range map[string]struct {
		branchID, path, content string
	}{
		"alpha": {alpha.ID, "alpha.txt", "only on alpha\n"},
		"beta":  {beta.ID, "beta.txt", "only on beta\n"},
	} {
		blob, err := imp.rf.ReadFile(ctx, want.branchID, want.path)
		if err != nil || blob.Content != want.content {
			t.Errorf("%s reads %s = %q, %v; want %q", name, want.path, blob.Content, err, want.content)
		}
	}
}

func TestACopyNoLongerNeededIsRemovedWhenAnotherBranchIsFetched(t *testing.T) {
	keepCloneCopiesApart(t)
	imp := importSourceWithTwoOwnBranches(t)
	ctx := context.Background()
	alpha, err := imp.rf.GetBranchByName(ctx, imp.repo.ID, "alpha")
	if err != nil {
		t.Fatalf("GetBranchByName alpha: %v", err)
	}
	fetchBranchByName(t, imp, "alpha")
	if _, err := imp.rf.ReadFile(ctx, alpha.ID, "alpha.txt"); err != nil {
		t.Fatalf("read alpha.txt: %v", err)
	}
	before := cloneFolderEntries(t)

	fetchBranchByName(t, imp, "beta")

	after := cloneFolderEntries(t)
	if len(after) > len(before) {
		t.Errorf("copies before the second fetch %v, after it %v; the older copy stays", before, after)
	}
	repo, err := imp.rf.GetRepository(ctx, imp.repo.ID)
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	if _, err := os.Stat(repo.BareClonePath); err != nil {
		t.Errorf("the copy the repository points at is missing: %v", err)
	}
}
