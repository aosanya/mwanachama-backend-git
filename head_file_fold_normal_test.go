package mwanachamagit

import (
	"reflect"
	"slices"
	"testing"
)

const (
	composedEAcute     = "é"
	decomposedEAcute   = "é"
	decomposedCapitalE = "É"
	composedVietnamese = "ệ"
	dotThenHat         = "ệ"
	hatThenDot         = "ệ"
	composedTonos      = "ό"
	decomposedTonos    = "ό"
)

var normalFolderFiles = []string{
	"Ét" + composedEAcute + "/composed.md",
	decomposedCapitalE + "t" + decomposedEAcute + "/decomposed.md",
	"caf" + composedEAcute + "/one.md",
	"Caf" + decomposedEAcute + "/two.md",
	"vi" + composedVietnamese + "t/a.md",
	"vi" + dotThenHat + "t/b.md",
	"VI" + hatThenDot + "T/c.md",
	"α" + composedTonos + "/g1.md",
	"α" + decomposedTonos + "/g2.md",
	"plain/a.md",
}

func normalFolderRepo(t *testing.T) (*RepoFile, string) {
	t.Helper()
	rf, _, main := newFeatureRepo(t)
	var files []featureFile
	for _, path := range normalFolderFiles {
		files = append(files, featureFile{Path: path, Content: path + "\n"})
	}
	writeFeatureFiles(t, rf, main.ID, files)
	return rf, main.ID
}

func orderedPaths(paths ...string) []string {
	slices.Sort(paths)
	return paths
}

var normalFolderCases = []struct {
	name    string
	folders []string
	want    []string
}{
	{"single letters find the two characters spelling", []string{"ét" + composedEAcute + "/"},
		orderedPaths("Ét"+composedEAcute+"/composed.md", decomposedCapitalE+"t"+decomposedEAcute+"/decomposed.md")},
	{"two characters find the single letters spelling", []string{"e" + "́" + "t" + decomposedEAcute + "/"},
		orderedPaths("Ét"+composedEAcute+"/composed.md", decomposedCapitalE+"t"+decomposedEAcute+"/decomposed.md")},
	{"capitals written with two characters", []string{decomposedCapitalE + "T" + decomposedCapitalE + "/"},
		orderedPaths("Ét"+composedEAcute+"/composed.md", decomposedCapitalE+"t"+decomposedEAcute+"/decomposed.md")},
	{"a small letter and a capital with two characters", []string{"caf" + decomposedEAcute + "/"},
		orderedPaths("caf"+composedEAcute+"/one.md", "Caf"+decomposedEAcute+"/two.md")},
	{"capitals with single letters", []string{"CAFÉ/"},
		orderedPaths("caf"+composedEAcute+"/one.md", "Caf"+decomposedEAcute+"/two.md")},
	{"two marks in either order and the single letter", []string{"vi" + composedVietnamese + "t/"},
		orderedPaths("vi"+composedVietnamese+"t/a.md", "vi"+dotThenHat+"t/b.md", "VI"+hatThenDot+"T/c.md")},
	{"two marks searched in the other order", []string{"vi" + hatThenDot + "t/"},
		orderedPaths("vi"+composedVietnamese+"t/a.md", "vi"+dotThenHat+"t/b.md", "VI"+hatThenDot+"T/c.md")},
	{"greek with a mark written as two characters", []string{"Α" + decomposedTonos + "/"},
		orderedPaths("α"+composedTonos+"/g1.md", "α"+decomposedTonos+"/g2.md")},
	{"greek with a single letter", []string{"α" + composedTonos + "/"},
		orderedPaths("α"+composedTonos+"/g1.md", "α"+decomposedTonos+"/g2.md")},
	{"an accent that no file has", []string{"cafe/"}, []string{}},
}

func TestHeadFileNormal_AFolderSearchTreatsAnAccentWrittenAsTwoCharactersLikeTheSingleLetter(t *testing.T) {
	rf, main := normalFolderRepo(t)
	requireIndexed(t, rf, main, "before the search")
	for _, c := range normalFolderCases {
		got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: c.folders})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: folders %q = %q, want %q", c.name, c.folders, got, c.want)
		}
	}
}

func TestHeadFileNormal_ABranchWithoutAFreshListAnswersTheSameFromTheTrees(t *testing.T) {
	rf, main := normalFolderRepo(t)
	m := transportManager(t, rf)
	requireIndexed(t, rf, main, "before the search")
	if err := m.db.Exec("UPDATE head_file_branch SET head_commit_id = 'stale'").Error; err != nil {
		t.Fatalf("make the list stale: %v", err)
	}
	for _, c := range normalFolderCases {
		got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: c.folders})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: folders %q = %q from the trees, want %q", c.name, c.folders, got, c.want)
		}
	}
}

func TestHeadFileNormal_TheTwoSpellingsOfOneFolderAreTwoFilesAndBothListed(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, []featureFile{
		{Path: "caf" + composedEAcute + "/menu.md", Content: "single letter\n"},
		{Path: "caf" + decomposedEAcute + "/menu.md", Content: "two characters\n"},
	})
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main.ID, Folders: []string{"CAF" + decomposedCapitalE + "/"}})
	want := orderedPaths("caf"+composedEAcute+"/menu.md", "caf"+decomposedEAcute+"/menu.md")
	if len(got) != 2 {
		t.Errorf("folder CAFE+accent = %q, want both spellings %q", got, want)
	}
	if rows := graphPaths(t, rf, QueryGraphRequest{BranchID: main.ID}); !reflect.DeepEqual(rows, want) {
		t.Errorf("all files = %q, want the two spellings kept apart %q", rows, want)
	}
}

func makeTheListsFromTheEarlierFolding(t *testing.T, m *gitManager) {
	t.Helper()
	for _, statement := range []string{"UPDATE head_file_branch SET fold_ready = 1", "UPDATE head_file_fold SET folded = lower(path)"} {
		if err := m.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func TestHeadFileNormal_AListFromTheEarlierFoldingAnswersFromTheTreesAndIsRebuiltByTheNextQuery(t *testing.T) {
	rf, main := normalFolderRepo(t)
	m := transportManager(t, rf)
	makeTheListsFromTheEarlierFolding(t, m)
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"caf" + decomposedEAcute + "/"}})
	if want := orderedPaths("caf"+composedEAcute+"/one.md", "Caf"+decomposedEAcute+"/two.md"); !reflect.DeepEqual(got, want) {
		t.Errorf("folder caf+accent on a list of the earlier folding = %q, want %q", got, want)
	}
	requireIndexed(t, rf, main, "after the search on a list of the earlier folding")
}

func TestHeadFileNormal_AHeadMoveOnAListFromTheEarlierFoldingRebuildsIt(t *testing.T) {
	rf, main := normalFolderRepo(t)
	m := transportManager(t, rf)
	makeTheListsFromTheEarlierFolding(t, m)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "Nu" + decomposedEAcute + "e/new.md", Content: "new\n"}})
	requireIndexed(t, rf, main, "after a write on a list of the earlier folding")
	got := graphPaths(t, rf, QueryGraphRequest{BranchID: main, Folders: []string{"nu" + composedEAcute + "e/"}})
	if want := []string{"Nu" + decomposedEAcute + "e/new.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("folder nu+accent = %q, want %q", got, want)
	}
}
