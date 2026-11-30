package mwanachamagit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

const headRaceAttemptsCeiling = 100

type switchableLocker struct {
	inner RefLocker
	open  atomic.Bool
}

func (l *switchableLocker) WithMergeLock(ctx context.Context, fn func() error) error {
	if l.open.Load() {
		return fn()
	}
	return l.inner.WithMergeLock(ctx, fn)
}

func beforeHeadMoves(t *testing.T, m *gitManager, take func() bool, during func()) {
	t.Helper()
	err := m.db.Callback().Update().Before("gorm:begin_transaction").Register("headrace:before", func(db *gorm.DB) {
		values, ok := db.Statement.Dest.(map[string]any)
		if !ok || values["head_commit_id"] == nil {
			return
		}
		if _, inTransaction := db.Statement.ConnPool.(*sql.Tx); inTransaction || !take() {
			return
		}
		during()
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	holdAtTheNextTransactionAfterTheHeadIsRead(t, m, take, during)
}

type beginHookPool struct {
	gorm.ConnPool
	beforeBegin func()
}

func (p *beginHookPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	p.beforeBegin()
	return p.ConnPool.(gorm.TxBeginner).BeginTx(ctx, opts)
}

func (p *beginHookPool) GetDBConn() (*sql.DB, error) {
	if db, ok := p.ConnPool.(*sql.DB); ok {
		return db, nil
	}
	return p.ConnPool.(gorm.GetDBConnector).GetDBConn()
}

func holdAtTheNextTransactionAfterTheHeadIsRead(t *testing.T, m *gitManager, take func() bool, during func()) {
	t.Helper()
	var headRead atomic.Bool
	err := m.db.Callback().Query().Before("gorm:query").Register("headrace:peek", func(db *gorm.DB) {
		if db.Statement.Table == m.tables.Branches && slices.Equal(db.Statement.Selects, []string{"head_commit_id"}) {
			headRead.Store(true)
		}
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	pool := &beginHookPool{ConnPool: m.db.ConnPool, beforeBegin: func() {
		if headRead.CompareAndSwap(true, false) && take() {
			during()
		}
	}}
	m.db.ConnPool = pool
	m.db.Statement.ConnPool = pool
}

func beforeNextHeadMove(t *testing.T, m *gitManager, during func()) (arm func(), mustHaveRun func()) {
	t.Helper()
	var armed atomic.Bool
	beforeHeadMoves(t, m, func() bool { return armed.CompareAndSwap(true, false) }, during)
	return func() { armed.Store(true) }, func() {
		t.Helper()
		if armed.Load() {
			t.Fatalf("the held change never moved the branch head")
		}
	}
}

func assertBranchKeeps(t *testing.T, manager GitManager, branchID string, shas ...string) {
	t.Helper()
	entries, err := manager.Log(context.Background(), branchID, LogFilter{})
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	reachable := map[string]bool{}
	var messages []string
	for _, entry := range entries {
		reachable[entry.SHA] = true
		messages = append(messages, strings.TrimSpace(entry.Message))
	}
	for _, sha := range shas {
		if !reachable[sha] {
			t.Errorf("commit %s answered success and is not on the branch, which has %q", sha, messages)
		}
	}
}

func assertBranchReads(t *testing.T, manager GitManager, branchID string, files map[string]string) {
	t.Helper()
	for path, want := range files {
		blob, err := manager.ReadFile(context.Background(), branchID, path)
		if err != nil {
			t.Errorf("ReadFile %s: %v", path, err)
			continue
		}
		if blob.Content != want {
			t.Errorf("ReadFile %s = %q, want %q", path, blob.Content, want)
		}
	}
}

type pushDuringChange struct {
	server   fileGitServer
	branchID string
	work     string
	pushed   string
}

func (p pushDuringChange) run(t *testing.T, change func(context.Context) (string, error)) string {
	t.Helper()
	m := transportManager(t, p.server.rf)
	locker := &switchableLocker{inner: m.locker}
	m.locker = locker
	var pushOutput string
	var pushErr error
	arm, mustHaveRun := beforeNextHeadMove(t, m, func() {
		locker.open.Store(true)
		defer locker.open.Store(false)
		pushOutput, pushErr = transportGitMayFail(p.work, "push", "origin", "HEAD:refs/heads/topic")
	})

	arm()
	sha, err := change(context.Background())
	mustHaveRun()
	if pushErr != nil {
		t.Fatalf("push: %v\n%s", pushErr, pushOutput)
	}
	if err != nil {
		t.Fatalf("tool change: %v", err)
	}
	assertBranchKeeps(t, p.server.rf, p.branchID, p.pushed, sha)
	return sha
}

func newPushDuringChange(t *testing.T) pushDuringChange {
	t.Helper()
	s := newFileGitServer(t)
	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "topic")
	transportCommit(t, work, "notes/first.txt", "first\n", "first")
	transportGit(t, work, "push", "origin", "topic")
	topic, err := s.rf.GetBranchByName(context.Background(), s.repo, "topic")
	if err != nil {
		t.Fatalf("GetBranchByName: %v", err)
	}
	pushed := transportCommit(t, work, "notes/pushed.txt", "pushed\n", "pushed while a tool writes")
	return pushDuringChange{server: s, branchID: topic.ID, work: work, pushed: pushed}
}

func TestRepoFileHeadRace_AToolWriteThatMeetsAPushKeepsBothCommits(t *testing.T) {
	p := newPushDuringChange(t)
	p.run(t, func(ctx context.Context) (string, error) {
		commit, err := p.server.rf.WriteFile(ctx, WriteFileRequest{BranchID: p.branchID, Path: "tool.txt", Content: "tool\n"})
		return commit.SHA, err
	})
	assertBranchReads(t, p.server.rf, p.branchID, map[string]string{
		"notes/first.txt": "first\n", "notes/pushed.txt": "pushed\n", "tool.txt": "tool\n",
	})
}

func TestRepoFileHeadRace_AToolDeleteThatMeetsAPushKeepsBothCommits(t *testing.T) {
	p := newPushDuringChange(t)
	p.run(t, func(ctx context.Context) (string, error) {
		commit, err := p.server.rf.DeleteFile(ctx, DeleteFileRequest{BranchID: p.branchID, Path: "notes/first.txt"})
		return commit.SHA, err
	})
	assertBranchReads(t, p.server.rf, p.branchID, map[string]string{"notes/pushed.txt": "pushed\n"})
	if _, err := p.server.rf.ReadFile(context.Background(), p.branchID, "notes/first.txt"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("ReadFile of the deleted file: %v, want ErrFileNotFound", err)
	}
}

func TestRepoFileHeadRace_TheFirstToolWriteOnABranchThatMeetsAPushKeepsBothCommits(t *testing.T) {
	transportRequireGit(t)
	rf, repo, mainBranch := newFeatureRepo(t)
	srv := httptest.NewServer(rf.GitHTTPHandler())
	t.Cleanup(srv.Close)
	topic, err := rf.CreateBranch(context.Background(), CreateBranchRequest{RepositoryID: repo.ID, Name: "topic"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if topic.HeadCommitID != "" {
		t.Fatalf("topic already has head %q", topic.HeadCommitID)
	}
	work := t.TempDir()
	transportGit(t, work, "init", "-b", "topic")
	transportGit(t, work, "remote", "add", "origin", srv.URL)
	pushed := transportCommit(t, work, "notes/pushed.txt", "pushed\n", "pushed while a tool writes")
	server := fileGitServer{rf: rf, repo: repo.ID, main: mainBranch.ID, url: srv.URL}
	p := pushDuringChange{server: server, branchID: topic.ID, work: work, pushed: pushed}

	p.run(t, func(ctx context.Context) (string, error) {
		commit, err := rf.WriteFile(ctx, WriteFileRequest{BranchID: topic.ID, Path: "tool.txt", Content: "tool\n"})
		return commit.SHA, err
	})
	assertBranchReads(t, rf, topic.ID, map[string]string{"notes/pushed.txt": "pushed\n", "tool.txt": "tool\n"})
}

type twoHandles struct {
	first  *RepoFile
	second *RepoFile
	repoID string
	mainID string
}

func newTwoHandles(t *testing.T) twoHandles {
	t.Helper()
	path := filepath.Join(t.TempDir(), repoDatabaseName)
	first := openRepoFileForTest(t, path)
	t.Cleanup(func() { _ = first.Close() })
	ctx := context.Background()
	repo, err := first.InitRepo(ctx, CreateRepoRequest{Name: featureRepoName})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	second := openRepoFileForTest(t, path)
	t.Cleanup(func() { _ = second.Close() })
	return twoHandles{first: first, second: second, repoID: repo.ID, mainID: defaultBranchOf(t, ctx, first, repo.ID).ID}
}

func (h twoHandles) duringSecondWrites(t *testing.T, change func(context.Context) (string, error)) (heldSHA, otherSHA string, heldErr error) {
	t.Helper()
	var otherErr error
	arm, mustHaveRun := beforeNextHeadMove(t, transportManager(t, h.first), func() {
		commit, err := h.second.WriteFile(context.Background(), WriteFileRequest{BranchID: h.mainID, Path: "other.txt", Content: "other\n"})
		otherSHA, otherErr = commit.SHA, err
	})
	arm()
	heldSHA, heldErr = change(context.Background())
	mustHaveRun()
	if otherErr != nil {
		t.Fatalf("write on the second handle: %v", otherErr)
	}
	return heldSHA, otherSHA, heldErr
}

func TestRepoFileHeadRace_TwoHandlesOnOneRepositoryKeepBothWrites(t *testing.T) {
	for _, tc := range []struct {
		name    string
		earlier []featureFile
	}{
		{"on a branch with a head", []featureFile{{Path: "README.md", Content: "# widgets\n"}}},
		{"on a branch with no head yet", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTwoHandles(t)
			writeFeatureFiles(t, h.first, h.mainID, tc.earlier)
			held, other, err := h.duringSecondWrites(t, func(ctx context.Context) (string, error) {
				commit, err := h.first.WriteFile(ctx, WriteFileRequest{BranchID: h.mainID, Path: "held.txt", Content: "held\n"})
				return commit.SHA, err
			})
			if err != nil {
				t.Fatalf("write on the first handle: %v", err)
			}
			assertBranchKeeps(t, h.second, h.mainID, other, held)
			assertBranchReads(t, h.second, h.mainID, map[string]string{"held.txt": "held\n", "other.txt": "other\n"})
		})
	}
}

func TestRepoFileHeadRace_ADeleteOnOneHandleKeepsAWriteOnAnother(t *testing.T) {
	h := newTwoHandles(t)
	writeFeatureFiles(t, h.first, h.mainID, []featureFile{{Path: "README.md", Content: "# widgets\n"}, {Path: "old.txt", Content: "old\n"}})
	held, other, err := h.duringSecondWrites(t, func(ctx context.Context) (string, error) {
		commit, err := h.first.DeleteFile(ctx, DeleteFileRequest{BranchID: h.mainID, Path: "old.txt"})
		return commit.SHA, err
	})
	if err != nil {
		t.Fatalf("delete on the first handle: %v", err)
	}
	assertBranchKeeps(t, h.second, h.mainID, other, held)
	assertBranchReads(t, h.second, h.mainID, map[string]string{"README.md": "# widgets\n", "other.txt": "other\n"})
}

func TestRepoFileHeadRace_AMergeIntoABranchWithNoHeadDoesNotOverwriteAWrite(t *testing.T) {
	h := newTwoHandles(t)
	feature, err := h.first.CreateBranch(context.Background(), CreateBranchRequest{RepositoryID: h.repoID, Name: "feature"})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	writeFeatureFiles(t, h.first, feature.ID, []featureFile{{Path: "feature.txt", Content: "feature\n"}})

	_, other, mergeErr := h.duringSecondWrites(t, func(ctx context.Context) (string, error) {
		_, err := h.first.MergeBranch(ctx, feature.ID)
		return "", err
	})
	if !errors.Is(mergeErr, ErrMergeConcurrencyConflict) {
		t.Errorf("merge into a branch that gained its first commit meanwhile: %v, want ErrMergeConcurrencyConflict", mergeErr)
	}
	assertBranchKeeps(t, h.second, h.mainID, other)
	assertBranchReads(t, h.second, h.mainID, map[string]string{"other.txt": "other\n"})
}

func TestRepoFileHeadRace_AWriteBeatenOnEveryAttemptAnswersPlainly(t *testing.T) {
	h := newTwoHandles(t)
	writeFeatureFiles(t, h.first, h.mainID, []featureFile{{Path: "README.md", Content: "# widgets\n"}})
	var attempts int
	var others []string
	beforeHeadMoves(t, transportManager(t, h.first), func() bool { return attempts < headRaceAttemptsCeiling }, func() {
		attempts++
		commit, err := h.second.WriteFile(context.Background(), WriteFileRequest{
			BranchID: h.mainID, Path: "other.txt", Content: fmt.Sprintf("other %d\n", attempts),
		})
		if err != nil {
			t.Errorf("write on the second handle: %v", err)
		}
		others = append(others, commit.SHA)
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err := h.first.WriteFile(ctx, WriteFileRequest{BranchID: h.mainID, Path: "held.txt", Content: "held\n"})

	if err == nil {
		t.Fatalf("a write beaten on every one of %d attempts answered success", attempts)
	}
	if attempts < 2 || attempts >= headRaceAttemptsCeiling {
		t.Errorf("attempts = %d, want more than one and a bounded number", attempts)
	}
	if !errors.Is(err, ErrMergeConcurrencyConflict) {
		t.Errorf("error %v is not ErrMergeConcurrencyConflict", err)
	}
	const sentence = "this branch changed while your change was being saved; try again"
	if err.Error() != sentence {
		t.Errorf("error = %q, want %q", err.Error(), sentence)
	}
	status, body := writeFileAnswer(t, err)
	if status != http.StatusConflict || !strings.Contains(body, sentence) {
		t.Errorf("write route answered %d %q, want 409 with %q", status, body, sentence)
	}
	assertPlainErrorNamesNothingOfTheSplit(t, "the write answer", body)
	assertBranchKeeps(t, h.second, h.mainID, others...)
	if _, readErr := h.second.ReadFile(context.Background(), h.mainID, "held.txt"); !errors.Is(readErr, ErrFileNotFound) {
		t.Errorf("ReadFile of the refused write: %v, want ErrFileNotFound", readErr)
	}
}

func TestRepoFileHeadRace_AToolWriteThatMeetsABranchFetchKeepsBothCommits(t *testing.T) {
	imp := importTransportSource(t)
	locker := &switchableLocker{inner: imp.m.locker}
	imp.m.locker = locker
	var fetchError string
	arm, mustHaveRun := beforeNextHeadMove(t, imp.m, func() {
		locker.open.Store(true)
		defer locker.open.Store(false)
		job, err := imp.rf.FetchBranch(context.Background(), FetchBranchRequest{RepoID: imp.repo.ID, BranchID: imp.feature.ID})
		if err != nil {
			fetchError = err.Error()
			return
		}
		deadline := time.Now().Add(transportTimeout)
		for time.Now().Before(deadline) {
			status, err := imp.rf.GetFetchBranchStatus(context.Background(), job.ID)
			if err == nil && status.Status == fetchJobStatusCompleted {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		fetchError = "the fetch did not complete while the write was held"
	})

	arm()
	commit, err := imp.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: imp.feature.ID, Path: "tool.txt", Content: "tool\n"})
	mustHaveRun()
	if fetchError != "" {
		t.Fatalf("fetch: %s", fetchError)
	}
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA, commit.SHA)
	assertBranchReads(t, imp.rf, imp.feature.ID, map[string]string{"c.txt": "gamma\n", "tool.txt": "tool\n"})
}
