package mwanachamagit

import (
	"errors"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type comparedBranches struct {
	f       *routedGitFixture
	repo    models.Repository
	main    models.Branch
	feature models.Branch
}

func comparedFeatureBranch(t *testing.T) comparedBranches {
	t.Helper()
	f := newRoutedGitFixture(t, 4)
	f.initRepo(t, "other")
	repo, main := f.initRepo(t, "proj")
	write := func(branchID, path, content string) {
		t.Helper()
		if _, err := f.manager.WriteFile(f.ctx, WriteFileRequest{BranchID: branchID, Path: path, Content: content}); err != nil {
			t.Fatalf("WriteFile %s: %v", path, err)
		}
	}
	write(main.ID, "a.txt", "one\ntwo\nthree\n")
	write(main.ID, "keep.txt", "kept\n")
	feature, err := f.manager.CreateBranch(f.ctx, CreateBranchRequest{RepositoryID: repo.ID, Name: "feature", FromBranchID: main.ID})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	write(feature.ID, "a.txt", "one\nTWO\nthree\n")
	write(feature.ID, "docs/new.md", "hello\n")
	write(main.ID, "main-only.txt", "main moved on\n")
	return comparedBranches{f: f, repo: repo, main: main, feature: feature}
}

func (c comparedBranches) compare(t *testing.T, req CompareRequest) Comparison {
	t.Helper()
	got, err := c.f.manager.Compare(c.f.ctx, req)
	if err != nil {
		t.Fatalf("Compare %+v: %v", req, err)
	}
	return got
}

func comparedPaths(c Comparison) []string {
	out := make([]string, 0, len(c.Items))
	for _, item := range c.Items {
		out = append(out, item.Operation+" "+item.Path)
	}
	return out
}

func TestCompare_BranchNamesOfTheNamedRepositoryAreResolved(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature"})
	if strings.Join(comparedPaths(got), "; ") != "modified a.txt; added docs/new.md" || got.Total != 2 {
		t.Fatalf("Compare by names = %v (total %d), want a.txt modified and docs/new.md added", comparedPaths(got), got.Total)
	}
}

func TestCompare_TheRepositoryIdWorksAsWellAsItsName(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: c.repo.ID, From: "main", To: c.feature.ID})
	if got.Total != 2 {
		t.Fatalf("Compare by repository id = %v, want 2 files", comparedPaths(got))
	}
}

func TestCompare_TheMergeBaseLeavesOutWhatTheTargetDidAfterTheBranchWasCut(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature"})
	for _, item := range got.Items {
		if item.Path == "main-only.txt" {
			t.Fatalf("the merge-base diff shows main-only.txt, which only main changed: %v", comparedPaths(got))
		}
	}
	if got.Base == "" {
		t.Fatalf("the comparison names no merge base")
	}
}

func TestCompare_TipsComparesTheTwoTipsAsTheyStand(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Base: CompareBaseTips})
	if strings.Join(comparedPaths(got), "; ") != "modified a.txt; added docs/new.md; deleted main-only.txt" {
		t.Fatalf("Compare tips = %v, want main-only.txt deleted as well", comparedPaths(got))
	}
}

func TestCompare_FilesModeCountsTheLinesAddedAndRemoved(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature"})
	if got.Items[0].Added != 1 || got.Items[0].Removed != 1 || got.Items[0].Patch != "" {
		t.Fatalf("a.txt = %+v, want 1 added, 1 removed and no patch", got.Items[0])
	}
	if got.Items[1].Added != 1 || got.Items[1].Removed != 0 {
		t.Fatalf("docs/new.md = %+v, want 1 added", got.Items[1])
	}
}

func TestCompare_PatchModeShowsTheChangedLine(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Mode: CompareModePatch, Path: "a.txt"})
	if len(got.Items) != 1 {
		t.Fatalf("Compare patch a.txt = %v, want one file", comparedPaths(got))
	}
	want := "--- a/a.txt\n+++ b/a.txt\n@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n"
	if got.Items[0].Patch != want {
		t.Fatalf("patch =\n%s\nwant\n%s", got.Items[0].Patch, want)
	}
}

func TestCompare_PatchModeShowsAnAddedFileAgainstNothing(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Mode: CompareModePatch, Path: "docs/new.md"})
	want := "--- /dev/null\n+++ b/docs/new.md\n@@ -0,0 +1 @@\n+hello\n"
	if len(got.Items) != 1 || got.Items[0].Patch != want {
		t.Fatalf("patch of an added file = %+v, want\n%s", got.Items, want)
	}
}

func TestCompare_APathPrefixKeepsOnlyTheFilesUnderIt(t *testing.T) {
	c := comparedFeatureBranch(t)
	for _, path := range []string{"docs", "docs/"} {
		got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Path: path})
		if strings.Join(comparedPaths(got), "; ") != "added docs/new.md" || got.Total != 1 {
			t.Fatalf("Compare path %q = %v, want only docs/new.md", path, comparedPaths(got))
		}
	}
}

func TestCompare_APathIsAFolderNotTheStartOfAName(t *testing.T) {
	c := comparedFeatureBranch(t)
	if _, err := c.f.manager.WriteFile(c.f.ctx, WriteFileRequest{BranchID: c.feature.ID, Path: "docs-old/x.md", Content: "old\n"}); err != nil {
		t.Fatalf("WriteFile docs-old/x.md: %v", err)
	}
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Path: "docs"})
	if strings.Join(comparedPaths(got), "; ") != "added docs/new.md" || got.Total != 1 {
		t.Fatalf("Compare path docs = %v, want docs/new.md and not docs-old/x.md", comparedPaths(got))
	}
}

func TestCompare_ALimitOfOneAnswersExactlyOneFile(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Limit: 1})
	if strings.Join(comparedPaths(got), "; ") != "modified a.txt" || got.Total != 2 {
		t.Fatalf("first page of 1 = %v (total %d), want only a.txt of 2", comparedPaths(got), got.Total)
	}
}

func TestCompare_LimitAndOffsetPageOverTheFilesAndTotalCountsThemAll(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{Repo: "proj", From: "main", To: "feature", Limit: 1, Offset: 1})
	if strings.Join(comparedPaths(got), "; ") != "added docs/new.md" || got.Total != 2 {
		t.Fatalf("page 2 of 1 = %v (total %d), want docs/new.md of 2", comparedPaths(got), got.Total)
	}
}

func TestCompare_AnUnknownBranchNameAnswersErrRefNotFound(t *testing.T) {
	c := comparedFeatureBranch(t)
	if _, err := c.f.manager.Compare(c.f.ctx, CompareRequest{Repo: "proj", From: "main", To: "no-such-branch"}); !errors.Is(err, ErrRefNotFound) {
		t.Fatalf("Compare to an unknown branch = %v, want ErrRefNotFound", err)
	}
}

func TestCompare_AnUnknownRepositoryAnswersErrRepoNotInitialised(t *testing.T) {
	c := comparedFeatureBranch(t)
	if _, err := c.f.manager.Compare(c.f.ctx, CompareRequest{Repo: "nope", From: "main", To: "feature"}); !errors.Is(err, ErrRepoNotInitialised) {
		t.Fatalf("Compare in an unknown repository = %v, want ErrRepoNotInitialised", err)
	}
}

func TestCompare_IdsWithoutARepositoryAreFoundInTheRepositoryThatHoldsThem(t *testing.T) {
	c := comparedFeatureBranch(t)
	got := c.compare(t, CompareRequest{From: c.main.ID, To: c.feature.ID})
	if got.Total != 2 {
		t.Fatalf("Compare by ids alone = %v, want 2 files", comparedPaths(got))
	}
}

func TestCompare_AMergeRequestsBranchesShowItsChangedLine(t *testing.T) {
	c := comparedFeatureBranch(t)
	opened, err := c.f.manager.CreateMergeRequest(c.f.ctx, CreateMergeRequestRequest{RepositoryID: c.repo.ID, Title: "feature", SourceBranchID: c.feature.ID, TargetBranchID: c.main.ID})
	if err != nil {
		t.Fatalf("CreateMergeRequest: %v", err)
	}
	mr, err := c.f.manager.GetMergeRequest(c.f.ctx, opened.ID)
	if err != nil {
		t.Fatalf("GetMergeRequest: %v", err)
	}
	got := c.compare(t, CompareRequest{Repo: c.repo.ID, From: mr.TargetBranchID, To: mr.SourceBranchID, Mode: CompareModePatch, Path: "a.txt"})
	if len(got.Items) != 1 || !strings.Contains(got.Items[0].Patch, "\n-two\n+TWO\n") {
		t.Fatalf("the merge request's change = %+v, want the line two changed to TWO", got.Items)
	}
}
