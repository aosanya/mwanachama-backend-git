//go:build integration

package mwanachamagit

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/aosanya/mwanachama-backend-shared/postgres"
)

const (
	neighbourWord    = "neighbour"
	neighbourOwnPath = "elsewhere/other.md"
)

type postgresTwoRepos struct {
	m         *gitManager
	searched  searchHeadRepo
	neighbour searchHeadRepo
}

func newPostgresSearchingManager(t *testing.T) *gitManager {
	t.Helper()
	m, s := newPostgresGitManager(t, nil)
	searcher, err := NewPostgresBlobSearcher(m.db, s)
	if err != nil {
		t.Fatalf("NewPostgresBlobSearcher: %v", err)
	}
	m.searcher = searcher
	return m
}

func newPostgresTwoRepos(t *testing.T) postgresTwoRepos {
	t.Helper()
	m := newPostgresSearchingManager(t)
	otherName := uniqueRepoName(t, "another")
	neighbour := searchHeadRepo{gm: m, repoName: otherName, main: initSharedRepo(t, m, otherName)}
	for _, version := range []string{"first", "second", "third"} {
		text := strings.Repeat(searchHeadWord+" ", 30) + neighbourWord + " " + version + "\n"
		neighbour.write(t, neighbour.main.ID, searchHeadEditedPath, text)
		neighbour.write(t, neighbour.main.ID, neighbourOwnPath, text)
	}
	name := uniqueRepoName(t, "searched")
	searched := searchHeadRepo{gm: m, repoName: name, main: initSharedRepo(t, m, name)}
	searched.buildVersions(t)
	return postgresTwoRepos{m: m, searched: searched, neighbour: neighbour}
}

func searchedEveryPath() []string {
	return []string{searchHeadCopyPath, searchHeadDeepPath, searchHeadDroppedPath, searchHeadEditedPath, searchHeadLostPath, searchHeadSidePath}
}

func TestSearchRepository_PostgresWithoutABranchListsOnlyTheFilesOfTheNamedRepositoryEachOnce(t *testing.T) {
	f := newPostgresTwoRepos(t)

	got := f.searched.search(t, "", searchHeadWord, 0)
	if want, paths := strings.Join(searchedEveryPath(), " "), sortedPaths(got); paths != want {
		t.Errorf("search without a branch gives %d results\n got %s\nwant %s", len(got), paths, want)
	}
	for _, hit := range got {
		if strings.Contains(hit.Snippet, neighbourWord) {
			t.Errorf("%s shows the text of another repository: %q", hit.Path, hit.Snippet)
		}
	}

	other := f.neighbour.search(t, "", searchHeadWord, 0)
	if want, paths := searchHeadEditedPath+" "+neighbourOwnPath, sortedPaths(other); paths != want {
		t.Errorf("search of the other repository gives %d results\n got %s\nwant %s", len(other), paths, want)
	}
}

func TestSearchRepository_PostgresWithoutABranchStillReadsOlderVersionsOfTheNamedRepositoryOnly(t *testing.T) {
	f := newPostgresTwoRepos(t)

	if old := sortedPaths(f.searched.search(t, "", searchHeadOldWord, 0)); old != searchHeadLostPath {
		t.Errorf("a word of an older version is found without a branch, got %q", old)
	}
	if foreign := f.searched.search(t, "", neighbourWord, 0); len(foreign) != 0 {
		t.Errorf("a word only another repository holds gives %d results: %s", len(foreign), sortedPaths(foreign))
	}
}

func TestSearchRepository_PostgresWithoutABranchAppliesTheLimitToTheFilesOfTheNamedRepository(t *testing.T) {
	f := newPostgresTwoRepos(t)
	all := strings.Join(searchedEveryPath(), " ")

	for limit := 1; limit <= 7; limit++ {
		got := f.searched.search(t, "", searchHeadWord, limit)
		distinct := map[string]bool{}
		for _, hit := range got {
			distinct[hit.Path] = true
			if !strings.Contains(all, hit.Path) {
				t.Errorf("limit %d gives %s, which the repository does not hold", limit, hit.Path)
			}
		}
		if want := min(limit, 6); len(got) != want || len(distinct) != want {
			t.Errorf("limit %d gives %d results of %d files, want %d: %s", limit, len(got), len(distinct), want, sortedPaths(got))
		}
	}
}

func TestSearchRepository_PostgresWithoutABranchRefusesARepositoryThatIsNotThere(t *testing.T) {
	f := newPostgresTwoRepos(t)

	for _, name := range []string{"nowhere", ""} {
		got, err := f.m.SearchBlobs(context.Background(), SearchBlobsRequest{Query: searchHeadWord, RepositoryName: name})
		if !errors.Is(err, ErrRepoNotInitialised) {
			t.Errorf("search of repository %q = %d results, %v; want ErrRepoNotInitialised", name, len(got), err)
		}
	}
}

func (f postgresTwoRepos) forgetWhichRepositoryWroteTheCommits(t *testing.T) {
	t.Helper()
	err := f.m.db.Table(f.m.tables.Commits).Where("repository_id = ?", f.searched.main.RepositoryID).
		Update("repository_id", "").Error
	if err != nil {
		t.Fatalf("clear repository of commits: %v", err)
	}
}

func TestSearchRepository_PostgresFindsCommitsThatCarryNoRepositoryThroughItsBranchesAndTags(t *testing.T) {
	f := newPostgresTwoRepos(t)
	ctx := context.Background()
	side, err := f.m.GetBranchByName(ctx, f.searched.main.RepositoryID, searchHeadSideBranch)
	if err != nil {
		t.Fatalf("GetBranchByName side: %v", err)
	}
	f.forgetWhichRepositoryWroteTheCommits(t)
	want := strings.Join(searchedEveryPath(), " ")

	if got := sortedPaths(f.searched.search(t, "", searchHeadWord, 0)); got != want {
		t.Errorf("search through the branches\n got %s\nwant %s", got, want)
	}
	if _, err := f.m.CreateTag(ctx, CreateTagRequest{RepositoryID: side.RepositoryID, Name: "kept", CommitID: side.HeadCommitID}); err != nil {
		t.Fatalf("CreateTag: %v", err)
	}
	if err := f.m.db.Table(f.m.tables.Branches).Where("id = ?", side.ID).Delete(nil).Error; err != nil {
		t.Fatalf("remove the side branch: %v", err)
	}
	if got := sortedPaths(f.searched.search(t, "", searchHeadWord, 0)); got != want {
		t.Errorf("search through the tag\n got %s\nwant %s", got, want)
	}
}

type mostRankedRows struct {
	logger.Interface
	most *int64
}

func (r mostRankedRows) LogMode(logger.LogLevel) logger.Interface { return r }

func (r mostRankedRows) Trace(_ context.Context, _ time.Time, statement func() (string, int64), _ error) {
	if sql, rows := statement(); strings.Contains(sql, "ts_rank") {
		*r.most = max(*r.most, rows)
	}
}

func TestSearchRepository_PostgresRanksOnlyTheFilesOfTheBranch(t *testing.T) {
	f := newPostgresTwoRepos(t)
	var most int64
	f.m.searcher.(*PostgresBlobSearcher).db = f.m.db.Session(&gorm.Session{Logger: mostRankedRows{Interface: logger.Discard, most: &most}})

	got := f.searched.search(t, "main", searchHeadWord, 0)

	if paths := sortedPaths(got); paths != searchHeadMainPaths() {
		t.Fatalf("search on main\n got %s\nwant %s", paths, searchHeadMainPaths())
	}
	if most == 0 || most > int64(len(got)) {
		t.Errorf("a ranked statement handed back %d rows for a branch with %d matching files", most, len(got))
	}
}

func TestSearchRepository_PostgresASearchThatFailsNamesNothingOfHowTheRepositoryIsStored(t *testing.T) {
	f := newPostgresTwoRepos(t)
	f.m.searcher.(*PostgresBlobSearcher).db = closedPostgresDB(t)

	for _, branch := range []string{"", "main"} {
		_, err := f.m.SearchBlobs(context.Background(), SearchBlobsRequest{Query: searchHeadWord, RepositoryName: f.searched.repoName, BranchName: branch})
		if !errors.Is(err, ErrFileSearchFailed) {
			t.Errorf("a search on branch %q that cannot run = %v, want ErrFileSearchFailed", branch, err)
			continue
		}
		message := strings.ToLower(err.Error())
		for _, word := range append([]string{"postgres", "sql", f.m.tables.Blobs}, folderSearchTestHiddenWords...) {
			if strings.Contains(message, word) {
				t.Errorf("the message %q names %q", err.Error(), word)
			}
		}
	}
}

func closedPostgresDB(t *testing.T) *gorm.DB {
	t.Helper()
	sqlDB, err := postgres.Open(context.Background(), postgres.Config{DSN: os.Getenv("POSTGRES_URL")})
	if err != nil {
		t.Fatalf("postgres.Open: %v", err)
	}
	db, err := gorm.Open(gormpostgres.New(gormpostgres.Config{Conn: sqlDB}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return db
}
