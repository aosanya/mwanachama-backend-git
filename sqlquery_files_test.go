package mwanachamagit

import (
	"sort"
	"strings"
	"testing"
)

func TestSQLQuery_FolderListingAtOneFourAndNineFoldersDeepAgreesWithListDirectoryAndAClone(t *testing.T) {
	r := newSQLQueryRepo(t)
	s := r.mainSource(t)

	for _, dir := range sqlQueryFolders() {
		requireFolderListingAgrees(t, s, dir)
	}
}

func TestSQLQuery_RecursiveListingAtOneFourAndNineFoldersDeepAgreesWithListDirectoryAndAClone(t *testing.T) {
	r := newSQLQueryRepo(t)
	s := r.mainSource(t)

	for _, dir := range sqlQueryFolders() {
		requireRecursiveListingAgrees(t, s, dir)
	}
}

func TestSQLQuery_RecursiveListingOfTheRootNamesEveryFileAtEveryDepth(t *testing.T) {
	r := newSQLQueryRepo(t)
	s := r.mainSource(t)

	got := sqlQueryPaths(sqlQueryRun(t, s, sqlRecursiveListing, ""))
	var want []string
	for _, f := range sqlQueryFiles() {
		want = append(want, f.Path)
	}
	requireSQLQueryPaths(t, "files of the root", got, sortedStrings(want))
}

func TestSQLQuery_APushedBranchAgreesWithListDirectoryAndItsClone(t *testing.T) {
	r := newSQLQueryRepo(t)
	s := r.pushedSource(t)

	for _, dir := range append(sqlQueryFolders(), sqlQueryPushedFolders()...) {
		requireFolderListingAgrees(t, s, dir)
		requireRecursiveListingAgrees(t, s, dir)
	}
}

func TestSQLQuery_ABranchSeesOnlyItsOwnFiles(t *testing.T) {
	r := newSQLQueryRepo(t)
	pushed := r.pushedSource(t)
	main := sqlQuerySource{rf: r.rf, branchID: r.main.ID, checkout: r.cloneInto(t)}

	if got := sqlQueryRun(t, main, sqlRecursiveListing, "p1"); len(got) != 0 {
		t.Errorf("main lists %v under p1, want nothing", got)
	}
	onMain := sqlQueryShaOf(t, sqlQueryRun(t, main, sqlRecursiveListing, "d1/d2/d3/d4"), "f4.txt")
	onPushed := sqlQueryShaOf(t, sqlQueryRun(t, pushed, sqlRecursiveListing, "d1/d2/d3/d4"), "f4.txt")
	if onMain == onPushed {
		t.Errorf("f4.txt has SHA %s on main and on pushed, want two different SHAs", onMain)
	}
}

func TestSQLQuery_AMissingFolderAndAFilePathListNothingWhereListDirectoryRefuses(t *testing.T) {
	r := newSQLQueryRepo(t)
	s := r.mainSource(t)

	for _, dir := range []string{"nope", "d1/nope", "d1/nope/d3", "d1/d2/d3/d4/f4.txt", "top.txt", "d1/d2/d3/d4/d5/d6/d7/d8/d9/nope"} {
		requireNothingListed(t, s, dir)
	}
}

func TestSQLQuery_AFolderNamedLikeAFileAndTheFileBothListOnce(t *testing.T) {
	r := newSQLQueryRepo(t)
	s := r.mainSource(t)

	rows := sqlQueryRun(t, s, sqlFolderListing, "")
	var names []string
	for _, row := range rows {
		names = append(names, row.Path+":"+row.Mode)
	}
	want := "d1:040000,d1.txt:100644,top.txt:100644"
	if got := strings.Join(names, ","); got != want {
		t.Errorf("root listing = %s, want %s", got, want)
	}
}

func sortedStrings(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func sqlQueryShaOf(t *testing.T, rows []sqlQueryRow, path string) string {
	t.Helper()
	for _, r := range rows {
		if r.Path == path {
			return r.SHA
		}
	}
	t.Fatalf("no row for %s in %v", path, rows)
	return ""
}
