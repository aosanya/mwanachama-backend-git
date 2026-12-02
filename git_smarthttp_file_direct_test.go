package mwanachamagit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-shared/spec"
)

func allowDirectPush(t *testing.T, s fileGitServer, names ...string) {
	t.Helper()
	m := s.rf.GitManager.(*gitManager)
	listed := make([]any, 0, len(names))
	for _, name := range names {
		listed = append(listed, name)
	}
	if err := spec.PutDefinitionSettings(m.db, m.store.Spec(), map[string]any{
		directPushSetting: listed,
	}); err != nil {
		t.Fatalf("PutDefinitionSettings: %v", err)
	}
}

func TestRepoFileGitHTTP_APushToTheDefaultBranchIsAcceptedWhenTheRepositoryIsListed(t *testing.T) {
	s := newFileGitServer(t)
	ctx := context.Background()
	allowDirectPush(t, s, featureRepoName)
	before, err := s.rf.GetBranch(ctx, s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}

	work := s.clone(t)
	transportCommit(t, work, "direct.txt", "straight to main\n", "straight to main")
	transportGit(t, work, "push", "origin", "main")

	after, err := s.rf.GetBranch(ctx, s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if after.SHA == before.SHA {
		t.Fatalf("default branch did not move from %s", before.SHA)
	}
	fresh := s.clone(t)
	if got := readCloned(t, fresh, "direct.txt"); got != "straight to main\n" {
		t.Errorf("cloned direct.txt = %q", got)
	}
}

func TestRepoFileGitHTTP_APushToTheDefaultBranchIsAcceptedWhenTheStartupOptionListsTheRepository(t *testing.T) {
	s := newFileGitServer(t)
	ctx := context.Background()
	WithDirectPushRepositories(featureRepoName)(s.rf.GitManager.(*gitManager))
	before, err := s.rf.GetBranch(ctx, s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}

	work := s.clone(t)
	transportCommit(t, work, "direct.txt", "straight to main\n", "straight to main")
	transportGit(t, work, "push", "origin", "main")

	after, err := s.rf.GetBranch(ctx, s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if after.SHA == before.SHA {
		t.Fatalf("default branch did not move from %s", before.SHA)
	}
}

func TestRepoFileGitHTTP_APushToTheDefaultBranchIsStillRefusedWhenAnotherRepositoryIsListed(t *testing.T) {
	s := newFileGitServer(t)
	ctx := context.Background()
	allowDirectPush(t, s, "some-other-repository")
	before, err := s.rf.GetBranch(ctx, s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}

	work := s.clone(t)
	transportCommit(t, work, "sneaky.txt", "x\n", "straight to main")
	out, err := transportGitMayFail(work, "push", "origin", "main")
	if err == nil {
		t.Fatalf("push to the default branch succeeded:\n%s", out)
	}
	if !strings.Contains(out, refusedDefaultBranch) {
		t.Errorf("refusal did not carry the plain message:\n%s", out)
	}
	after, err := s.rf.GetBranch(ctx, s.main)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	if after.SHA != before.SHA {
		t.Errorf("default branch moved from %s to %s", before.SHA, after.SHA)
	}
	fresh := s.clone(t)
	if _, err := os.Stat(filepath.Join(fresh, "sneaky.txt")); err == nil {
		t.Error("the refused commit is visible in a new clone")
	}
}

func TestRepoFileGitHTTP_TheDefaultBranchCannotBeDeletedEvenWhenTheRepositoryIsListed(t *testing.T) {
	s := newFileGitServer(t)
	ctx := context.Background()
	allowDirectPush(t, s, featureRepoName)

	work := s.clone(t)
	out, err := transportGitMayFail(work, "push", "origin", "--delete", "main")
	if err == nil {
		t.Fatalf("deleting the default branch succeeded:\n%s", out)
	}
	if _, err := s.rf.GetBranch(ctx, s.main); err != nil {
		t.Errorf("default branch lost after a refused delete: %v", err)
	}
}
