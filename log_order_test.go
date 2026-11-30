package mwanachamagit

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	logOrderFirstSecond = 1_700_000_000
	logOrderUTC         = "+0000"
	logOrderEastOfUTC   = "+0530"
)

type logOrderCopy struct {
	t   *testing.T
	dir string
}

func newLogOrderCopy(t *testing.T, remoteURL string) logOrderCopy {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir working copy: %v", err)
	}
	c := logOrderCopy{t: t, dir: dir}
	c.at(0, "init", "-b", "main")
	c.at(0, "remote", "add", "origin", remoteURL)
	return c
}

func (c logOrderCopy) at(second int, args ...string) {
	c.t.Helper()
	c.atZone(second, logOrderUTC, args...)
}

func (c logOrderCopy) atZone(second int, zone string, args ...string) {
	c.t.Helper()
	date := fmt.Sprintf("%d %s", logOrderFirstSecond+second, zone)
	cmd := exec.Command("git", args...)
	cmd.Dir = c.dir
	cmd.Env = append(cmd.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Log Order",
		"GIT_AUTHOR_EMAIL=log@example.com",
		"GIT_COMMITTER_NAME=Log Order",
		"GIT_COMMITTER_EMAIL=log@example.com",
		"GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_DATE="+date,
		"GIT_TERMINAL_PROMPT=0",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		c.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func (c logOrderCopy) commit(second int, name string) {
	c.t.Helper()
	c.commitInZone(second, logOrderUTC, name)
}

func (c logOrderCopy) commitInZone(second int, zone, name string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, name+".txt"), []byte(name+"\n"), 0o644); err != nil {
		c.t.Fatalf("write %s: %v", name, err)
	}
	c.at(second, "add", name+".txt")
	c.atZone(second, zone, "commit", "-m", name)
}

func (c logOrderCopy) branchFrom(name, start string) {
	c.t.Helper()
	c.at(0, "checkout", "-b", name, start)
}

func (c logOrderCopy) onto(name string) {
	c.t.Helper()
	c.at(0, "checkout", name)
}

func (c logOrderCopy) merge(second int, name string, others ...string) {
	c.t.Helper()
	c.at(second, append([]string{"merge", "--no-ff", "-m", name}, others...)...)
}

func buildMergedHistory(c logOrderCopy) {
	c.commit(1000, "base")
	c.branchFrom("side", "main")
	c.commit(1010, "side-one")
	c.commit(1030, "side-two")
	c.commit(1050, "side-three")
	c.onto("main")
	c.commit(1020, "main-one")
	c.branchFrom("other", "main")
	c.commitInZone(1045, logOrderEastOfUTC, "other-one")
	c.commit(1070, "other-two")
	c.onto("main")
	c.commit(1040, "main-two")
	c.merge(1060, "merge-side", "side")
	c.commit(1065, "main-three")
	c.merge(1080, "merge-other", "other")

	c.branchFrom("tie", "main")
	c.commit(1090, "tie-side")
	c.onto("main")
	c.commit(1090, "tie-main")
	c.merge(1100, "merge-tie", "tie")

	c.branchFrom("skew", "main")
	c.commit(900, "skew-older-than-its-parent")
	c.commit(1110, "skew-two")
	c.onto("main")
	c.commit(1120, "main-four")
	c.merge(1130, "merge-skew", "skew")

	c.branchFrom("one", "main")
	c.commit(1140, "octopus-one")
	c.branchFrom("two", "main")
	c.commit(1150, "octopus-two")
	c.branchFrom("three", "main")
	c.commit(1135, "octopus-three")
	c.onto("main")
	c.merge(1160, "merge-octopus", "one", "two", "three")

	c.branchFrom("late", "side")
	c.commit(1170, "late-from-an-old-branch")
	c.onto("main")
	c.merge(1180, "merge-late", "late")
}

func gitLogOfClone(t *testing.T, url, branch string) []string {
	t.Helper()
	parent := t.TempDir()
	transportGit(t, parent, "clone", "--branch", branch, url, "clone")
	return strings.Fields(transportGit(t, filepath.Join(parent, "clone"), "log", "--format=%H"))
}

func loggedSHAs(t *testing.T, gm GitManager, branchID string, filter LogFilter) []string {
	t.Helper()
	entries, err := gm.Log(context.Background(), branchID, filter)
	if err != nil {
		t.Fatalf("Log %+v: %v", filter, err)
	}
	shas := make([]string, 0, len(entries))
	for _, e := range entries {
		shas = append(shas, e.SHA)
	}
	return shas
}

func requireLogAsGit(t *testing.T, gm GitManager, branchID string, want []string) {
	t.Helper()
	got := loggedSHAs(t, gm, branchID, LogFilter{})
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("Log lists %d entries, git log %d\n got %s\nwant %s", len(got), len(want), shortSHAs(got), shortSHAs(want))
	}
}

func requireLimitedLogsAsGit(t *testing.T, gm GitManager, branchID string, want []string) {
	t.Helper()
	for limit := 1; limit <= len(want)+1; limit++ {
		first := want[:min(limit, len(want))]
		got := loggedSHAs(t, gm, branchID, LogFilter{Limit: limit})
		if strings.Join(got, " ") != strings.Join(first, " ") {
			t.Errorf("Log with limit %d\n got %s\nwant %s", limit, shortSHAs(got), shortSHAs(first))
			return
		}
	}
}

func shortSHAs(shas []string) string {
	short := make([]string, 0, len(shas))
	for _, sha := range shas {
		short = append(short, sha[:7])
	}
	return strings.Join(short, " ")
}

type pushedHistory struct {
	gm       GitManager
	branchID string
	want     []string
}

func pushMergedHistoryToSharedDatabase(t *testing.T) pushedHistory {
	t.Helper()
	m := newTestManager(t)
	t.Cleanup(func() { removeTransportClones(m) })
	srv := httptest.NewServer(m.SmartHTTPHandler())
	t.Cleanup(srv.Close)
	url := srv.URL + "/merged-history"
	c := newLogOrderCopy(t, url)
	buildMergedHistory(c)
	c.at(0, "push", "origin", "main")
	ctx := context.Background()
	repo, err := m.GetRepositoryByName(ctx, "merged-history")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	branch, err := m.GetBranchByName(ctx, repo.ID, "main")
	if err != nil {
		t.Fatalf("GetBranchByName main: %v", err)
	}
	return pushedHistory{gm: m, branchID: branch.ID, want: gitLogOfClone(t, url, "main")}
}

func pushMergedHistoryInto(t *testing.T, rf *RepoFile, repositoryID string) pushedHistory {
	t.Helper()
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	c := newLogOrderCopy(t, srv.URL)
	buildMergedHistory(c)
	c.at(0, "push", "origin", "main:merged")
	branch, err := rf.GetBranchByName(context.Background(), repositoryID, "merged")
	if err != nil {
		t.Fatalf("GetBranchByName merged: %v", err)
	}
	return pushedHistory{gm: rf, branchID: branch.ID, want: gitLogOfClone(t, srv.URL, "merged")}
}

func TestLogOrder_ASharedDatabaseListsAMergedHistoryOnceAndAsGitLogDoes(t *testing.T) {
	transportRequireGit(t)
	h := pushMergedHistoryToSharedDatabase(t)
	requireLogAsGit(t, h.gm, h.branchID, h.want)
}

func TestLogOrder_ASharedDatabaseAppliesTheLimitAfterRepeatsAreRemoved(t *testing.T) {
	transportRequireGit(t)
	h := pushMergedHistoryToSharedDatabase(t)
	requireLimitedLogsAsGit(t, h.gm, h.branchID, h.want)
}

func TestLogOrder_ARepositoryFolderListsAMergedHistoryOnceAndAsGitLogDoes(t *testing.T) {
	transportRequireGit(t)
	rf, repo, _ := newFeatureRepo(t)
	h := pushMergedHistoryInto(t, rf, repo.ID)
	requireLogAsGit(t, h.gm, h.branchID, h.want)
}

func TestLogOrder_ARepositoryFolderAppliesTheLimitAfterRepeatsAreRemoved(t *testing.T) {
	transportRequireGit(t)
	rf, repo, _ := newFeatureRepo(t)
	h := pushMergedHistoryInto(t, rf, repo.ID)
	requireLimitedLogsAsGit(t, h.gm, h.branchID, h.want)
}

func TestLogOrder_AHistoryWithOlderRowsMovedAsideIsStillListedAsGitLogDoes(t *testing.T) {
	transportRequireGit(t)
	f := newHistoryFixture(t)
	ctx := context.Background()
	side, err := f.rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: f.repoID, Name: "side"})
	if err != nil {
		t.Fatalf("CreateBranch side: %v", err)
	}
	writeFeatureFiles(t, f.rf, side.ID, []featureFile{{Path: "side/one.txt", Content: "one\n"}, {Path: "side/two.txt", Content: "two\n"}})
	writeFeatureFiles(t, f.rf, f.main.ID, []featureFile{{Path: "main/one.txt", Content: "one\n"}})
	if _, err := f.rf.MergeBranch(ctx, side.ID); err != nil {
		t.Fatalf("MergeBranch side: %v", err)
	}
	writeFeatureFiles(t, f.rf, side.ID, []featureFile{{Path: "side/three.txt", Content: "three\n"}})
	writeFeatureFiles(t, f.rf, f.main.ID, []featureFile{{Path: "main/two.txt", Content: "two\n"}})
	if _, err := f.rf.MergeBranch(ctx, side.ID); err != nil {
		t.Fatalf("second MergeBranch side: %v", err)
	}
	url := f.serve(t)
	before := gitLogOfClone(t, url, "main")
	requireLogAsGit(t, f.rf, f.main.ID, before)

	fillWithRowsThatNeverMove(t, f, historyFillOverBytes)
	writeFeatureFiles(t, f.rf, f.trigger.ID, []featureFile{{Path: "after.txt", Content: "after\n"}})
	if files := f.historyFiles(t); len(files) == 0 {
		t.Fatal("no older rows were moved, so this proves nothing")
	}
	var kept int
	if err := f.rf.sql.QueryRow("SELECT count(*) FROM main." + f.tables.Commits).Scan(&kept); err != nil {
		t.Fatalf("count commit rows: %v", err)
	}
	if kept >= len(before) {
		t.Fatalf("%d commit rows are still in place for a history of %d, so the walk reads nothing moved", kept, len(before))
	}

	want := gitLogOfClone(t, url, "main")
	requireLogAsGit(t, f.rf, f.main.ID, want)
	requireLimitedLogsAsGit(t, f.rf, f.main.ID, want)
}
