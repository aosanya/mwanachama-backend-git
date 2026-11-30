package mwanachamagit

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type treeOpenCounter struct {
	mu   sync.Mutex
	shas []string
}

func (c *treeOpenCounter) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shas = nil
}

func (c *treeOpenCounter) opened() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.shas...)
}

func (c *treeOpenCounter) count() int { return len(c.opened()) }

func (c *treeOpenCounter) timesOpened(sha string) int {
	n := 0
	for _, s := range c.opened() {
		if s == sha {
			n++
		}
	}
	return n
}

func countTreeOpens(t *testing.T, m *gitManager) *treeOpenCounter {
	t.Helper()
	counter := &treeOpenCounter{}
	name := "count-tree-opens-" + t.Name()
	err := m.db.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		sql := tx.Statement.SQL.String()
		if !strings.Contains(sql, "`"+m.tables.Trees+"` WHERE sha IN") {
			return
		}
		counter.mu.Lock()
		defer counter.mu.Unlock()
		for _, v := range tx.Statement.Vars {
			if s, ok := v.(string); ok && len(s) == 40 {
				counter.shas = append(counter.shas, s)
			}
		}
	})
	if err != nil {
		t.Fatalf("register tree open counter: %v", err)
	}
	t.Cleanup(func() { _ = m.db.Callback().Query().Remove(name) })
	return counter
}

func treeSHAsUnder(t *testing.T, m *gitManager, commitID, dir string) []string {
	t.Helper()
	ctx := context.Background()
	root, err := m.rootTreeOf(ctx, commitID)
	if err != nil {
		t.Fatalf("rootTreeOf %s: %v", commitID, err)
	}
	top := root
	if dir != "" {
		entries, err := m.treeAt(ctx, root, dirPath(dir))
		if err != nil {
			t.Fatalf("treeAt %s: %v", dirPath(dir), err)
		}
		at := entryNamed(entries, fileName(dir))
		if at < 0 {
			t.Fatalf("folder %s is not in commit %s", dir, commitID)
		}
		top = entries[at].Hash.String()
	}
	var shas []string
	var visit func(sha string)
	visit = func(sha string) {
		shas = append(shas, sha)
		entries, err := m.loadTree(ctx, sha)
		if err != nil {
			t.Fatalf("loadTree %s: %v", sha, err)
		}
		for _, e := range entries {
			if e.Mode != filemode.Dir {
				continue
			}
			visit(e.Hash.String())
		}
	}
	visit(top)
	return shas
}

func diffPairs(diffs []FileDiff) []string {
	var out []string
	for _, d := range diffs {
		out = append(out, d.Operation+" "+d.Path)
	}
	return out
}

func logSHAs(entries []CommitEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.SHA)
	}
	return out
}

func newestFirstSHAs(commits ...models.Commit) []string {
	out := make([]string, 0, len(commits))
	for i := len(commits) - 1; i >= 0; i-- {
		out = append(out, commits[i].SHA)
	}
	return out
}

var comparedBase = []featureFile{
	{Path: "top.txt", Content: "top\n"},
	{Path: "big/x/1.txt", Content: "one\n"},
	{Path: "big/x/2.txt", Content: "two\n"},
	{Path: "big/y/z/3.txt", Content: "three\n"},
	{Path: "big/y/z/w/4.txt", Content: "four\n"},
	{Path: "small/s.txt", Content: "s\n"},
}

func TestTreesCompared_DiffAnswersAsBefore(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	ctx := context.Background()
	base := writeFeatureFiles(t, rf, main.ID, comparedBase)
	from := base[len(base)-1]
	writeFeatureFiles(t, rf, main.ID, []featureFile{
		{Path: "small/s.txt", Content: "s changed\n"},
		{Path: "small/new.txt", Content: "new\n"},
		{Path: "big/y/z/w/4.txt", Content: "four changed\n"},
	})
	if _, err := rf.DeleteFile(ctx, DeleteFileRequest{BranchID: main.ID, Path: "top.txt"}); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	forward, err := rf.Diff(ctx, from.ID, main.ID)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	wantForward := []string{"modified big/y/z/w/4.txt", "added small/new.txt", "modified small/s.txt", "deleted top.txt"}
	if got := diffPairs(forward); !reflect.DeepEqual(got, wantForward) {
		t.Errorf("Diff forward = %v, want %v", got, wantForward)
	}

	backward, err := rf.Diff(ctx, main.ID, from.ID)
	if err != nil {
		t.Fatalf("Diff back: %v", err)
	}
	wantBackward := []string{"modified big/y/z/w/4.txt", "deleted small/new.txt", "modified small/s.txt", "added top.txt"}
	if got := diffPairs(backward); !reflect.DeepEqual(got, wantBackward) {
		t.Errorf("Diff backward = %v, want %v", got, wantBackward)
	}

	same, err := rf.Diff(ctx, from.ID, from.SHA)
	if err != nil {
		t.Fatalf("Diff same commit: %v", err)
	}
	if len(same) != 0 {
		t.Errorf("Diff of a commit with itself = %v, want nothing", diffPairs(same))
	}
}

func TestTreesCompared_DiffNeverOpensAFolderWhoseSHAIsEqual(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	ctx := context.Background()
	base := writeFeatureFiles(t, rf, main.ID, comparedBase)
	from := base[len(base)-1]
	changed := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "small/s.txt", Content: "s changed\n"}})
	to := changed[0]
	untouched := treeSHAsUnder(t, m, to.ID, "big")
	counter := countTreeOpens(t, m)

	diffs, err := rf.Diff(ctx, from.ID, to.ID)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if got, want := diffPairs(diffs), []string{"modified small/s.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Diff = %v, want %v", got, want)
	}
	for _, sha := range untouched {
		if n := counter.timesOpened(sha); n != 0 {
			t.Errorf("tree %s of the folder big, equal in both commits, was opened %d times", sha, n)
		}
	}
	if got, most := counter.count(), 4; got > most {
		t.Errorf("Diff opened %d trees, want at most %d (root and small, in each commit)", got, most)
	}
}

func TestTreesCompared_DiffOfACommitWithItselfOpensNoTree(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	base := writeFeatureFiles(t, rf, main.ID, comparedBase)
	head := base[len(base)-1]
	counter := countTreeOpens(t, m)

	if _, err := rf.Diff(context.Background(), head.ID, head.SHA); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if got := counter.count(); got != 0 {
		t.Errorf("Diff of a commit with itself opened %d trees, want 0", got)
	}
}

func spreadFiles(folders, perFolder int) []featureFile {
	var files []featureFile
	for d := 0; d < folders; d++ {
		for f := 0; f < perFolder; f++ {
			files = append(files, featureFile{
				Path:    fmt.Sprintf("d%02d/f%02d.txt", d, f),
				Content: fmt.Sprintf("folder %d file %d\n", d, f),
			})
		}
	}
	return files
}

func TestTreesCompared_ADiffOfOneChangedFileReadsTreesThatFollowTheChangeNotTheFileCount(t *testing.T) {
	sizes := []struct{ folders, perFolder int }{{4, 4}, {16, 16}}
	var opened []int
	for _, size := range sizes {
		rf, _, main := newFeatureRepo(t)
		m := transportManager(t, rf)
		base := writeFeatureFiles(t, rf, main.ID, spreadFiles(size.folders, size.perFolder))
		from := base[len(base)-1]
		changed := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "d02/f03.txt", Content: "changed\n"}})
		counter := countTreeOpens(t, m)

		diffs, err := rf.Diff(context.Background(), from.ID, changed[0].ID)
		if err != nil {
			t.Fatalf("Diff of %d files: %v", size.folders*size.perFolder, err)
		}
		if got, want := diffPairs(diffs), []string{"modified d02/f03.txt"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("Diff of %d files = %v, want %v", size.folders*size.perFolder, got, want)
		}
		if got, most := counter.count(), 4; got > most {
			t.Errorf("Diff of %d files with one changed opened %d trees, want at most %d", size.folders*size.perFolder, got, most)
		}
		opened = append(opened, counter.count())
	}
	if opened[0] != opened[1] {
		t.Errorf("trees opened for 16 files = %d and for 256 files = %d, want the same number", opened[0], opened[1])
	}
}

func chainWithOnlyOtherFolderChanges(t *testing.T, rf *RepoFile, branchID string, others int) []models.Commit {
	t.Helper()
	files := []featureFile{{Path: "a/b/c/f.txt", Content: "f\n"}}
	for i := 0; i < others; i++ {
		files = append(files, featureFile{Path: fmt.Sprintf("other/x%02d.txt", i), Content: fmt.Sprintf("x %d\n", i)})
	}
	return writeFeatureFiles(t, rf, branchID, files)
}

func TestTreesCompared_LogByPathAnswersAsBefore(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	ctx := context.Background()
	added := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "a/b/c/f.txt", Content: "v1\n"}})
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "other/x.txt", Content: "x\n"}})
	edited := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "a/b/c/f.txt", Content: "v2\n"}})
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "a/b/c/g.txt", Content: "g\n"}, {Path: "top.txt", Content: "t\n"}})
	writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "a/b/c/f.txt", Content: "v2\n"}})
	deleted, err := rf.DeleteFile(ctx, DeleteFileRequest{BranchID: main.ID, Path: "a/b/c/f.txt"})
	if err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	got, err := rf.Log(ctx, main.ID, LogFilter{Path: "a/b/c/f.txt"})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	want := newestFirstSHAs(added[0], edited[0], deleted)
	if !reflect.DeepEqual(logSHAs(got), want) {
		t.Errorf("Log of a/b/c/f.txt = %v, want %v", logSHAs(got), want)
	}

	for _, missing := range []string{"nowhere/x.txt", "a/b/c/none.txt", "top.txt/inside.txt", "a/b"} {
		entries, err := rf.Log(ctx, main.ID, LogFilter{Path: missing})
		if err != nil {
			t.Fatalf("Log of %s: %v", missing, err)
		}
		if len(entries) != 0 {
			t.Errorf("Log of %s = %v, want nothing", missing, logSHAs(entries))
		}
	}
}

func TestTreesCompared_LogByPathOpensNoMoreThanOneTreePerFolderOfThePathPerCommit(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	var commits []models.Commit
	for round := 0; round < 6; round++ {
		commits = append(commits, writeFeatureFiles(t, rf, main.ID, []featureFile{
			{Path: "a/b/c/f.txt", Content: fmt.Sprintf("version %d\n", round)},
			{Path: fmt.Sprintf("other/x%d.txt", round), Content: "x\n"},
		})...)
	}
	counter := countTreeOpens(t, m)

	entries, err := rf.Log(context.Background(), main.ID, LogFilter{Path: "a/b/c/f.txt"})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	var touching []models.Commit
	for i := 0; i < len(commits); i += 2 {
		touching = append(touching, commits[i])
	}
	if got, want := logSHAs(entries), newestFirstSHAs(touching...); !reflect.DeepEqual(got, want) {
		t.Fatalf("Log = %v, want %v", got, want)
	}
	foldersOfPath := 4
	if got, most := counter.count(), len(commits)*foldersOfPath; got > most {
		t.Errorf("Log by path opened %d trees over %d commits, want at most %d (%d folders of the path per commit)", got, len(commits), most, foldersOfPath)
	}
}

func TestTreesCompared_LogByPathOverCommitsThatLeaveTheFolderAloneOpensOnlyTheirRoots(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	commits := chainWithOnlyOtherFolderChanges(t, rf, main.ID, 12)
	counter := countTreeOpens(t, m)

	entries, err := rf.Log(context.Background(), main.ID, LogFilter{Path: "a/b/c/f.txt"})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if got, want := logSHAs(entries), []string{commits[0].SHA}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Log = %v, want %v", got, want)
	}
	foldersOfPath := 4
	if got, most := counter.count(), len(commits)+foldersOfPath; got > most {
		t.Errorf("Log by path opened %d trees over %d commits that left a/ alone, want at most %d", got, len(commits), most)
	}
}

func TestTreesCompared_LogByPathOfAPathThatNeverExistedOpensOnlyOneRootPerCommit(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	commits := writeFeatureFiles(t, rf, main.ID, spreadFiles(3, 4))
	counter := countTreeOpens(t, m)

	entries, err := rf.Log(context.Background(), main.ID, LogFilter{Path: "nowhere/x.txt"})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("Log of a path that never existed = %v, want nothing", logSHAs(entries))
	}
	if got, most := counter.count(), len(commits); got > most {
		t.Errorf("Log of a path that never existed opened %d trees over %d commits, want at most %d", got, len(commits), most)
	}
}
