//go:build integration

package mwanachamagit

import (
	"context"
	"testing"
)

func TestLogOrder_PostgresListsEachSaveOfAMergedHistoryOnce(t *testing.T) {
	ctx := context.Background()
	m, _ := newPostgresGitManager(t, nil)
	main := initSharedRepo(t, m, uniqueRepoName(t, "merged-history"))
	made := map[string]bool{}
	write := func(branchID, path string) {
		commit, err := m.WriteFile(ctx, WriteFileRequest{BranchID: branchID, Path: path, Content: path + "\n"})
		if err != nil {
			t.Fatalf("WriteFile %s: %v", path, err)
		}
		made[commit.SHA] = true
	}
	write(main.ID, "base.txt")
	side, err := m.CreateBranch(ctx, CreateBranchRequest{RepositoryID: main.RepositoryID, Name: "side"})
	if err != nil {
		t.Fatalf("CreateBranch side: %v", err)
	}
	head := ""
	for _, round := range []string{"one", "two"} {
		write(side.ID, "side/"+round+"-first.txt")
		write(side.ID, "side/"+round+"-second.txt")
		write(main.ID, "main/"+round+".txt")
		merged, err := m.MergeBranch(ctx, side.ID)
		if err != nil {
			t.Fatalf("MergeBranch %s: %v", round, err)
		}
		head = merged.SHA
		made[head] = true
	}

	listed := loggedSHAs(t, m, main.ID, LogFilter{})
	seen := map[string]bool{}
	for _, sha := range listed {
		if seen[sha] || !made[sha] {
			t.Fatalf("Log lists %s twice or never saved it: %s", sha, shortSHAs(listed))
		}
		seen[sha] = true
	}
	if len(listed) != len(made) || listed[0] != head {
		t.Fatalf("Log lists %d entries for %d saves, first %s, want the head %s", len(listed), len(made), listed[0], head)
	}
	if limited := loggedSHAs(t, m, main.ID, LogFilter{Limit: 5}); len(limited) != 5 {
		t.Fatalf("Log with limit 5 lists %d", len(limited))
	}
}
