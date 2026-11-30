package mwanachamagit

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type planningTreeOpens struct {
	mu      sync.Mutex
	shas    []string
	stopped bool
}

func (c *planningTreeOpens) record(shas []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.stopped {
		c.shas = append(c.shas, shas...)
	}
}

func (c *planningTreeOpens) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
}

func (c *planningTreeOpens) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.shas)
}

func (c *planningTreeOpens) timesOpened(sha string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, s := range c.shas {
		if s == sha {
			n++
		}
	}
	return n
}

func countTreeOpensBeforeFirstCommitIsWritten(t *testing.T, m *gitManager) *planningTreeOpens {
	t.Helper()
	counter := &planningTreeOpens{}
	queryName := "count-planning-opens-" + t.Name()
	createName := "stop-planning-opens-" + t.Name()
	err := m.db.Callback().Query().After("gorm:query").Register(queryName, func(tx *gorm.DB) {
		if !strings.Contains(tx.Statement.SQL.String(), "`"+m.tables.Trees+"` WHERE sha IN") {
			return
		}
		var shas []string
		for _, v := range tx.Statement.Vars {
			if s, ok := v.(string); ok && len(s) == 40 {
				shas = append(shas, s)
			}
		}
		counter.record(shas)
	})
	if err != nil {
		t.Fatalf("register planning counter: %v", err)
	}
	err = m.db.Callback().Create().Before("gorm:create").Register(createName, func(tx *gorm.DB) {
		if tx.Statement.Table == m.tables.Commits {
			counter.stop()
		}
	})
	if err != nil {
		t.Fatalf("register planning stop: %v", err)
	}
	t.Cleanup(func() {
		_ = m.db.Callback().Query().Remove(queryName)
		_ = m.db.Callback().Create().Remove(createName)
	})
	return counter
}

type mergeSides struct {
	rf     *RepoFile
	m      *gitManager
	repo   models.Repository
	ours   models.Branch
	theirs models.Branch
	base   models.Commit
}

func newMergeSides(t *testing.T, baseFiles []featureFile) mergeSides {
	t.Helper()
	rf, repo, main := newFeatureRepo(t)
	base := writeFeatureFiles(t, rf, main.ID, baseFiles)
	theirs := repoFeatureBranch(t, rf, repo, "theirs", "")
	return mergeSides{
		rf:     rf,
		m:      transportManager(t, rf),
		repo:   repo,
		ours:   mergeReload(t, rf, main.ID),
		theirs: mergeReload(t, rf, theirs.ID),
		base:   base[len(base)-1],
	}
}

func (s mergeSides) commitOn(t *testing.T, branch models.Branch, files []featureFile) models.Commit {
	t.Helper()
	commits := writeFeatureFiles(t, s.rf, branch.ID, files)
	return commits[len(commits)-1]
}

func (s mergeSides) read(t *testing.T, branchID, path string) string {
	t.Helper()
	blob, err := s.rf.ReadFile(context.Background(), branchID, path)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", path, err)
	}
	return blob.Content
}

func (s mergeSides) absent(t *testing.T, branchID, path string) bool {
	t.Helper()
	_, err := s.rf.ReadFile(context.Background(), branchID, path)
	return errors.Is(err, ErrFileNotFound)
}

func (s mergeSides) allFiles(t *testing.T, branchID string) map[string]string {
	t.Helper()
	m := transportManager(t, s.rf)
	branch := mergeReload(t, s.rf, branchID)
	blobs, err := m.allBlobsAtCommit(context.Background(), branch.HeadCommitID)
	if err != nil {
		t.Fatalf("files at head of %s: %v", branchID, err)
	}
	files := map[string]string{}
	for _, b := range blobs {
		files[b.Path] = s.read(t, branchID, b.Path)
	}
	return files
}

const mergeThreeLines = "one\ntwo\nthree\nfour\nfive\n"

var mergeNestedBase = []featureFile{
	{Path: "top.txt", Content: "top\n"},
	{Path: "keep.txt", Content: "keep\n"},
	{Path: "big/x/1.txt", Content: mergeThreeLines},
	{Path: "big/x/2.txt", Content: "two\n"},
	{Path: "big/y/z/3.txt", Content: "three\n"},
	{Path: "big/y/z/w/4.txt", Content: "four\n"},
	{Path: "small/s.txt", Content: "s\n"},
	{Path: "gone/g.txt", Content: "g\n"},
}

func TestMergeTreesCompared_CleanMergeKeepsBothSidesAndMergesLinesInsideNestedFolders(t *testing.T) {
	s := newMergeSides(t, mergeNestedBase)
	ctx := context.Background()
	s.commitOn(t, s.ours, []featureFile{
		{Path: "small/s.txt", Content: "s ours\n"},
		{Path: "big/x/new-ours.txt", Content: "ours\n"},
		{Path: "big/x/1.txt", Content: "ONE\ntwo\nthree\nfour\nfive\n"},
		{Path: "same/added.txt", Content: "same\n"},
	})
	if _, err := s.rf.DeleteFile(ctx, DeleteFileRequest{BranchID: s.ours.ID, Path: "top.txt"}); err != nil {
		t.Fatalf("DeleteFile top.txt: %v", err)
	}
	s.commitOn(t, s.theirs, []featureFile{
		{Path: "big/y/z/w/4.txt", Content: "four theirs\n"},
		{Path: "small/n.txt", Content: "n\n"},
		{Path: "big/x/1.txt", Content: "one\ntwo\nthree\nfour\nFIVE\n"},
		{Path: "same/added.txt", Content: "same\n"},
	})
	if _, err := s.rf.DeleteFile(ctx, DeleteFileRequest{BranchID: s.theirs.ID, Path: "gone/g.txt"}); err != nil {
		t.Fatalf("DeleteFile gone/g.txt: %v", err)
	}

	if _, err := s.rf.MergeBranch(ctx, s.theirs.ID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}

	want := map[string]string{
		"keep.txt":           "keep\n",
		"big/x/1.txt":        "ONE\ntwo\nthree\nfour\nFIVE\n",
		"big/x/2.txt":        "two\n",
		"big/x/new-ours.txt": "ours\n",
		"big/y/z/3.txt":      "three\n",
		"big/y/z/w/4.txt":    "four theirs\n",
		"small/s.txt":        "s ours\n",
		"small/n.txt":        "n\n",
		"same/added.txt":     "same\n",
	}
	if got := s.allFiles(t, s.ours.ID); !reflect.DeepEqual(got, want) {
		t.Errorf("files after merge = %v, want %v", got, want)
	}
	for _, path := range []string{"top.txt", "gone/g.txt"} {
		if !s.absent(t, s.ours.ID, path) {
			t.Errorf("%s was deleted on one side and untouched on the other, but is still there", path)
		}
	}
}

func TestMergeTreesCompared_ConflictsNameEveryFileAndLeaveTheHeadAlone(t *testing.T) {
	s := newMergeSides(t, mergeNestedBase)
	ctx := context.Background()
	s.commitOn(t, s.ours, []featureFile{
		{Path: "big/y/z/w/4.txt", Content: "four ours\n"},
		{Path: "small/s.txt", Content: "s ours\n"},
		{Path: "big/x/1.txt", Content: "one\ntwo\nthree\nfour\nours five\n"},
	})
	s.commitOn(t, s.theirs, []featureFile{
		{Path: "big/y/z/w/4.txt", Content: "four theirs\n"},
		{Path: "big/x/1.txt", Content: "one\ntwo\nthree\nfour\ntheirs five\n"},
	})
	if _, err := s.rf.DeleteFile(ctx, DeleteFileRequest{BranchID: s.theirs.ID, Path: "small/s.txt"}); err != nil {
		t.Fatalf("DeleteFile small/s.txt: %v", err)
	}
	headBefore := conflictHead(t, s.rf, s.ours.ID)

	_, err := s.rf.MergeBranch(ctx, s.theirs.ID)

	want := []string{"big/x/1.txt", "big/y/z/w/4.txt", "small/s.txt"}
	got := conflictFiles(t, err)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("conflicting files = %v, want %v", got, want)
	}
	if head := conflictHead(t, s.rf, s.ours.ID); head != headBefore {
		t.Errorf("head moved from %s to %s on a conflict", headBefore, head)
	}
	if content := s.read(t, s.ours.ID, "big/y/z/w/4.txt"); content != "four ours\n" {
		t.Errorf("4.txt = %q after a refused merge, want ours", content)
	}
}

func TestMergeTreesCompared_MergeCommitNamesBothParentsAndStoresTheMergedTree(t *testing.T) {
	s := newMergeSides(t, mergeNestedBase)
	ours := s.commitOn(t, s.ours, []featureFile{{Path: "small/s.txt", Content: "s ours\n"}})
	theirs := s.commitOn(t, s.theirs, []featureFile{{Path: "big/y/z/w/4.txt", Content: "four theirs\n"}})

	merged, err := s.rf.MergeBranch(context.Background(), s.theirs.ID)
	if err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}

	parents, err := s.m.commitParentIDs(context.Background(), merged.HeadCommitID)
	if err != nil {
		t.Fatalf("commitParentIDs: %v", err)
	}
	if want := []string{ours.ID, theirs.ID}; !reflect.DeepEqual(parents, want) {
		t.Errorf("merge commit parents = %v, want %v", parents, want)
	}
	diffs, err := s.rf.Diff(context.Background(), s.base.ID, merged.HeadCommitID)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if got, want := diffPairs(diffs), []string{"modified big/y/z/w/4.txt", "modified small/s.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Diff from base to the merge = %v, want %v", got, want)
	}
}

func TestMergeTreesCompared_MergeNeverOpensAFolderWhoseSHAIsEqualInBaseOursAndTheirs(t *testing.T) {
	s := newMergeSides(t, mergeNestedBase)
	ours := s.commitOn(t, s.ours, []featureFile{{Path: "small/s.txt", Content: "s ours\n"}})
	theirs := s.commitOn(t, s.theirs, []featureFile{{Path: "gone/g.txt", Content: "g theirs\n"}})
	untouched := treeSHAsUnder(t, s.m, s.base.ID, "big")
	for _, other := range []models.Commit{ours, theirs} {
		if !reflect.DeepEqual(treeSHAsUnder(t, s.m, other.ID, "big"), untouched) {
			t.Fatalf("folder big differs in commit %s, the fixture is wrong", other.ID)
		}
	}
	counter := countTreeOpensBeforeFirstCommitIsWritten(t, s.m)

	if _, err := s.rf.MergeBranch(context.Background(), s.theirs.ID); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}

	for _, sha := range untouched {
		if n := counter.timesOpened(sha); n != 0 {
			t.Errorf("tree %s of the folder big, equal in base, ours and theirs, was opened %d times", sha, n)
		}
	}
}

func TestMergeTreesCompared_AMergeOfOneChangedFileOnEachSideOpensTreesThatFollowTheChangeNotTheFileCount(t *testing.T) {
	sizes := []struct{ folders, perFolder int }{{4, 4}, {16, 16}}
	var opened []int
	for _, size := range sizes {
		files := size.folders * size.perFolder
		s := newMergeSides(t, spreadFiles(size.folders, size.perFolder))
		s.commitOn(t, s.ours, []featureFile{{Path: "d02/f03.txt", Content: "ours\n"}})
		s.commitOn(t, s.theirs, []featureFile{{Path: "d03/f01.txt", Content: "theirs\n"}})
		counter := countTreeOpensBeforeFirstCommitIsWritten(t, s.m)

		if _, err := s.rf.MergeBranch(context.Background(), s.theirs.ID); err != nil {
			t.Fatalf("MergeBranch of %d files: %v", files, err)
		}

		if got, most := counter.count(), 4; got > most {
			t.Errorf("merge of %d files with one change on each side in different folders opened %d trees, want at most %d (the three roots and the merged root)", files, got, most)
		}
		opened = append(opened, counter.count())
	}
	if opened[0] != opened[1] {
		t.Errorf("trees opened for 16 files = %d and for 256 files = %d, want the same number", opened[0], opened[1])
	}
}

func TestMergeTreesCompared_ChangesInTheSameFolderOpenOnlyThatFolderBesideTheRoots(t *testing.T) {
	sizes := []struct{ folders, perFolder int }{{4, 4}, {16, 16}}
	var opened []int
	for _, size := range sizes {
		files := size.folders * size.perFolder
		s := newMergeSides(t, spreadFiles(size.folders, size.perFolder))
		s.commitOn(t, s.ours, []featureFile{{Path: "d02/f03.txt", Content: "ours\n"}})
		s.commitOn(t, s.theirs, []featureFile{{Path: "d02/f01.txt", Content: "theirs\n"}})
		counter := countTreeOpensBeforeFirstCommitIsWritten(t, s.m)

		if _, err := s.rf.MergeBranch(context.Background(), s.theirs.ID); err != nil {
			t.Fatalf("MergeBranch of %d files: %v", files, err)
		}

		if got, most := counter.count(), 8; got > most {
			t.Errorf("merge of %d files with both changes in one folder opened %d trees, want at most %d (three roots, three copies of the folder, two merged trees)", files, got, most)
		}
		opened = append(opened, counter.count())
	}
	if opened[0] != opened[1] {
		t.Errorf("trees opened for 16 files = %d and for 256 files = %d, want the same number", opened[0], opened[1])
	}
}

type rebaseSides struct {
	mergeSides
	own    []models.Commit
	target models.Commit
}

func newRebaseSides(t *testing.T, baseFiles []featureFile, own, target []featureFile) rebaseSides {
	t.Helper()
	s := newMergeSides(t, baseFiles)
	var ownCommits []models.Commit
	for _, f := range own {
		ownCommits = append(ownCommits, s.commitOn(t, s.theirs, []featureFile{f}))
	}
	targetCommit := s.commitOn(t, s.ours, target)
	return rebaseSides{mergeSides: s, own: ownCommits, target: targetCommit}
}

func (s rebaseSides) rebase(t *testing.T) (models.Branch, error) {
	t.Helper()
	return s.rf.RebaseBranch(context.Background(), RebaseBranchRequest{BranchID: s.theirs.ID})
}

func TestMergeTreesCompared_RebaseReplaysEachCommitOntoTheTargetAndKeepsEveryFile(t *testing.T) {
	s := newRebaseSides(t, mergeNestedBase,
		[]featureFile{
			{Path: "big/y/z/w/4.txt", Content: "four own\n"},
			{Path: "own/new.txt", Content: "own\n"},
			{Path: "big/y/z/w/4.txt", Content: "four own again\n"},
		},
		[]featureFile{{Path: "small/s.txt", Content: "s target\n"}, {Path: "target/t.txt", Content: "t\n"}},
	)

	rebased, err := s.rebase(t)
	if err != nil {
		t.Fatalf("RebaseBranch: %v", err)
	}

	want := map[string]string{
		"top.txt":         "top\n",
		"keep.txt":        "keep\n",
		"big/x/1.txt":     mergeThreeLines,
		"big/x/2.txt":     "two\n",
		"big/y/z/3.txt":   "three\n",
		"big/y/z/w/4.txt": "four own again\n",
		"small/s.txt":     "s target\n",
		"gone/g.txt":      "g\n",
		"own/new.txt":     "own\n",
		"target/t.txt":    "t\n",
	}
	if got := s.allFiles(t, s.theirs.ID); !reflect.DeepEqual(got, want) {
		t.Errorf("files after rebase = %v, want %v", got, want)
	}
	entries := rebaseLog(t, s.rf, s.theirs.ID)
	if got, want := len(entries), len(mergeNestedBase)+2+3; got != want {
		t.Errorf("history after rebase has %d commits, want %d: the base, the two target commits and the three replayed", got, want)
	}
	if rebased.HeadCommitID == s.own[len(s.own)-1].ID {
		t.Errorf("head is still the original last commit, nothing was replayed")
	}
}

func TestMergeTreesCompared_RebaseRefusesAnOverlappingFileAndLeavesTheBranchAlone(t *testing.T) {
	s := newRebaseSides(t, mergeNestedBase,
		[]featureFile{{Path: "small/s.txt", Content: "s own\n"}, {Path: "own/new.txt", Content: "own\n"}},
		[]featureFile{{Path: "small/s.txt", Content: "s target\n"}},
	)
	headBefore := conflictHead(t, s.rf, s.theirs.ID)

	_, err := s.rebase(t)

	if got, want := conflictFiles(t, err), []string{"small/s.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("conflicting files = %v, want %v", got, want)
	}
	if head := conflictHead(t, s.rf, s.theirs.ID); head != headBefore {
		t.Errorf("head moved from %s to %s on a refused rebase", headBefore, head)
	}
}

func TestMergeTreesCompared_RebaseNeverOpensAFolderWhoseSHAIsEqualInBaseTargetAndOwnCommits(t *testing.T) {
	s := newRebaseSides(t, mergeNestedBase,
		[]featureFile{{Path: "gone/g.txt", Content: "g own\n"}},
		[]featureFile{{Path: "small/s.txt", Content: "s target\n"}},
	)
	untouched := treeSHAsUnder(t, s.m, s.base.ID, "big")
	for _, other := range []models.Commit{s.own[0], s.target} {
		if !reflect.DeepEqual(treeSHAsUnder(t, s.m, other.ID, "big"), untouched) {
			t.Fatalf("folder big differs in commit %s, the fixture is wrong", other.ID)
		}
	}
	counter := countTreeOpensBeforeFirstCommitIsWritten(t, s.m)

	if _, err := s.rebase(t); err != nil {
		t.Fatalf("RebaseBranch: %v", err)
	}

	for _, sha := range untouched {
		if n := counter.timesOpened(sha); n != 0 {
			t.Errorf("tree %s of the folder big, equal in every commit, was opened %d times", sha, n)
		}
	}
}

func TestMergeTreesCompared_ARebaseOfTwoCommitsOpensTreesThatFollowTheChangesNotTheFileCount(t *testing.T) {
	sizes := []struct{ folders, perFolder int }{{4, 4}, {16, 16}}
	var opened []int
	for _, size := range sizes {
		files := size.folders * size.perFolder
		s := newRebaseSides(t, spreadFiles(size.folders, size.perFolder),
			[]featureFile{{Path: "d03/f01.txt", Content: "own one\n"}, {Path: "d01/f02.txt", Content: "own two\n"}},
			[]featureFile{{Path: "d02/f03.txt", Content: "target\n"}},
		)
		counter := countTreeOpensBeforeFirstCommitIsWritten(t, s.m)

		if _, err := s.rebase(t); err != nil {
			t.Fatalf("RebaseBranch of %d files: %v", files, err)
		}

		if got, most := counter.count(), 3*len(s.own)+2; got > most {
			t.Errorf("rebase of %d files with two own commits opened %d trees, want at most %d", files, got, most)
		}
		opened = append(opened, counter.count())
	}
	if opened[0] != opened[1] {
		t.Errorf("trees opened for 16 files = %d and for 256 files = %d, want the same number", opened[0], opened[1])
	}
}
