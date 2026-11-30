package mwanachamagit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	oversizedFileBytes = fileLimitBytes + 1<<20
	thinBaseFileBytes  = 8 << 20
	oversizedFileName  = "huge.bin"
	pushFileMessage    = "over the 32 MiB limit"
)

func writeZeroFile(t *testing.T, dir, name string, size int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func commitZeroFile(t *testing.T, dir, name string, size int) string {
	t.Helper()
	writeZeroFile(t, dir, name, size)
	transportGit(t, dir, "add", name)
	transportGit(t, dir, "commit", "-m", "zeros "+name)
	return transportGit(t, dir, "rev-parse", "HEAD")
}

func requireNoBranchNamed(t *testing.T, s fileGitServer, name string) {
	t.Helper()
	if _, err := s.rf.GetBranchByName(context.Background(), s.repo, name); err == nil {
		t.Errorf("a branch row named %q exists", name)
	}
}

func TestFileLimitPush_ASmallPackThatInflatesPastThirtyTwoMiBIsRefusedAndNothingMoves(t *testing.T) {
	s := newFileGitServer(t)
	m := transportManager(t, s.rf)
	blobsBefore := countRows(t, m, m.tables.Blobs)
	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "big")
	commitZeroFile(t, work, oversizedFileName, oversizedFileBytes)

	out, err := transportGitMayFail(work, "push", "origin", "big")

	if err == nil {
		t.Fatalf("a push of a %d MiB file was accepted:\n%s", oversizedFileBytes>>20, out)
	}
	if !strings.Contains(out, pushFileMessage) {
		t.Errorf("the refusal did not reach the git client:\n%s", out)
	}
	requireNoBranchNamed(t, s, "big")
	if got := countRows(t, m, m.tables.Blobs); got != blobsBefore {
		t.Errorf("blob rows = %d, want %d: the refused push stored something", got, blobsBefore)
	}
	fresh := s.clone(t)
	if _, err := os.Stat(filepath.Join(fresh, oversizedFileName)); err == nil {
		t.Error("the refused file is visible in a new clone")
	}
}

func TestFileLimitPush_ADeltaThatGrowsAFilePastThirtyTwoMiBIsRefusedAndNothingMoves(t *testing.T) {
	s := newFileGitServer(t)
	main, err := s.rf.GetBranchByName(context.Background(), s.repo, "main")
	if err != nil {
		t.Fatalf("GetBranchByName main: %v", err)
	}
	m := transportManager(t, s.rf)
	blobsBefore := countRows(t, m, m.tables.Blobs)
	growth := newGrowthPush(t, main.SHA)

	statuses := sendRawPack(t, s.url, growth.commit, growth.pack)

	if statuses["refs/heads/grow"] == "ok" || !strings.Contains(statuses["refs/heads/grow"], pushFileMessage) {
		t.Errorf("statuses = %v, want a refusal carrying %q", statuses, pushFileMessage)
	}
	requireNoBranchNamed(t, s, "grow")
	if got := countRows(t, m, m.tables.Blobs); got != blobsBefore {
		t.Errorf("blob rows = %d, want %d: the refused push stored something", got, blobsBefore)
	}
}

func TestFileLimitPush_AFileUnderThirtyTwoMiBIsStillAccepted(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	transportGit(t, work, "checkout", "-b", "fits")
	tip := commitZeroFile(t, work, "fits.bin", thinBaseFileBytes)

	transportGit(t, work, "push", "origin", "fits")

	fresh := s.clone(t, "--branch", "fits")
	if got := transportGit(t, fresh, "rev-parse", "HEAD"); got != tip {
		t.Errorf("clone HEAD = %s, want %s", got, tip)
	}
}

func oversizedSource(t *testing.T, defaultBranchHoldsIt bool) string {
	t.Helper()
	transportRequireGit(t)
	bare := filepath.Join(t.TempDir(), "source.git")
	transportGit(t, t.TempDir(), "init", "--bare", "-b", "main", bare)
	work := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	transportGit(t, work, "init", "-b", "main")
	transportGit(t, work, "remote", "add", "origin", bare)
	transportCommit(t, work, "a.txt", "alpha\n", "first")
	if defaultBranchHoldsIt {
		commitZeroFile(t, work, oversizedFileName, oversizedFileBytes)
		transportGit(t, work, "push", "origin", "main")
		return bare
	}
	transportGit(t, work, "push", "origin", "main")
	transportGit(t, work, "checkout", "-b", "big")
	commitZeroFile(t, work, oversizedFileName, oversizedFileBytes)
	transportGit(t, work, "push", "origin", "big")
	return bare
}

func TestFileLimitImport_ADefaultBranchHoldingAFileOverThirtyTwoMiBFailsTheImportAndCreatesNothing(t *testing.T) {
	source := oversizedSource(t, true)
	rf, m := newEmptyTransportFile(t)
	ctx := context.Background()

	job, err := rf.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: source, DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	final := waitImportDone(t, rf, job.ID)

	if final.Status != importStatusFailed {
		t.Fatalf("import status = %q, want failed", final.Status)
	}
	if !strings.Contains(final.ErrorMessage, pushFileMessage) || !strings.Contains(final.ErrorMessage, oversizedFileName) {
		t.Errorf("error message = %q, want the file name and %q", final.ErrorMessage, pushFileMessage)
	}
	if got := countRows(t, m, m.tables.Repositories); got != 0 {
		t.Errorf("repository rows = %d, want 0", got)
	}
	if got := countRows(t, m, m.tables.Branches); got != 0 {
		t.Errorf("branch rows = %d, want 0", got)
	}
}

func TestFileLimitFetch_ABranchHoldingAFileOverThirtyTwoMiBFailsTheFetchAndKeepsNoHead(t *testing.T) {
	source := oversizedSource(t, false)
	rf, m := newEmptyTransportFile(t)
	ctx := context.Background()
	job, err := rf.ImportRepo(ctx, ImportRepoRequest{Name: "imported", SourceURL: source, DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	if final := waitImportDone(t, rf, job.ID); final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	repo, err := rf.GetRepositoryByName(ctx, "imported")
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	big, err := rf.GetBranchByName(ctx, repo.ID, "big")
	if err != nil {
		t.Fatalf("GetBranchByName big: %v", err)
	}

	fetch, err := rf.FetchBranch(ctx, FetchBranchRequest{RepoID: repo.ID, BranchID: big.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	final := waitFetchJobDone(t, rf, fetch.ID)

	if final.Status != fetchJobStatusFailed {
		t.Fatalf("fetch status = %q, want failed", final.Status)
	}
	if !strings.Contains(final.ErrorMessage, pushFileMessage) || !strings.Contains(final.ErrorMessage, oversizedFileName) {
		t.Errorf("error message = %q, want the file name and %q", final.ErrorMessage, pushFileMessage)
	}
	var row models.Branch
	if err := m.db.Table(m.tables.Branches).Where("id = ?", big.ID).First(&row).Error; err != nil {
		t.Fatalf("read branch: %v", err)
	}
	if row.Status != branchStatusFetchFailed || row.HeadCommitID != "" {
		t.Errorf("branch status = %q, head = %q, want fetch_failed and no head", row.Status, row.HeadCommitID)
	}
}
