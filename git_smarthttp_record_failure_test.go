package mwanachamagit

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"gorm.io/gorm"
)

const notRecordedRefusal = "the hub could not record this push; push again"

func TestSmartHTTPPush_ARecordingFailureRejectsThePushAndTheSamePushWorksLater(t *testing.T) {
	transportRequireGit(t)
	ctx := context.Background()
	m := newTestManager(t)
	srv := httptest.NewServer(m.SmartHTTPHandler())
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		if repo, err := m.GetRepositoryByName(ctx, "refused"); err == nil && repo.BareClonePath != "" {
			_ = os.RemoveAll(repo.BareClonePath)
		}
	})
	remote := srv.URL + "/refused"
	work := t.TempDir()
	transportGit(t, work, "init", "-b", "main")
	transportGit(t, work, "remote", "add", "origin", remote)
	first := transportCommit(t, work, "README.md", "# widgets\n", "add the readme")
	transportGit(t, work, "push", "origin", "main")
	second := transportCommit(t, work, "docs/guide.md", "guide\n", "add the guide")
	transportGit(t, work, "branch", "topic")

	const hidden = "relation git_trees column entries"
	refuseTreeRows := func(tx *gorm.DB) {
		if tx.Statement.Table == m.tables.Trees {
			_ = tx.AddError(errors.New(hidden))
		}
	}
	if err := m.db.Callback().Create().Before("gorm:create").Register("refuse_tree_rows", refuseTreeRows); err != nil {
		t.Fatalf("register refusal: %v", err)
	}

	for _, branch := range []string{"main", "topic"} {
		out, err := transportGitMayFail(work, "push", "origin", branch)
		if err == nil {
			t.Errorf("push of %s succeeded although it was not recorded:\n%s", branch, out)
		}
		if !strings.Contains(out, "[remote rejected]") || !strings.Contains(out, notRecordedRefusal) {
			t.Errorf("push of %s does not say it was not recorded:\n%s", branch, out)
		}
		if strings.Contains(out, hidden) {
			t.Errorf("push of %s shows the storage error:\n%s", branch, out)
		}
	}
	advertised := transportGit(t, work, "ls-remote", "--heads", "origin")
	if want := first + "\trefs/heads/main"; advertised != want {
		t.Errorf("remote advertises %q after the rejected pushes, want %q", advertised, want)
	}

	if err := m.db.Callback().Create().Remove("refuse_tree_rows"); err != nil {
		t.Fatalf("remove refusal: %v", err)
	}
	transportGit(t, work, "push", "origin", "main", "topic")
	repo, err := m.GetRepositoryByName(ctx, "refused")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	for _, name := range []string{"main", "topic"} {
		branch, err := m.GetBranchByName(ctx, repo.ID, name)
		if err != nil {
			t.Errorf("GetBranchByName %s: %v", name, err)
			continue
		}
		if branch.SHA != second {
			t.Errorf("%s tip = %q, want %q", name, branch.SHA, second)
		}
		if _, err := m.ReadFile(ctx, branch.ID, "docs/guide.md"); err != nil {
			t.Errorf("ReadFile on %s: %v", name, err)
		}
	}
}
