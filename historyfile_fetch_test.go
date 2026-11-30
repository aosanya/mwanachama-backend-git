package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	historyTooBigToFitBytes = 600_000
	historySparePages       = 20
)

func keepCloneCopiesApart(t *testing.T) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
}

func historyFetchFixture(t *testing.T, featureMessage string, prepare ...func(*RepoFile, *gitManager)) (*historyFixture, FetchBranchRequest) {
	t.Helper()
	keepCloneCopiesApart(t)
	src := newTransportSource(t)
	transportGit(t, src.WorkingCopy, "checkout", "-b", "large", "main")
	transportCommitLongMessage(t, src.WorkingCopy, "large.txt", "large\n", featureMessage)
	transportGit(t, src.WorkingCopy, "push", "origin", "large")
	f := importedHistoryFixture(t, src, prepare...)
	large, err := f.rf.GetBranchByName(context.Background(), f.repoID, "large")
	if err != nil {
		t.Fatalf("GetBranchByName large: %v", err)
	}
	return f, FetchBranchRequest{RepoID: f.repoID, BranchID: large.ID}
}

func importedHistoryFixture(t *testing.T, src transportSource, prepare ...func(*RepoFile, *gitManager)) *historyFixture {
	t.Helper()
	rf, m := newEmptyTransportFile(t)
	for _, p := range prepare {
		p(rf, m)
	}
	ctx := context.Background()
	job, err := rf.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: src.BareDir, DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	if final := waitImportDone(t, rf, job.ID); final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s)", final.Status, final.ErrorMessage)
	}
	repo, err := rf.GetRepositoryByName(ctx, "imported")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	main := branchSettled(t, m, repo.ID, "main")
	f := &historyFixture{rf: rf, path: rf.Path(), repoID: repo.ID, main: main, tables: m.tables}
	head, err := rf.Log(ctx, main.ID, LogFilter{})
	if err != nil || len(head) == 0 {
		t.Fatalf("Log of main: %v %v", head, err)
	}
	commit, err := m.commitBySHA(ctx, head[0].SHA)
	if err != nil {
		t.Fatalf("head commit row: %v", err)
	}
	for i := 0; i < historyProtectedDepth+10; i++ {
		writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "n.txt", Content: string(rune('a'+i%26)) + "\n"}})
	}
	f.commits = append(f.commits, commit)
	return f
}

func (f *historyFixture) capPagesAt(t *testing.T, spare int64) {
	t.Helper()
	var pages int64
	if err := f.rf.sql.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatalf("page count: %v", err)
	}
	if _, err := f.rf.sql.Exec(fmt.Sprintf("PRAGMA max_page_count = %d", pages+spare)); err != nil {
		t.Fatalf("cap pages: %v", err)
	}
}

func (f *historyFixture) leaveRoomOnlyForSmallRows(t *testing.T) {
	t.Helper()
	f.fillWithRowsTheMoveCannotTake(t)
	f.capPagesAt(t, historySparePages)
}

func (f *historyFixture) fetch(t *testing.T, req FetchBranchRequest) models.FetchBranchJob {
	t.Helper()
	job, err := f.rf.FetchBranch(context.Background(), req)
	if err != nil {
		assertNamesNothingOfTheMove(t, "FetchBranch answer", err.Error())
		t.Fatalf("FetchBranch: %v", err)
	}
	return waitFetchJobDone(t, f.rf, job.ID)
}

func (f *historyFixture) branch(t *testing.T, branchID string) models.Branch {
	t.Helper()
	branch, err := f.rf.GetBranch(context.Background(), branchID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	return branch
}

func (f *historyFixture) requireFetched(t *testing.T, final models.FetchBranchJob, branchID, message string) {
	t.Helper()
	if final.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	assertNamesNothingOfTheMove(t, "fetch job answer", final.ErrorMessage)
	branch := f.branch(t, branchID)
	if branch.Status != branchStatusFetched || branch.HeadCommitID == "" {
		t.Errorf("branch status = %q, head = %q, want fetched with a head", branch.Status, branch.HeadCommitID)
	}
	blob, err := f.rf.ReadFile(context.Background(), branchID, "large.txt")
	if err != nil || blob.Content != "large\n" {
		t.Errorf("ReadFile large.txt = %q, %v", blob.Content, err)
	}
	if n := f.commitRowsWithMessage(t, message); n > 1 {
		t.Errorf("%d commit rows for the one fetched commit", n)
	}
}

func (f *historyFixture) requireFetchRefused(t *testing.T, final models.FetchBranchJob, branchID, message string, plain error) {
	t.Helper()
	if final.Status != fetchJobStatusFailed || final.ErrorMessage != plain.Error() {
		t.Errorf("fetch job = %q %q, want failed with %q", final.Status, final.ErrorMessage, plain)
	}
	branch := f.branch(t, branchID)
	if branch.Status != branchStatusFetchFailed || branch.ErrorMessage != plain.Error() || branch.HeadCommitID != "" {
		t.Errorf("branch = %q %q head %q, want fetch_failed with %q and no head", branch.Status, branch.ErrorMessage, branch.HeadCommitID, plain)
	}
	if n := f.commitRowsWithMessage(t, message); n != 0 {
		t.Errorf("%d commit rows left by the refused fetch", n)
	}
}

func TestHistoryFetch_AFetchWithTooLittleRoomMovesOldRowsAndCompletes(t *testing.T) {
	message := historyBigMessage()
	f, req := historyFetchFixture(t, message)
	f.leaveNoFreeRoom(t)

	final := f.fetch(t, req)

	f.requireFetched(t, final, req.BranchID, message)
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file, so the fetch was never short of room")
	}
}

func TestHistoryFetch_AFetchIntoARepositoryAtItsCapIsTaken(t *testing.T) {
	f, req := historyFetchFixture(t, "small")
	f.fillUntilRefused(t)

	final := f.fetch(t, req)

	f.requireFetched(t, final, req.BranchID, "small")
}

type commitCountingLocker struct {
	inner    RefLocker
	rows     func() int
	watching atomic.Bool
	sections atomic.Int32
	adding   atomic.Int32
}

func (l *commitCountingLocker) WithMergeLock(ctx context.Context, fn func() error) error {
	return l.inner.WithMergeLock(ctx, func() error {
		if !l.watching.Load() {
			return fn()
		}
		l.sections.Add(1)
		before := l.rows()
		err := fn()
		if l.rows() > before {
			l.adding.Add(1)
		}
		return err
	})
}

func TestHistoryFetch_TheMergeLockIsNotHeldWhileTheFetchedCommitsAreWritten(t *testing.T) {
	var locker *commitCountingLocker
	f, req := historyFetchFixture(t, historyBigMessage(), func(rf *RepoFile, m *gitManager) {
		locker = &commitCountingLocker{inner: m.locker, rows: func() int {
			var n int
			if err := rf.sql.QueryRow("SELECT count(*) FROM main." + m.tables.Commits).Scan(&n); err != nil {
				t.Errorf("count commits: %v", err)
			}
			return n
		}}
		m.locker = locker
	})
	f.leaveNoFreeRoom(t)
	locker.watching.Store(true)

	final := f.fetch(t, req)

	if final.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	waitTransport(t, "the move under the lock", func() (bool, string) { return locker.sections.Load() > 0, "no section" })
	if n := locker.adding.Load(); n != 0 {
		t.Errorf("%d locked sections added commit rows, so the lock was held over the walk", n)
	}
}

func TestHistoryFetch_AFetchThatCannotBeTakenFailsInPlainWordsAndCanBeAskedAgain(t *testing.T) {
	message := historyMessageOf(historyTooBigToFitBytes)
	f, req := historyFetchFixture(t, message)
	f.leaveRoomOnlyForSmallRows(t)

	final := f.fetch(t, req)

	f.requireFetchRefused(t, final, req.BranchID, message, ErrRepositoryFull)
	assertNamesNothingOfTheMove(t, "fetch job answer", final.ErrorMessage)
	f.capPagesAt(t, historyTooBigToFitBytes)
	f.requireFetched(t, f.fetch(t, req), req.BranchID, message)
}

func TestHistoryFetch_AFetchRefusedBeforeItStartsAnswersInPlainWords(t *testing.T) {
	f, req := historyFetchFixture(t, "small")
	query := "UPDATE " + f.tables.Branches + " SET name = ? WHERE id = ?"
	if _, err := f.rf.sql.Exec(query, historyMessageOf(historyTooBigToFitBytes), req.BranchID); err != nil {
		t.Fatalf("lengthen branch name: %v", err)
	}
	f.leaveRoomOnlyForSmallRows(t)

	_, err := f.rf.FetchBranch(context.Background(), req)

	if !errors.Is(err, ErrRepositoryFull) {
		t.Fatalf("FetchBranch = %v, want ErrRepositoryFull", err)
	}
	assertNamesNothingOfTheMove(t, "FetchBranch answer", err.Error())
	if status := f.branch(t, req.BranchID).Status; status != branchStatusStub {
		t.Errorf("branch status = %q, want it left as %q", status, branchStatusStub)
	}
}

func TestHistoryFetch_ARefusedRowFailsTheWholeFetch(t *testing.T) {
	for name, trigger := range map[string]func(tableSet) string{
		"the branch head": func(tables tableSet) string {
			return "BEFORE UPDATE OF head_commit_id ON " + tables.Branches
		},
		"the tree of the tip commit": func(tables tableSet) string { return "BEFORE UPDATE OF tree_id ON " + tables.Commits },
		"a folder link":              func(tables tableSet) string { return "BEFORE INSERT ON " + tables.TreeSubtrees },
	} {
		t.Run(name, func(t *testing.T) {
			f, req := historyFetchFixture(t, "refused row")
			statement := "CREATE TRIGGER refuse_row " + trigger(f.tables) + " BEGIN SELECT RAISE(ABORT, 'database row refused by test'); END"
			if _, err := f.rf.sql.Exec(statement); err != nil {
				t.Fatalf("create trigger: %v", err)
			}

			final := f.fetch(t, req)

			f.requireFetchRefused(t, final, req.BranchID, "refused row", ErrRepositoryUnreadable)
		})
	}
}

func blockTemporaryFolder(t *testing.T) string {
	t.Helper()
	blocked := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv("TMPDIR", blocked)
	return blocked
}

func TestHistoryFetch_AFetchWithNoPlaceForItsCopyNamesNoFolder(t *testing.T) {
	f, req := historyFetchFixture(t, "small")
	blocked := blockTemporaryFolder(t)

	final := f.fetch(t, req)

	if final.Status != fetchJobStatusFailed {
		t.Fatalf("fetch status = %q, want failed", final.Status)
	}
	assertWordAbsent(t, "fetch job answer", final.ErrorMessage, blocked)
	assertWordAbsent(t, "branch answer", f.branch(t, req.BranchID).ErrorMessage, blocked)
}
