package mwanachamagit

import (
	"context"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

const headFileDeepPath = "a/b/c/d/e/f/g/h/i/deep file é.txt"

var headFileSeed = []featureFile{
	{Path: "README.md", Content: "# widgets\n"},
	{Path: headFileDeepPath, Content: "nine folders down\n"},
	{Path: "docs/guide.md", Content: "read me first\n"},
}

func headFileDelete(t *testing.T, rf *RepoFile, branchID, path string) {
	t.Helper()
	if _, err := rf.DeleteFile(context.Background(), DeleteFileRequest{BranchID: branchID, Path: path}); err != nil {
		t.Fatalf("DeleteFile %s: %v", path, err)
	}
}

func headFileMerge(t *testing.T, rf *RepoFile, branchID string) {
	t.Helper()
	if _, err := rf.MergeBranch(context.Background(), branchID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
}

func TestHeadFile_AWriteAndADeleteLeaveTheRowsEqualToTheFilesAtTheHead(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	for _, f := range headFileSeed {
		writeFeatureFiles(t, rf, main.ID, []featureFile{f})
		requireIndexed(t, rf, main.ID, "after writing "+f.Path)
	}
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "docs/guide.md", Content: "changed\n"}})
	requireIndexed(t, rf, main.ID, "after overwriting docs/guide.md")
	headFileDelete(t, rf, main.ID, headFileDeepPath)
	requireIndexed(t, rf, main.ID, "after deleting the deep file")
	headFileDelete(t, rf, main.ID, "README.md")
	requireIndexed(t, rf, main.ID, "after deleting README.md")
	requireNoHeadFileOrphans(t, transportManager(t, rf), "after the writes")
}

func TestHeadFile_ANewBranchHasTheRowsOfItsSourceAndThenItsOwn(t *testing.T) {
	rf, repo, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	requireIndexed(t, rf, topic.ID, "after creating topic")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "topic only.md", Content: "topic\n"}})
	headFileDelete(t, rf, topic.ID, "README.md")
	requireIndexed(t, rf, topic.ID, "after writing on topic")
	requireIndexed(t, rf, main.ID, "main after writing on topic")
}

func TestHeadFile_AFastForwardMergeMovesTheDefaultRowsAndDropsTheMergedBranch(t *testing.T) {
	rf, repo, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "src/app é.go", Content: "package app\n"}})
	requireIndexed(t, rf, topic.ID, "before the merge")
	headFileMerge(t, rf, topic.ID)
	requireIndexed(t, rf, main.ID, "after the fast-forward merge")
	requireDropped(t, rf, topic.ID, "after the fast-forward merge")
}

func TestHeadFile_AMergeOfTwoChangedSidesMovesTheDefaultRowsAndDropsTheMergedBranch(t *testing.T) {
	rf, repo, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "src/app.go", Content: "package app\n"}})
	headFileDelete(t, rf, topic.ID, headFileDeepPath)
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "docs/guide.md", Content: "changed on main\n"}})
	requireIndexed(t, rf, topic.ID, "before the merge")
	headFileMerge(t, rf, topic.ID)
	requireIndexed(t, rf, main.ID, "after the merge")
	requireDropped(t, rf, topic.ID, "after the merge")
}

func TestHeadFile_ADeletedBranchAndADeletedRepositoryHaveNoRows(t *testing.T) {
	rf, repo, main := newFeatureRepo(t)
	ctx := context.Background()
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "topic.md", Content: "topic\n"}})
	requireIndexed(t, rf, topic.ID, "before the delete")
	if err := rf.DeleteBranch(ctx, topic.ID); err != nil {
		t.Fatalf("DeleteBranch: %v", err)
	}
	requireDropped(t, rf, topic.ID, "after DeleteBranch")
	requireIndexed(t, rf, main.ID, "main after DeleteBranch")
	if err := rf.DeleteRepo(ctx, repo.ID); err != nil {
		t.Fatalf("DeleteRepo: %v", err)
	}
	m := transportManager(t, rf)
	for _, table := range []string{"head_file", "head_file_branch"} {
		var rows int
		if err := m.db.Raw("SELECT count(*) FROM " + table).Scan(&rows).Error; err != nil {
			t.Fatalf("after DeleteRepo: count %s: %v", table, err)
		}
		if rows != 0 {
			t.Errorf("after DeleteRepo: %s holds %d rows, want 0", table, rows)
		}
	}
}

func TestHeadFile_ARebasedBranchHasTheRowsOfItsNewHead(t *testing.T) {
	rf, repo, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "topic.md", Content: "topic\n"}})
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "docs/new on main.md", Content: "main\n"}})
	requireIndexed(t, rf, topic.ID, "before the rebase")
	if _, err := rf.RebaseBranch(context.Background(), RebaseBranchRequest{BranchID: topic.ID}); err != nil {
		t.Fatalf("RebaseBranch: %v", err)
	}
	requireIndexed(t, rf, topic.ID, "after the rebase")
	requireIndexed(t, rf, main.ID, "main after the rebase")
}

func clonedFiles(t *testing.T, work, ref string) []indexedFile {
	t.Helper()
	files := []indexedFile{}
	for _, line := range strings.Split(transportGit(t, work, "ls-tree", "-r", "-z", "--full-tree", ref), "\x00") {
		meta, path, found := strings.Cut(line, "\t")
		if !found {
			continue
		}
		fields := strings.Fields(meta)
		files = append(files, indexedFile{Path: path, SHA: fields[2]})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

func requirePushedIndex(t *testing.T, s fileGitServer, work, branch, branchID, when string) {
	t.Helper()
	pushed := clonedFiles(t, work, branch)
	walked := walkedFiles(t, transportManager(t, s.rf), mergeReload(t, s.rf, branchID).HeadCommitID)
	if !reflect.DeepEqual(walked, pushed) {
		t.Fatalf("%s: the hub head holds %v, the git client pushed %v", when, walked, pushed)
	}
	requireIndexed(t, s.rf, branchID, when)
}

func TestHeadFile_APushOfNewBranchesAndADeleteByPushKeepTheRowsRight(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "topic")
	transportCommit(t, work, headFileDeepPath, "pushed nine folders down\n", "add a deep file")
	transportGit(t, work, "push", "origin", "topic")
	topic := mustBranchID(t, s, "topic")
	requirePushedIndex(t, s, work, "topic", topic, "after pushing a new branch")

	transportGit(t, work, "rm", "-q", "docs/guide.md")
	transportCommit(t, work, "docs/second é page.md", "second\n", "replace the guide")
	transportGit(t, work, "push", "origin", "topic")
	requirePushedIndex(t, s, work, "topic", topic, "after pushing more commits")

	transportGit(t, work, "checkout", "-b", "second", "main")
	transportCommit(t, work, "from second.md", "second\n", "start a second branch of main")
	transportGit(t, work, "push", "origin", "second")
	requirePushedIndex(t, s, work, "second", mustBranchID(t, s, "second"), "after pushing a second branch of main")

	transportGit(t, work, "push", "origin", "--delete", "topic")
	requireDropped(t, s.rf, topic, "after deleting topic by push")
	requireIndexed(t, s.rf, s.main, "main after deleting topic by push")
}

func rangeUpperBound(prefix string) (string, bool) {
	bound := []byte(prefix)
	for len(bound) > 0 && bound[len(bound)-1] == 0xFF {
		bound = bound[:len(bound)-1]
	}
	if len(bound) == 0 {
		return "", false
	}
	bound[len(bound)-1]++
	return string(bound), true
}

func lowerASCIIForTest(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + 'a' - 'A'
		}
	}
	return string(out)
}

func TestHeadFile_AFolderRangeIgnoresCapitalLettersAndListsBothSpellings(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	var files []featureFile
	for _, path := range []string{
		headFileDeepPath, "a/b/x.txt", "a-b.txt", "a0.txt", "docs/guide.md", "Docs/guide.md", "DOCS/Guide.md",
		"docs/sub/more.md", "Docs/Sub/more.md", "docs-old/n.md", "docsz.md", "été/menu.md", "ética.md", "z.txt", "100%/a_b.md",
	} {
		files = append(files, featureFile{Path: path, Content: path + "\n"})
	}
	writeFeatureFiles(t, rf, main.ID, files)
	whole := requireIndexed(t, rf, main.ID, "after writing the files")

	prefixes := []string{
		"", "a", "a/", "a/b/", "a/b/c/d/e/f/g/h/i/", "a/b/c/d/e/f/g/h/i/deep ", "docs", "Docs/", "DOCS/",
		"docs/sub/", "Docs/SUB/", "é", "été/", "100%/", "z.txt", "Z.TXT", "missing/",
	}
	for _, prefix := range prefixes {
		folded := lowerASCIIForTest(prefix)
		want := slices.DeleteFunc(slices.Clone(whole), func(f indexedFile) bool {
			return !strings.HasPrefix(lowerASCIIForTest(f.Path), folded)
		})
		condition, args := "", []any{}
		if upper, bounded := rangeUpperBound(folded); bounded {
			condition, args = " AND lower(h.path) >= ? AND lower(h.path) < ?", []any{folded, upper}
		}
		got, err := headFileBranchRows(m, main.ID, condition, args...)
		if err != nil {
			t.Fatalf("range %q: %v; want the %d files the walk finds", prefix, err, len(want))
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("range %q = %v, want %v", prefix, got, want)
		}
	}

	both, err := headFileBranchRows(m, main.ID, " AND lower(h.path) >= ? AND lower(h.path) < ?", "docs/guide.md", "docs/guide.me")
	if err != nil {
		t.Fatalf("both spellings: %v", err)
	}
	var paths []string
	for _, f := range both {
		paths = append(paths, f.Path)
	}
	if want := []string{"DOCS/Guide.md", "Docs/guide.md", "docs/guide.md"}; !reflect.DeepEqual(paths, want) {
		t.Errorf("files named docs/guide.md in any case = %v, want %v", paths, want)
	}
}

func TestHeadFile_AFolderRangeUsesTheCaseBlindIndexAndAnExactPathUsesTheKey(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	requireIndexed(t, rf, main.ID, "after writing the files")
	key, err := headFileKeyColumn(m)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if key != "branch_key" {
		t.Fatalf("head_file is keyed on %s, want a short integer branch_key", key)
	}
	var keyType string
	if err := m.db.Raw("SELECT type FROM pragma_table_info('head_file') WHERE name = 'branch_key'").Scan(&keyType).Error; err != nil || !strings.EqualFold(keyType, "INTEGER") {
		t.Fatalf("branch_key type = %q (%v), want INTEGER", keyType, err)
	}
	plans := map[string]string{
		"a case-blind folder": "SELECT path FROM head_file WHERE branch_key = 1 AND lower(path) >= 'docs/' AND lower(path) < 'docs0'",
		"an exact path":       "SELECT blob_sha FROM head_file WHERE branch_key = 1 AND path = 'README.md'",
	}
	for name, query := range plans {
		var raw []struct{ Detail string }
		if err := m.db.Raw("EXPLAIN QUERY PLAN " + query).Scan(&raw).Error; err != nil {
			t.Fatalf("%s: plan: %v", name, err)
		}
		var details []string
		for _, r := range raw {
			details = append(details, r.Detail)
		}
		plan := strings.Join(details, " | ")
		if strings.Contains(plan, "SCAN") || !strings.Contains(plan, "SEARCH") {
			t.Errorf("%s: plan = %q, want a SEARCH on an index", name, plan)
		}
	}
}

func TestHeadFile_RowsRebuiltAfterAWipeEqualTheRowsKeptWriteByWrite(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "docs/guide.md", Content: "changed\n"}, {Path: "gone.md", Content: "gone\n"}})
	headFileDelete(t, rf, main.ID, "gone.md")
	kept := requireIndexed(t, rf, main.ID, "kept write by write")

	for _, statement := range []string{"DELETE FROM head_file", "DELETE FROM head_file_branch"} {
		if err := m.db.Exec(statement).Error; err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "zz after the wipe.md", Content: "after\n"}})
	rebuilt := requireIndexed(t, rf, main.ID, "after the first head move on a wiped index")
	older := slices.DeleteFunc(slices.Clone(rebuilt), func(f indexedFile) bool { return f.Path == "zz after the wipe.md" })
	if !reflect.DeepEqual(older, kept) {
		t.Errorf("rebuilt rows = %v, want those kept write by write %v", older, kept)
	}
}

func TestHeadFile_AConvertedRepositoryHasTheRowsOfEachOpenBranch(t *testing.T) {
	f := buildOldRepositoryFile(t)
	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	entry := requireFolderEntry(t, f)
	rf := openConvertedFolder(t, f, entry)
	for _, name := range []string{"main", "topic"} {
		branch, err := rf.GetBranchByName(context.Background(), f.repo.ID, name)
		if err != nil {
			t.Fatalf("GetBranchByName %s: %v", name, err)
		}
		requireIndexed(t, rf, branch.ID, "after converting")
	}
}
