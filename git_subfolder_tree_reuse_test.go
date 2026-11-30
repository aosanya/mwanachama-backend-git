package mwanachamagit

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func newSubfolderReuseServer(t *testing.T) fileGitServer {
	t.Helper()
	transportRequireGit(t)
	rf, repo, mainBranch := newFeatureRepo(t)
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	return fileGitServer{rf: rf, repo: repo.ID, main: mainBranch.ID, url: srv.URL}
}

func requireSubfolderFilesSurviveAPush(t *testing.T, depth int, pushedPathFor func(folder string) string) {
	t.Helper()
	s := newSubfolderReuseServer(t)
	ctx := context.Background()
	folder := strings.TrimSuffix(strings.Repeat("d/", depth), "/")
	toolPath := folder + "/guide.md"
	pushedPath := pushedPathFor(folder)
	writeFeatureFiles(t, s.rf, s.main, []featureFile{
		{Path: "README.md", Content: "# widgets\n"},
		{Path: toolPath, Content: "guide\n"},
	})

	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "pushed")
	transportCommit(t, work, pushedPath, "other\n", "add "+pushedPath)
	transportGit(t, work, "push", "origin", "pushed")
	branch, err := s.rf.GetBranchByName(ctx, s.repo, "pushed")
	if err != nil {
		t.Fatalf("GetBranchByName pushed: %v", err)
	}

	for path, want := range map[string]string{toolPath: "guide\n", pushedPath: "other\n", "README.md": "# widgets\n"} {
		blob, err := s.rf.ReadFile(ctx, branch.ID, path)
		if err != nil {
			t.Errorf("ReadFile %s on the pushed branch: %v", path, err)
			continue
		}
		if blob.Content != want {
			t.Errorf("ReadFile %s = %q, want %q", path, blob.Content, want)
		}
	}
}

func TestSubfolderTreeReuse_ToolWrittenFileSurvivesAPushAtDepthOne(t *testing.T) {
	requireSubfolderFilesSurviveAPush(t, 1, siblingInFolder)
}

func TestSubfolderTreeReuse_ToolWrittenFileSurvivesAPushAtDepthFour(t *testing.T) {
	requireSubfolderFilesSurviveAPush(t, 4, siblingInFolder)
}

func siblingInFolder(folder string) string { return folder + "/other.md" }

func fileOutsideFolder(string) string { return "other.md" }

func TestSubfolderTreeReuse_UntouchedToolWrittenFolderSurvivesAPushAtDepthOne(t *testing.T) {
	requireSubfolderFilesSurviveAPush(t, 1, fileOutsideFolder)
}

func TestSubfolderTreeReuse_UntouchedToolWrittenFolderSurvivesAPushAtDepthFour(t *testing.T) {
	requireSubfolderFilesSurviveAPush(t, 4, fileOutsideFolder)
}
