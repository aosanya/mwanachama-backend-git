package mwanachamagit

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestSmartHTTP_AToolWriteThatMeetsAPushKeepsBothCommits(t *testing.T) {
	transportRequireGit(t)
	ctx := context.Background()
	m := newTestManager(t)
	srv := httptest.NewServer(m.SmartHTTPHandler())
	t.Cleanup(srv.Close)
	t.Cleanup(func() { removeTransportClones(m) })
	work := t.TempDir()
	transportGit(t, work, "init", "-b", "topic")
	transportGit(t, work, "remote", "add", "origin", srv.URL+"/"+featureRepoName)
	transportCommit(t, work, "notes/first.txt", "first\n", "first")
	transportGit(t, work, "push", "origin", "topic")
	repo, err := m.GetRepositoryByName(ctx, featureRepoName)
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	topic, err := m.GetBranchByName(ctx, repo.ID, "topic")
	if err != nil {
		t.Fatalf("GetBranchByName: %v", err)
	}
	pushed := transportCommit(t, work, "notes/pushed.txt", "pushed\n", "pushed while a tool writes")

	var pushOutput string
	var pushErr error
	arm, mustHaveRun := beforeNextHeadMove(t, m, func() {
		pushOutput, pushErr = transportGitMayFail(work, "push", "origin", "topic")
	})
	arm()
	commit, err := m.WriteFile(ctx, WriteFileRequest{BranchID: topic.ID, Path: "tool.txt", Content: "tool\n"})
	mustHaveRun()
	if pushErr != nil {
		t.Fatalf("push: %v\n%s", pushErr, pushOutput)
	}
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	assertBranchKeeps(t, m, topic.ID, pushed, commit.SHA)
	assertBranchReads(t, m, topic.ID, map[string]string{
		"notes/first.txt": "first\n", "notes/pushed.txt": "pushed\n", "tool.txt": "tool\n",
	})
}
