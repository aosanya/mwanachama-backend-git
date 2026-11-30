package mwanachamagit

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

const bareRepositoryName = "widgets"

type bareGitServer struct {
	m    *gitManager
	url  string
	work string
	tip  string
}

func newBareGitServer(t *testing.T) bareGitServer {
	t.Helper()
	transportRequireGit(t)
	m := newTestManager(t)
	srv := httptest.NewServer(m.SmartHTTPHandler())
	t.Cleanup(srv.Close)
	url := srv.URL + "/" + bareRepositoryName
	work := t.TempDir()
	transportGit(t, work, "init", "-b", "main")
	transportGit(t, work, "remote", "add", "origin", url)
	tip := transportCommit(t, work, "README.md", deltaUnit, "first")
	transportGit(t, work, "push", "origin", "main")
	return bareGitServer{m: m, url: url, work: work, tip: tip}
}

func (s bareGitServer) requireNoBranch(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	repo, err := s.m.GetRepositoryByName(ctx, bareRepositoryName)
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	if _, err := s.m.GetBranchByName(ctx, repo.ID, name); err == nil {
		t.Errorf("a branch row named %q exists", name)
	}
	bare, err := s.m.openOrInitBareRepo(ctx, bareRepositoryName)
	if err != nil {
		t.Fatalf("openOrInitBareRepo: %v", err)
	}
	if _, err := bare.Reference(plumbing.NewBranchReferenceName(name), true); err == nil {
		t.Errorf("the bare clone holds refs/heads/%s", name)
	}
}

func TestBarePushFileLimit_AFileOverThirtyTwoMiBInASmallPackIsRefusedAndNoRefMoves(t *testing.T) {
	s := newBareGitServer(t)
	transportGit(t, s.work, "checkout", "-b", "big")
	commitZeroFile(t, s.work, oversizedFileName, oversizedFileBytes)

	out, err := transportGitMayFail(s.work, "push", "origin", "big")

	if err == nil {
		t.Fatalf("a push of a %d MiB file was accepted:\n%s", oversizedFileBytes>>20, out)
	}
	if !strings.Contains(out, pushFileMessage) {
		t.Errorf("the refusal did not reach the git client:\n%s", out)
	}
	s.requireNoBranch(t, "big")
}

func TestBarePushFileLimit_ADeltaThatGrowsAFilePastThirtyTwoMiBIsRefusedAndNoRefMoves(t *testing.T) {
	s := newBareGitServer(t)
	growth := newSelfContainedGrowthPush(t, s.tip)

	statuses := sendRawPack(t, s.url, growth.commit, growth.pack)

	if statuses["refs/heads/grow"] == "ok" || !strings.Contains(statuses["refs/heads/grow"], pushFileMessage) {
		t.Errorf("statuses = %v, want a refusal carrying %q", statuses, pushFileMessage)
	}
	s.requireNoBranch(t, "grow")
}

func TestBarePushFileLimit_AFileUnderThirtyTwoMiBIsStillAccepted(t *testing.T) {
	s := newBareGitServer(t)
	transportGit(t, s.work, "checkout", "-b", "fits")
	commitZeroFile(t, s.work, "fits.bin", thinBaseFileBytes)

	transportGit(t, s.work, "push", "origin", "fits")

	repo, err := s.m.GetRepositoryByName(context.Background(), bareRepositoryName)
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	if _, err := s.m.GetBranchByName(context.Background(), repo.ID, "fits"); err != nil {
		t.Errorf("GetBranchByName fits: %v", err)
	}
}
