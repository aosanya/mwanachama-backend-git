package mwanachamagit

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

var foldedFolderFiles = []string{
	"Été/menu.md", "été-old/menu.md", "Ètes/menu.md",
	"ΟΔΌΣ/a.md", "οδός/b.md", "Οδός/c.md",
	"МОСКВА/a.md", "москва/b.md", "Москва/c.md",
	"Straße/a.md", "STRASSE/b.md", "strasse/c.md",
	"Ünal/a.md", "ünal/b.md",
	"İstanbul/a.md",
	"plain/a.md",
}

func foldedFolderRepo(t *testing.T) (*RepoFile, string) {
	t.Helper()
	rf, _, main := newFeatureRepo(t)
	var files []featureFile
	for _, path := range foldedFolderFiles {
		files = append(files, featureFile{Path: path, Content: path + "\n"})
	}
	writeFeatureFiles(t, rf, main.ID, files)
	return rf, main.ID
}

var foldedFolderCases = []struct {
	name    string
	folders []string
	want    []string
}{
	{"accented small letter finds the capital", []string{"été/"}, []string{"Été/menu.md"}},
	{"accented capital finds the small letter", []string{"ÉTÉ-OLD/"}, []string{"été-old/menu.md"}},
	{"accented prefix without a slash", []string{"été"}, []string{"Été/menu.md", "été-old/menu.md"}},
	{"greek capitals and final sigma", []string{"οδόσ/"}, []string{"ΟΔΌΣ/a.md", "Οδός/c.md", "οδός/b.md"}},
	{"greek small letters find capitals", []string{"ΟΔΌς/"}, []string{"ΟΔΌΣ/a.md", "Οδός/c.md", "οδός/b.md"}},
	{"cyrillic capitals", []string{"москва/"}, []string{"МОСКВА/a.md", "Москва/c.md", "москва/b.md"}},
	{"cyrillic small letters find capitals", []string{"МОСКВА/"}, []string{"МОСКВА/a.md", "Москва/c.md", "москва/b.md"}},
	{"sharp s matches double s", []string{"strasse/"}, []string{"STRASSE/b.md", "Straße/a.md", "strasse/c.md"}},
	{"double s capitals match sharp s", []string{"STRASSE/"}, []string{"STRASSE/b.md", "Straße/a.md", "strasse/c.md"}},
	{"sharp s in the search", []string{"straße/"}, []string{"STRASSE/b.md", "Straße/a.md", "strasse/c.md"}},
	{"a capital with a diaeresis", []string{"ÜNAL/"}, []string{"Ünal/a.md", "ünal/b.md"}},
	{"two spellings of one folder are both listed", []string{"ünal/"}, []string{"Ünal/a.md", "ünal/b.md"}},
	{"two folders in two languages", []string{"москва/", "été/"}, []string{"Été/menu.md", "МОСКВА/a.md", "Москва/c.md", "москва/b.md"}},
	{"nothing", []string{"été/x"}, []string{}},
}

func TestHeadFileFold_AFolderSearchIgnoresCapitalsInEveryLanguage(t *testing.T) {
	rf, main := foldedFolderRepo(t)
	requireIndexed(t, rf, main, "before the search")
	for _, c := range foldedFolderCases {
		got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: c.folders})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: folders %v = %v, want %v", c.name, c.folders, got, c.want)
		}
	}
}

func TestHeadFileFold_ABranchWithoutAFreshListAnswersTheSameFromTheTrees(t *testing.T) {
	rf, main := foldedFolderRepo(t)
	m := transportManager(t, rf)
	requireIndexed(t, rf, main, "before the search")
	if err := m.db.Exec("UPDATE head_file_branch SET head_commit_id = 'stale'").Error; err != nil {
		t.Fatalf("make the list stale: %v", err)
	}
	for _, c := range foldedFolderCases {
		got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: c.folders})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: folders %v = %v from the trees, want %v", c.name, c.folders, got, c.want)
		}
	}
}

func TestHeadFileFold_TwoFilesThatDifferOnlyInCapitalsAreBothListed(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, []featureFile{
		{Path: "Été/Menu.md", Content: "capital\n"},
		{Path: "été/menu.md", Content: "small\n"},
		{Path: "ÉTÉ/MENU.MD", Content: "all capitals\n"},
		{Path: "other/menu.md", Content: "other\n"},
	})
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main.ID, Folders: []string{"Été/menu.md"}})
	want := []string{"ÉTÉ/MENU.MD", "Été/Menu.md", "été/menu.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folder Été/menu.md = %v, want the three spellings %v", got, want)
	}
	requireIndexed(t, rf, main.ID, "after writing the three spellings")
}

func TestHeadFileFold_AFolderAndAFileTypeTogetherIgnoreCapitalsInTheFolder(t *testing.T) {
	rf, main := foldedFolderRepo(t)
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"москва/", "ÉTÉ/"}, FileTypes: []string{"a.md", "menu.md"}})
	want := []string{"Été/menu.md", "МОСКВА/a.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders and file types = %v, want %v", got, want)
	}
}

func makeTheListsOlder(t *testing.T, m *gitManager) {
	t.Helper()
	for _, statement := range []string{
		"DROP TABLE head_file_fold",
		"ALTER TABLE head_file_branch DROP COLUMN fold_ready",
		"CREATE INDEX head_file_folded ON head_file (branch_key, lower(path))",
	} {
		if err := m.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	sqlDB, err := m.db.DB()
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if err := createHeadFileTables(sqlDB); err != nil {
		t.Fatalf("open an older repository: %v", err)
	}
}

func TestHeadFileFold_AnOlderListIsUpgradedWhenTheRepositoryOpensAndIsRebuiltByTheNextSearch(t *testing.T) {
	rf, main := foldedFolderRepo(t)
	m := transportManager(t, rf)
	requireIndexed(t, rf, main, "before the upgrade")
	makeTheListsOlder(t, m)

	var indexes []string
	if err := m.db.Raw("SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'head_file_folded'").Scan(&indexes).Error; err != nil || len(indexes) != 0 {
		t.Fatalf("indexes on lower() after opening = %v (%v), want none", indexes, err)
	}
	var ready int
	if err := m.db.Raw("SELECT fold_ready FROM head_file_branch").Scan(&ready).Error; err != nil || ready != 0 {
		t.Fatalf("fold_ready of an older list = %d (%v), want 0", ready, err)
	}
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"москва/"}})
	if want := []string{"МОСКВА/a.md", "Москва/c.md", "москва/b.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("folder москва/ on an older list = %v, want %v", got, want)
	}
	requireIndexed(t, rf, main, "after the search on an older list")
}

func TestHeadFileFold_AHeadMoveOnAnOlderListRebuildsIt(t *testing.T) {
	rf, main := foldedFolderRepo(t)
	m := transportManager(t, rf)
	makeTheListsOlder(t, m)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "Ärger/new.md", Content: "new\n"}})
	requireIndexed(t, rf, main, "after a write on an older list")
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"ärger/"}})
	if want := []string{"Ärger/new.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("folder ärger/ = %v, want %v", got, want)
	}
}

func TestHeadFileFold_TheFoldedRowsFollowEveryWriteDeleteAndBranch(t *testing.T) {
	rf, repo, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "Été/a.md", Content: "a\n"}, {Path: "ΟΔΌΣ/b.md", Content: "b\n"}})
	requireIndexed(t, rf, main.ID, "after the first write")
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	requireIndexed(t, rf, topic.ID, "after creating topic")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "Été/c.md", Content: "c\n"}, {Path: "ΟΔΌΣ/b.md", Content: "changed\n"}})
	headFileDelete(t, rf, topic.ID, "Été/a.md")
	requireIndexed(t, rf, topic.ID, "after writes and a delete on topic")
	requireIndexed(t, rf, main.ID, "main while topic moves")
	headFileMerge(t, rf, topic.ID)
	requireIndexed(t, rf, main.ID, "after merging topic")
	if err := rf.DeleteBranch(context.Background(), topic.ID); err != nil {
		t.Fatalf("DeleteBranch: %v", err)
	}
	requireDropped(t, rf, topic.ID, "after deleting topic")
}

func TestHeadFileFold_AFolderSearchIsARangeOnTheFoldedRows(t *testing.T) {
	rf, main := foldedFolderRepo(t)
	m := transportManager(t, rf)
	requireIndexed(t, rf, main, "before the plan")
	query := "EXPLAIN QUERY PLAN SELECT path FROM head_file_fold WHERE branch_key = 1 AND folded >= 'été/' AND folded < 'été0'"
	var raw []struct{ Detail string }
	if err := m.db.Raw(query).Scan(&raw).Error; err != nil {
		t.Fatalf("plan: %v", err)
	}
	var details []string
	for _, r := range raw {
		details = append(details, r.Detail)
	}
	if plan := strings.Join(details, " | "); strings.Contains(plan, "SCAN") || !strings.Contains(plan, "SEARCH") {
		t.Errorf("plan = %q, want a SEARCH on the primary key", plan)
	}
}
