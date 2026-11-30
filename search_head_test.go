package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	searchHeadWord        = "borehole"
	searchHeadOldWord     = "windmill"
	searchHeadEditedPath  = "docs/edited.md"
	searchHeadDeepPath    = "docs/a/b/c/d/deep.md"
	searchHeadCopyPath    = "copies/second.md"
	searchHeadDroppedPath = "docs/dropped.md"
	searchHeadLostPath    = "docs/lost-the-word.md"
	searchHeadSidePath    = "docs/side-only.md"
	searchHeadSharedText  = "The committee met about the borehole and the roof and the road and the school.\n"
	searchHeadSideBranch  = "side"
)

type searchHeadRepo struct {
	gm       GitManager
	repoName string
	main     models.Branch
}

func (r searchHeadRepo) write(t *testing.T, branchID, path, content string) {
	t.Helper()
	if _, err := r.gm.WriteFile(context.Background(), WriteFileRequest{BranchID: branchID, Path: path, Content: content}); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func (r searchHeadRepo) search(t *testing.T, branch, query string, limit int) []BlobSearchResult {
	t.Helper()
	got, err := r.gm.SearchBlobs(context.Background(), SearchBlobsRequest{
		Query: query, RepositoryName: r.repoName, BranchName: branch, Limit: limit,
	})
	if err != nil {
		t.Fatalf("SearchBlobs %q on %q: %v", query, branch, err)
	}
	return got
}

func repeatedWordText(version int) string {
	return strings.Repeat(searchHeadWord+" ", 20) + fmt.Sprintf("old version %d\n", version)
}

func (r searchHeadRepo) buildVersions(t *testing.T) {
	t.Helper()
	for version := 1; version <= 5; version++ {
		r.write(t, r.main.ID, searchHeadEditedPath, repeatedWordText(version))
	}
	r.write(t, r.main.ID, searchHeadEditedPath, searchHeadSharedText+"The newest version.\n")
	r.write(t, r.main.ID, searchHeadDeepPath, searchHeadSharedText)
	r.write(t, r.main.ID, searchHeadCopyPath, searchHeadSharedText)
	r.write(t, r.main.ID, searchHeadLostPath, "A "+searchHeadWord+" beside the "+searchHeadOldWord+".\n")
	r.write(t, r.main.ID, searchHeadLostPath, "Nothing to find here now.\n")
	r.write(t, r.main.ID, searchHeadDroppedPath, "The dropped "+searchHeadWord+".\n")
	if _, err := r.gm.DeleteFile(context.Background(), DeleteFileRequest{BranchID: r.main.ID, Path: searchHeadDroppedPath}); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	side, err := r.gm.CreateBranch(context.Background(), CreateBranchRequest{RepositoryID: r.main.RepositoryID, Name: searchHeadSideBranch})
	if err != nil {
		t.Fatalf("CreateBranch side: %v", err)
	}
	r.write(t, side.ID, searchHeadSidePath, "Only the side branch has this "+searchHeadWord+".\n")
}

func searchHeadMainPaths() string {
	return strings.Join([]string{searchHeadCopyPath, searchHeadDeepPath, searchHeadEditedPath}, " ")
}

func sortedPaths(results []BlobSearchResult) string {
	paths := make([]string, 0, len(results))
	for _, r := range results {
		paths = append(paths, r.Path)
	}
	sort.Strings(paths)
	return strings.Join(paths, " ")
}

func requireOneResultForEachHeadFile(t *testing.T, r searchHeadRepo) {
	t.Helper()
	got := r.search(t, "main", searchHeadWord, 0)
	if paths := sortedPaths(got); paths != searchHeadMainPaths() {
		t.Fatalf("search on main gives %d results\n got %s\nwant %s", len(got), paths, searchHeadMainPaths())
	}
	for _, hit := range got {
		blob, err := r.gm.ReadFile(context.Background(), r.main.ID, hit.Path)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", hit.Path, err)
		}
		if hit.ID != blob.ID || hit.Name != blob.Name || hit.Extension != blob.Extension {
			t.Fatalf("hit %+v is not the file read at its path (id %s)", hit, blob.ID)
		}
		if strings.Contains(hit.Snippet, "old version") {
			t.Fatalf("hit %+v shows the text of an older version", hit)
		}
	}
	side := sortedPaths(r.search(t, searchHeadSideBranch, searchHeadWord, 0))
	wantSide := strings.Join([]string{searchHeadCopyPath, searchHeadDeepPath, searchHeadEditedPath, searchHeadSidePath}, " ")
	if side != wantSide {
		t.Fatalf("search on side\n got %s\nwant %s", side, wantSide)
	}
	if old := r.search(t, "main", searchHeadOldWord, 0); len(old) != 0 {
		t.Fatalf("a word only an older version holds is not on the branch, got %+v", old)
	}
}

func requireLimitCountsHeadFiles(t *testing.T, r searchHeadRepo) {
	t.Helper()
	for limit := 1; limit <= 4; limit++ {
		got := r.search(t, "main", searchHeadWord, limit)
		distinct := map[string]bool{}
		for _, hit := range got {
			distinct[hit.Path] = true
			if !strings.Contains(searchHeadMainPaths(), hit.Path) {
				t.Fatalf("limit %d gives %s, which main does not hold with the word", limit, hit.Path)
			}
		}
		if want := min(limit, 3); len(got) != want || len(distinct) != want {
			t.Fatalf("limit %d gives %d results of %d files, want %d: %s", limit, len(got), len(distinct), want, sortedPaths(got))
		}
	}
}

func requireUnknownBranchRefused(t *testing.T, r searchHeadRepo) {
	t.Helper()
	_, err := r.gm.SearchBlobs(context.Background(), SearchBlobsRequest{Query: searchHeadWord, RepositoryName: r.repoName, BranchName: "nowhere"})
	if !errors.Is(err, ErrBranchNotFound) {
		t.Fatalf("search on a branch that is not there = %v, want ErrBranchNotFound", err)
	}
}

func newFolderSearchHeadRepo(t *testing.T) (searchHeadRepo, folderSearchRepo) {
	t.Helper()
	f := newFolderSearchRepo(t)
	r := searchHeadRepo{gm: f.rf, repoName: featureRepoName, main: f.main}
	r.buildVersions(t)
	return r, f
}

type wordInContentSearcher struct{ m *gitManager }

func (s wordInContentSearcher) Search(ctx context.Context, query string, limit int) ([]BlobSearchResult, error) {
	results := []BlobSearchResult{}
	err := s.m.db.WithContext(ctx).Table(s.m.tables.Blobs).
		Select("id", "path", "name", "extension", "substr(content, 1, 400) AS snippet", "1.0 AS score").
		Where("NOT deleted AND content LIKE ?", "%"+query+"%").
		Order("rowid").Limit(limit).Scan(&results).Error
	return results, err
}

func newSharedSearchHeadRepo(t *testing.T) (searchHeadRepo, *gitManager) {
	t.Helper()
	m := newTestManager(t)
	m.searcher = wordInContentSearcher{m: m}
	other := initSharedRepo(t, m, "another-repository")
	searchHeadRepo{gm: m, repoName: "another-repository", main: other}.write(t, other.ID, "elsewhere/"+searchHeadWord+".md", "Another "+searchHeadWord+".\n")
	r := searchHeadRepo{gm: m, repoName: "searched", main: initSharedRepo(t, m, "searched")}
	r.buildVersions(t)
	return r, m
}

func initSharedRepo(t *testing.T, m *gitManager, name string) models.Branch {
	t.Helper()
	ctx := context.Background()
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: name})
	if err != nil {
		t.Fatalf("InitRepo %s: %v", name, err)
	}
	branch, err := m.GetBranchByName(ctx, repo.ID, "main")
	if err != nil {
		t.Fatalf("GetBranchByName main of %s: %v", name, err)
	}
	return branch
}

func TestSearchHead_ARepositoryFolderNamesEachMatchingFileOfTheBranchOnce(t *testing.T) {
	r, _ := newFolderSearchHeadRepo(t)
	requireOneResultForEachHeadFile(t, r)
}

func TestSearchHead_ARepositoryFolderAppliesTheLimitToTheFilesOfTheBranch(t *testing.T) {
	r, _ := newFolderSearchHeadRepo(t)
	requireLimitCountsHeadFiles(t, r)
}

func TestSearchHead_ARepositoryFolderRefusesABranchThatIsNotThere(t *testing.T) {
	r, _ := newFolderSearchHeadRepo(t)
	requireUnknownBranchRefused(t, r)
}

func TestSearchHead_ARepositoryFolderAnswersForAPushedBranch(t *testing.T) {
	transportRequireGit(t)
	f := newFolderSearchRepo(t)
	srv := httptest.NewServer(f.rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	work := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	transportGit(t, work, "init", "-b", "pushed")
	transportGit(t, work, "remote", "add", "origin", srv.URL)
	transportCommit(t, work, searchHeadDeepPath, repeatedWordText(1), "first")
	transportCommit(t, work, searchHeadDeepPath, searchHeadSharedText, "second")
	transportCommit(t, work, searchHeadEditedPath, searchHeadSharedText+"newest\n", "third")
	transportGit(t, work, "push", "origin", "pushed")

	r := searchHeadRepo{gm: f.rf, repoName: featureRepoName}
	got := sortedPaths(r.search(t, "pushed", searchHeadWord, 0))
	if want := searchHeadDeepPath + " " + searchHeadEditedPath; got != want {
		t.Fatalf("search on a pushed branch\n got %s\nwant %s", got, want)
	}
}

func TestSearchHead_ARepositoryFolderAnswersTheSameAfterOlderRowsMoveAside(t *testing.T) {
	f := newHistoryFixture(t)
	r := searchHeadRepo{gm: f.rf, repoName: featureRepoName, main: f.main}
	r.buildVersions(t)
	fillWithRowsThatNeverMove(t, f, historyFillOverBytes)
	r.write(t, f.trigger.ID, "after.txt", "after\n")
	if len(f.historyFiles(t)) == 0 {
		t.Fatal("no older rows were moved, so this proves nothing")
	}
	requireOneResultForEachHeadFile(t, r)
	requireLimitCountsHeadFiles(t, r)
}

func TestSearchHead_ASearchOfABranchThatFailsNamesNothingOfHowTheRepositoryIsStored(t *testing.T) {
	r, f := newFolderSearchHeadRepo(t)
	if err := os.Remove(ObjectsFilePath(f.dir, firstObjectsFileNumber)); err != nil {
		t.Fatal(err)
	}
	_, err := r.gm.SearchBlobs(context.Background(), SearchBlobsRequest{Query: searchHeadWord, RepositoryName: r.repoName, BranchName: "main"})
	if !errors.Is(err, ErrFileSearchFailed) || !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("a search that cannot read the stored text = %v", err)
	}
	for _, word := range folderSearchTestHiddenWords {
		if strings.Contains(strings.ToLower(err.Error()), word) {
			t.Fatalf("the message %q names %q (hub decision D-35)", err.Error(), word)
		}
	}
}

func TestSearchHead_ARepositoryFolderWithoutABranchNamesEachPathOnceAndStillReadsOlderVersions(t *testing.T) {
	r, _ := newFolderSearchHeadRepo(t)
	got := r.search(t, "", searchHeadWord, 0)
	want := strings.Join([]string{searchHeadCopyPath, searchHeadDeepPath, searchHeadDroppedPath, searchHeadEditedPath, searchHeadLostPath, searchHeadSidePath}, " ")
	if paths := sortedPaths(got); paths != want {
		t.Fatalf("search without a branch gives %d results\n got %s\nwant %s", len(got), paths, want)
	}
	if old := sortedPaths(r.search(t, "", searchHeadOldWord, 0)); old != searchHeadLostPath {
		t.Fatalf("a word of an older version is still found without a branch, got %q", old)
	}
}

func TestSearchHead_ARepositoryFolderWithoutABranchAppliesTheLimitAfterRepeatsAreRemoved(t *testing.T) {
	r, _ := newFolderSearchHeadRepo(t)
	for limit := 1; limit <= 7; limit++ {
		got := r.search(t, "", searchHeadWord, limit)
		distinct := map[string]bool{}
		for _, hit := range got {
			distinct[hit.Path] = true
		}
		if want := min(limit, 6); len(got) != want || len(distinct) != want {
			t.Fatalf("limit %d gives %d results of %d files, want %d: %s", limit, len(got), len(distinct), want, sortedPaths(got))
		}
	}
}

func TestSearchHead_ASharedDatabaseNamesEachMatchingFileOfTheBranchOnce(t *testing.T) {
	r, _ := newSharedSearchHeadRepo(t)
	requireOneResultForEachHeadFile(t, r)
}

func TestSearchHead_ASharedDatabaseAppliesTheLimitToTheFilesOfTheBranch(t *testing.T) {
	r, _ := newSharedSearchHeadRepo(t)
	requireLimitCountsHeadFiles(t, r)
}

func TestSearchHead_ASharedDatabaseRefusesABranchThatIsNotThere(t *testing.T) {
	r, _ := newSharedSearchHeadRepo(t)
	requireUnknownBranchRefused(t, r)
}
