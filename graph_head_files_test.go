package mwanachamagit

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"
)

type tableReads struct {
	mu         sync.Mutex
	statements map[string]int
	rows       map[string]int64
}

func (r *tableReads) statementsOn(table string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statements[table]
}

func (r *tableReads) rowsOf(table string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rows[table]
}

func (r *tableReads) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statements = map[string]int{}
	r.rows = map[string]int64{}
}

func countTableReads(t *testing.T, m *gitManager, tables ...string) *tableReads {
	t.Helper()
	reads := &tableReads{statements: map[string]int{}, rows: map[string]int64{}}
	recorder := func(countRows bool) func(tx *gorm.DB) {
		return func(tx *gorm.DB) {
			sql := tx.Statement.SQL.String()
			reads.mu.Lock()
			defer reads.mu.Unlock()
			for _, table := range tables {
				if !strings.Contains(sql, table) {
					continue
				}
				reads.statements[table]++
				if countRows {
					reads.rows[table] += tx.RowsAffected
				}
			}
		}
	}
	queryName := "count-table-reads-query-" + t.Name()
	rowName := "count-table-reads-row-" + t.Name()
	if err := m.db.Callback().Query().After("gorm:query").Register(queryName, recorder(true)); err != nil {
		t.Fatalf("register query counter: %v", err)
	}
	if err := m.db.Callback().Row().After("gorm:row").Register(rowName, recorder(false)); err != nil {
		t.Fatalf("register row counter: %v", err)
	}
	t.Cleanup(func() {
		_ = m.db.Callback().Query().Remove(queryName)
		_ = m.db.Callback().Row().Remove(rowName)
	})
	return reads
}

func dropAllTreeBlobRows(t *testing.T, m *gitManager) {
	t.Helper()
	if err := m.db.Exec("DELETE FROM " + m.tables.TreeBlobs).Error; err != nil {
		t.Fatalf("delete tree_blob rows: %v", err)
	}
}

func headTreeID(t *testing.T, m *gitManager, branchID string) string {
	t.Helper()
	ctx := context.Background()
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	commit, err := m.commitByID(ctx, branch.HeadCommitID)
	if err != nil {
		t.Fatalf("commitByID: %v", err)
	}
	return commit.TreeID
}

func graphHasNode(result GraphResult, id string) bool {
	for _, n := range result.Nodes {
		if n.ID == id {
			return true
		}
	}
	return false
}

func graphHasEdge(result GraphResult, name, from, to string) bool {
	for _, e := range result.Edges {
		if e.Name == name && e.FromID == from && e.ToID == to {
			return true
		}
	}
	return false
}

func TestGraphHeadFiles_AFolderWritesNoTreeBlobRows(t *testing.T) {
	rf, _, branch := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "a.md", Content: "a"},
		{Path: "docs/b.md", Content: "b"},
		{Path: "docs/deep/c.md", Content: "c"},
	})
	if n := countRows(t, m, m.tables.TreeBlobs); n != 0 {
		t.Errorf("three tool writes left %d tree_blob rows, want 0", n)
	}

	s, _ := folderWithPushWriteAndTwoMerges(t)
	pushed := transportManager(t, s.rf)
	if n := countRows(t, pushed, pushed.tables.TreeBlobs); n != 0 {
		t.Errorf("a push, a tool write and two merges left %d tree_blob rows, want 0", n)
	}
}

func TestGraphHeadFiles_NeighborhoodReachesFilesThroughTheHeadTreeWithoutLinkRows(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "a.md", Content: "a"},
		{Path: "docs/b.md", Content: "b"},
		{Path: "docs/deep/c.md", Content: "c"},
	})
	a := blobOnBranch(t, rf, branch.ID, "a.md")
	b := blobOnBranch(t, rf, branch.ID, "docs/b.md")
	c := blobOnBranch(t, rf, branch.ID, "docs/deep/c.md")
	dropAllTreeBlobRows(t, m)
	root := headTreeID(t, m, branch.ID)

	one, err := rf.GetNeighborhood(ctx, branch.ID, a.ID, 1)
	if err != nil {
		t.Fatalf("depth 1: %v", err)
	}
	if !graphHasNode(one, root) || !graphHasEdge(one, "has_blob", root, a.ID) {
		t.Errorf("depth 1 from a: want the head tree and its has_blob edge, nodes %v edges %+v", nodeIDs(one), one.Edges)
	}
	if graphHasNode(one, b.ID) || graphHasNode(one, c.ID) {
		t.Errorf("depth 1 from a reached b or c: %v", nodeIDs(one))
	}

	three, err := rf.GetNeighborhood(ctx, branch.ID, a.ID, 3)
	if err != nil {
		t.Fatalf("depth 3: %v", err)
	}
	for name, id := range map[string]string{"b": b.ID, "c": c.ID} {
		if !graphHasNode(three, id) || !graphHasEdge(three, "has_blob", root, id) {
			t.Errorf("depth 3 from a without link rows: %s missing or without its has_blob edge, nodes %v", name, nodeIDs(three))
		}
	}
}

func TestGraphHeadFiles_GraphReadsNeverTouchTheTreeBlobTable(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "a.md", Content: "a"},
		{Path: "b.md", Content: "b"},
	})
	a := blobOnBranch(t, rf, branch.ID, "a.md")
	b := blobOnBranch(t, rf, branch.ID, "b.md")
	kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "topic"})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: a.ID, RelationshipName: "tagged_with", ToEntityID: kw.ID, Properties: map[string]any{"signal": "surface"}})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: a.ID, RelationshipName: "depends_on", ToEntityID: b.ID})
	side, err := rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: branch.RepositoryID, Name: "side"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if _, err := rf.WriteFile(ctx, WriteFileRequest{BranchID: side.ID, Path: "c.md", Content: "c"}); err != nil {
		t.Fatalf("WriteFile side: %v", err)
	}
	reads := countTableReads(t, m, m.tables.TreeBlobs)

	calls := map[string]func() error{
		"GetNeighborhood": func() error { _, err := rf.GetNeighborhood(ctx, branch.ID, a.ID, 3); return err },
		"SearchByKeywords": func() error {
			_, err := rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: branch.ID, Keywords: []string{kw.ID}})
			return err
		},
		"QueryGraph": func() error {
			_, err := rf.QueryGraph(ctx, QueryGraphRequest{BranchID: branch.ID, KeywordIDs: []string{kw.ID}})
			return err
		},
		"MergeBranch": func() error { _, err := rf.MergeBranch(ctx, side.ID); return err },
	}
	names := make([]string, 0, len(calls))
	for name := range calls {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		reads.reset()
		if err := calls[name](); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n := reads.statementsOn(m.tables.TreeBlobs); n != 0 {
			t.Errorf("%s read the tree_blob table %d times, want 0", name, n)
		}
	}
}

func TestGraphHeadFiles_NeighborhoodCostFollowsTheHeadFilesNotFilesTimesCommits(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	m := transportManager(t, rf)
	const files, rewrites = 10, 12
	var seed []featureFile
	for i := 0; i < files; i++ {
		seed = append(seed, featureFile{Path: fmt.Sprintf("f%02d.md", i), Content: fmt.Sprintf("file %d", i)})
	}
	writeFeatureFiles(t, rf, branch.ID, seed)
	for i := 0; i < rewrites; i++ {
		writeFeatureFiles(t, rf, branch.ID, []featureFile{{Path: "f00.md", Content: fmt.Sprintf("round %d", i)}})
	}
	first := blobOnBranch(t, rf, branch.ID, "f01.md")
	reads := countTableReads(t, m, m.tables.TreeBlobs, m.tables.Blobs)

	if _, err := rf.GetNeighborhood(ctx, branch.ID, first.ID, 3); err != nil {
		t.Fatalf("GetNeighborhood: %v", err)
	}
	if got := reads.statementsOn(m.tables.TreeBlobs); got != 0 {
		t.Errorf("tree_blob table read %d times, want 0 (the link table grows with files x commits)", got)
	}
	if got, limit := reads.rowsOf(m.tables.Blobs), int64(4*files); got > limit {
		t.Errorf("blob rows read = %d for %d head files after %d commits, want at most %d", got, files, files+rewrites, limit)
	}
	t.Logf("tree_blob statements %d, blob rows read %d, head files %d, commits %d", reads.statementsOn(m.tables.TreeBlobs), reads.rowsOf(m.tables.Blobs), files, files+rewrites)
}

func TestGraphHeadFiles_IdenticalContentSharesKeywordTags(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "docs/x.md", Content: "same words"},
		{Path: "copy/y.md", Content: "same words"},
		{Path: "other.md", Content: "different words"},
	})
	x := blobOnBranch(t, rf, branch.ID, "docs/x.md")
	y := blobOnBranch(t, rf, branch.ID, "copy/y.md")
	kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "shared"})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: x.ID, RelationshipName: "tagged_with", ToEntityID: kw.ID, Properties: map[string]any{"signal": "authority"}})

	found, err := rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: branch.ID, Keywords: []string{kw.ID}})
	if err != nil {
		t.Fatalf("SearchByKeywords: %v", err)
	}
	if got := nodePaths(found); !equalStrings(got, []string{"copy/y.md", "docs/x.md"}) {
		t.Errorf("search by the keyword = %v, want both files with the same content", got)
	}

	queried, err := rf.QueryGraph(ctx, QueryGraphRequest{BranchID: branch.ID, KeywordIDs: []string{kw.ID}})
	if err != nil {
		t.Fatalf("QueryGraph by keyword: %v", err)
	}
	if got := nodePaths(queried); !equalStrings(got, []string{"copy/y.md", "docs/x.md"}) {
		t.Errorf("graph query by the keyword = %v, want both files", got)
	}
	bySignal, err := rf.QueryGraph(ctx, QueryGraphRequest{BranchID: branch.ID, Signals: []string{"authority"}})
	if err != nil {
		t.Fatalf("QueryGraph by signal: %v", err)
	}
	if got := nodePaths(bySignal); !equalStrings(got, []string{"copy/y.md", "docs/x.md"}) {
		t.Errorf("graph query by signal = %v, want both files", got)
	}

	around, err := rf.GetNeighborhood(ctx, branch.ID, y.ID, 1)
	if err != nil {
		t.Fatalf("GetNeighborhood: %v", err)
	}
	if !graphHasEdge(around, "tagged_with", y.ID, kw.ID) {
		t.Errorf("neighbourhood of the copy has no tagged_with edge to the keyword: %+v", around.Edges)
	}
}

func TestGraphHeadFiles_IdenticalContentSharesReferences(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "docs/x.md", Content: "same words"},
		{Path: "copy/y.md", Content: "same words"},
		{Path: "target.md", Content: "the target"},
	})
	x := blobOnBranch(t, rf, branch.ID, "docs/x.md")
	y := blobOnBranch(t, rf, branch.ID, "copy/y.md")
	target := blobOnBranch(t, rf, branch.ID, "target.md")
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: x.ID, RelationshipName: "depends_on", ToEntityID: target.ID})

	around, err := rf.GetNeighborhood(ctx, branch.ID, y.ID, 1)
	if err != nil {
		t.Fatalf("GetNeighborhood: %v", err)
	}
	if !graphHasNode(around, target.ID) || !graphHasEdge(around, "depends_on", y.ID, target.ID) {
		t.Errorf("neighbourhood of the copy misses the reference of its content, nodes %v edges %+v", nodeIDs(around), around.Edges)
	}

	queried, err := rf.QueryGraph(ctx, QueryGraphRequest{BranchID: branch.ID})
	if err != nil {
		t.Fatalf("QueryGraph: %v", err)
	}
	if !graphHasEdge(queried, "depends_on", x.ID, target.ID) || !graphHasEdge(queried, "depends_on", y.ID, target.ID) {
		t.Errorf("graph query edges = %+v, want depends_on from both files with the content to the target", queried.Edges)
	}
}

func TestGraphHeadFiles_AnEditedFileIsANewBlobAndStartsWithNoTags(t *testing.T) {
	ctx := context.Background()
	rf, _, branch := newFeatureRepo(t)
	writeFeatureFiles(t, rf, branch.ID, []featureFile{
		{Path: "x.md", Content: "version one"},
		{Path: "y.md", Content: "another file"},
	})
	v1 := blobOnBranch(t, rf, branch.ID, "x.md")
	kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "marked"})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: branch.ID, FromEntityID: v1.ID, RelationshipName: "tagged_with", ToEntityID: kw.ID})

	search := func() []string {
		t.Helper()
		found, err := rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: branch.ID, Keywords: []string{kw.ID}})
		if err != nil {
			t.Fatalf("SearchByKeywords: %v", err)
		}
		return nodePaths(found)
	}
	if got := search(); !equalStrings(got, []string{"x.md"}) {
		t.Fatalf("before the edit = %v, want x.md", got)
	}

	writeFeatureFiles(t, rf, branch.ID, []featureFile{{Path: "x.md", Content: "version two"}})
	if got := search(); len(got) != 0 {
		t.Errorf("after the edit the new blob carries the old tags: %v", got)
	}
	v2 := blobOnBranch(t, rf, branch.ID, "x.md")
	around, err := rf.GetNeighborhood(ctx, branch.ID, v2.ID, 1)
	if err != nil {
		t.Fatalf("GetNeighborhood: %v", err)
	}
	for _, e := range around.Edges {
		if e.Name == "tagged_with" {
			t.Errorf("the edited file has a tagged_with edge: %+v", e)
		}
	}

	writeFeatureFiles(t, rf, branch.ID, []featureFile{{Path: "x.md", Content: "version one"}})
	if got := search(); !equalStrings(got, []string{"x.md"}) {
		t.Errorf("writing the old content back = %v, want the tag to follow the content to x.md", got)
	}
}

func TestGraphHeadFiles_MergeCopiesTheTagsOfEveryFileWithTheSameContent(t *testing.T) {
	ctx := context.Background()
	rf, _, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "base.md", Content: "base"}})
	side, err := rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: main.RepositoryID, Name: "side"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	writeFeatureFiles(t, rf, side.ID, []featureFile{
		{Path: "one/x.md", Content: "same words"},
		{Path: "two/y.md", Content: "same words"},
	})
	x := blobOnBranch(t, rf, side.ID, "one/x.md")
	kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "copied"})
	mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: side.ID, FromEntityID: x.ID, RelationshipName: "tagged_with", ToEntityID: kw.ID})

	if _, err := rf.MergeBranch(ctx, side.ID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
	found, err := rf.SearchByKeywords(ctx, SearchByKeywordsRequest{BranchID: main.ID, Keywords: []string{kw.ID}})
	if err != nil {
		t.Fatalf("SearchByKeywords on the default branch: %v", err)
	}
	if got := nodePaths(found); !equalStrings(got, []string{"one/x.md", "two/y.md"}) {
		t.Errorf("default branch after the merge = %v, want both files with the content", got)
	}
}

func opensDuringMerge(t *testing.T, files int, tagged bool) int {
	t.Helper()
	ctx := context.Background()
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	seed := make([]featureFile, 0, files)
	for i := 0; i < files; i++ {
		seed = append(seed, featureFile{Path: fmt.Sprintf("d%02d/f%03d.md", i%16, i), Content: fmt.Sprintf("file %d", i)})
	}
	writeFeatureFiles(t, rf, main.ID, seed)
	side, err := rf.CreateBranch(ctx, CreateBranchRequest{RepositoryID: main.RepositoryID, Name: "side"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	writeFeatureFiles(t, rf, side.ID, []featureFile{{Path: "d03/f003.md", Content: "changed on the side"}})
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "d05/f005.md", Content: "changed on the default"}})
	if tagged {
		kw := mustCreateKeyword(t, rf, CreateKeywordRequest{Name: "marked"})
		mustCreateEdge(t, rf, CreateEdgeRequest{BranchID: side.ID, FromEntityID: blobOnBranch(t, rf, side.ID, "d03/f003.md").ID, RelationshipName: "tagged_with", ToEntityID: kw.ID})
	}
	opens := countTreeOpens(t, m)
	if _, err := rf.MergeBranch(ctx, side.ID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
	return opens.count()
}

func TestGraphHeadFiles_AMergeWithNoTagsOrReferencesOpensTheTreesOfTheChangeOnly(t *testing.T) {
	small, large := opensDuringMerge(t, 16, false), opensDuringMerge(t, 256, false)
	t.Logf("trees opened by MergeBranch with no tags: %d at 16 files, %d at 256 files", small, large)
	if small != large || large > 8 {
		t.Errorf("MergeBranch opened %d trees at 16 files and %d at 256 files, want the same number and at most 8", small, large)
	}
}

func TestGraphHeadFiles_AMergeWithTagsStreamsTheHeadOnceForTheEdgeCopy(t *testing.T) {
	small, large := opensDuringMerge(t, 16, true), opensDuringMerge(t, 256, true)
	t.Logf("trees opened by MergeBranch with a tag on the branch: %d at 16 files, %d at 256 files", small, large)
	if limit := 1 + 16 + 4 + 4; large > limit {
		t.Errorf("MergeBranch with a tag opened %d trees at 256 files, want at most %d (the 16 folders of the head, the root and the merge)", large, limit)
	}
}

func opensDuringWriteAndDelete(t *testing.T, files int) (int, int) {
	t.Helper()
	ctx := context.Background()
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	seed := make([]featureFile, 0, files)
	for i := 0; i < files; i++ {
		seed = append(seed, featureFile{Path: fmt.Sprintf("d%02d/f%03d.md", i%16, i), Content: fmt.Sprintf("file %d", i)})
	}
	writeFeatureFiles(t, rf, main.ID, seed)
	opens := countTreeOpens(t, m)
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "d03/f003.md", Content: "rewritten"}})
	write := opens.count()
	opens.reset()
	if _, err := rf.DeleteFile(ctx, DeleteFileRequest{BranchID: main.ID, Path: "d05/f005.md"}); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	return write, opens.count()
}

func TestGraphHeadFiles_AWriteAndADeleteOpenOnlyTheTreesOnTheirPath(t *testing.T) {
	smallWrite, smallDelete := opensDuringWriteAndDelete(t, 32)
	largeWrite, largeDelete := opensDuringWriteAndDelete(t, 256)
	t.Logf("trees opened: write %d at 32 files and %d at 256, delete %d and %d", smallWrite, largeWrite, smallDelete, largeDelete)
	if smallWrite != largeWrite || smallDelete != largeDelete {
		t.Errorf("trees opened grow with the file count: write %d then %d, delete %d then %d", smallWrite, largeWrite, smallDelete, largeDelete)
	}
	if largeWrite > 9 || largeDelete > 11 {
		t.Errorf("trees opened in 16 folders: write %d, delete %d, want at most 9 and 11 (the trees on the path, read again on each side by the list of files at the head)", largeWrite, largeDelete)
	}
}
