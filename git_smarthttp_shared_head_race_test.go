package mwanachamagit

import (
	"context"
	"net/http/httptest"
	"testing"
)

type sharedTopic struct {
	m        *gitManager
	work     string
	branchID string
}

func newSharedTopic(t *testing.T) sharedTopic {
	t.Helper()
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
	return sharedTopic{m: m, work: work, branchID: topic.ID}
}

func TestSmartHTTPHeadRace_APushThatMeetsAToolWriteOnTheSharedDatabaseKeepsTheToolCommit(t *testing.T) {
	s := newSharedTopic(t)
	pushed := transportCommit(t, s.work, "notes/pushed.txt", "pushed\n", "pushed while a tool writes")
	var written string
	var writeErr error
	arm, mustHaveRun := beforeNextHeadMove(t, s.m, func() {
		commit, err := s.m.WriteFile(context.Background(), WriteFileRequest{BranchID: s.branchID, Path: "tool.txt", Content: "tool\n"})
		written, writeErr = commit.SHA, err
	})
	arm()
	output, pushErr := transportGitMayFail(s.work, "push", "origin", "topic")
	mustHaveRun()
	if writeErr != nil {
		t.Fatalf("WriteFile: %v", writeErr)
	}
	if pushErr != nil {
		t.Logf("push refused: %v\n%s", pushErr, output)
		assertBranchKeeps(t, s.m, s.branchID, written)
		return
	}
	assertBranchKeeps(t, s.m, s.branchID, pushed, written)
}

func TestSmartHTTPHeadRace_APushAfterAToolWriteOnTheSharedDatabaseKeepsTheToolCommit(t *testing.T) {
	s := newSharedTopic(t)
	commit, err := s.m.WriteFile(context.Background(), WriteFileRequest{BranchID: s.branchID, Path: "tool.txt", Content: "tool\n"})
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	pushed := transportCommit(t, s.work, "notes/pushed.txt", "pushed\n", "pushed after a tool wrote")
	output, pushErr := transportGitMayFail(s.work, "push", "origin", "topic")
	if pushErr != nil {
		t.Logf("push refused: %v\n%s", pushErr, output)
		assertBranchKeeps(t, s.m, s.branchID, commit.SHA)
		return
	}
	assertBranchKeeps(t, s.m, s.branchID, pushed, commit.SHA)
}
