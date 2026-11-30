//go:build integration

package mwanachamagit

import "testing"

func newPostgresSearchHeadRepo(t *testing.T) searchHeadRepo {
	t.Helper()
	m, s := newPostgresGitManager(t, nil)
	searcher, err := NewPostgresBlobSearcher(m.db, s)
	if err != nil {
		t.Fatalf("NewPostgresBlobSearcher: %v", err)
	}
	m.searcher = searcher
	otherName := uniqueRepoName(t, "another")
	other := initSharedRepo(t, m, otherName)
	searchHeadRepo{gm: m, repoName: otherName, main: other}.write(t, other.ID, "elsewhere/other.md", repeatedWordText(0))
	name := uniqueRepoName(t, "searched")
	r := searchHeadRepo{gm: m, repoName: name, main: initSharedRepo(t, m, name)}
	r.buildVersions(t)
	return r
}

func TestSearchHead_PostgresNamesEachMatchingFileOfTheBranchOnce(t *testing.T) {
	requireOneResultForEachHeadFile(t, newPostgresSearchHeadRepo(t))
}

func TestSearchHead_PostgresAppliesTheLimitToTheFilesOfTheBranch(t *testing.T) {
	requireLimitCountsHeadFiles(t, newPostgresSearchHeadRepo(t))
}
