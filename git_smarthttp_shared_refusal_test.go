package mwanachamagit

import (
	"context"
	"strings"
	"testing"
)

func TestSmartHTTPSharedPush_ABranchChangedByAToolRefusesThePushInPlainWordsAndANewBranchWorks(t *testing.T) {
	s := newSharedTopic(t)
	ctx := context.Background()
	tool, err := s.m.WriteFile(ctx, WriteFileRequest{BranchID: s.branchID, Path: "tool.txt", Content: "tool\n"})
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	advertisedBefore := transportGit(t, s.work, "ls-remote", "--heads", "origin")
	transportCommit(t, s.work, "notes/pushed.txt", "pushed\n", "pushed after a tool wrote")

	out, pushErr := transportGitMayFail(s.work, "push", "origin", "topic")
	if pushErr == nil {
		t.Fatalf("push succeeded over a tool commit:\n%s", out)
	}
	if !strings.Contains(out, "[remote rejected]") || !strings.Contains(out, pushBranchChanged) {
		t.Errorf("push does not say the branch was changed:\n%s", out)
	}
	for _, leak := range []string{"sqlite", "postgres", "git_", "table", "column", "segment", "bare", "/tmp"} {
		if strings.Contains(strings.ToLower(pushBranchChanged), leak) {
			t.Errorf("refusal names how the repository is stored: %q", leak)
		}
	}
	if after := transportGit(t, s.work, "ls-remote", "--heads", "origin"); after != advertisedBefore {
		t.Errorf("remote advertises %q after the refused push, want %q", after, advertisedBefore)
	}
	assertBranchKeeps(t, s.m, s.branchID, tool.SHA)

	transportGit(t, s.work, "push", "origin", "topic:side")
	repo, err := s.m.GetRepositoryByName(ctx, featureRepoName)
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	side, err := s.m.GetBranchByName(ctx, repo.ID, "side")
	if err != nil {
		t.Fatalf("GetBranchByName side: %v", err)
	}
	assertBranchReads(t, s.m, side.ID, map[string]string{"notes/first.txt": "first\n", "notes/pushed.txt": "pushed\n"})
}

func TestSmartHTTPSharedPush_ARefusedBranchDoesNotStopTheOtherBranchesOfTheSamePush(t *testing.T) {
	s := newSharedTopic(t)
	ctx := context.Background()
	if _, err := s.m.WriteFile(ctx, WriteFileRequest{BranchID: s.branchID, Path: "tool.txt", Content: "tool\n"}); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	pushed := transportCommit(t, s.work, "notes/pushed.txt", "pushed\n", "pushed after a tool wrote")

	out, pushErr := transportGitMayFail(s.work, "push", "origin", "topic", "topic:fresh")
	if pushErr == nil {
		t.Fatalf("push of a refused branch succeeded:\n%s", out)
	}
	if !strings.Contains(out, pushBranchChanged) {
		t.Errorf("push does not say the branch was changed:\n%s", out)
	}
	repo, err := s.m.GetRepositoryByName(ctx, featureRepoName)
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	fresh, err := s.m.GetBranchByName(ctx, repo.ID, "fresh")
	if err != nil {
		t.Fatalf("GetBranchByName fresh: %v", err)
	}
	if fresh.SHA != pushed {
		t.Errorf("fresh tip = %q, want %q", fresh.SHA, pushed)
	}
}
