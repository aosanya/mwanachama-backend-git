package mwanachamagit

import (
	"reflect"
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
	{"two folders in two languages", []string{"москва/", "été/"}, []string{"МОСКВА/a.md", "Москва/c.md", "Été/menu.md", "москва/b.md"}},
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
	want := []string{"МОСКВА/a.md", "Été/menu.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders and file types = %v, want %v", got, want)
	}
}
