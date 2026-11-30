package mwanachamagit

import (
	"context"
	"errors"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const historyLeftOverTree = "left-over-tree"

func historyImportFixture(t *testing.T, tipMessage string) (*historyFixture, ImportRepoRequest) {
	t.Helper()
	keepCloneCopiesApart(t)
	src := newTransportSource(t)
	transportGit(t, src.WorkingCopy, "checkout", "main")
	transportCommitLongMessage(t, src.WorkingCopy, "large.txt", "large\n", tipMessage)
	transportGit(t, src.WorkingCopy, "push", "origin", "main")
	rf, m := newEmptyTransportFile(t)
	f := &historyFixture{rf: rf, path: rf.Path(), tables: m.tables, commits: []models.Commit{{TreeID: historyLeftOverTree}}}
	return f, ImportRepoRequest{Name: "imported", SourceURL: src.BareDir, DefaultBranch: "main"}
}

func (f *historyFixture) importAndSettle(t *testing.T, req ImportRepoRequest) (models.ImportJob, models.Branch) {
	t.Helper()
	job, err := f.rf.ImportRepo(context.Background(), req)
	if err != nil {
		assertNamesNothingOfTheMove(t, "ImportRepo answer", err.Error())
		t.Fatalf("ImportRepo: %v", err)
	}
	final := waitImportDone(t, f.rf, job.ID)
	if final.Status != importStatusCompleted {
		t.Fatalf("import status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	repo, err := f.rf.GetRepositoryByName(context.Background(), req.Name)
	if err != nil {
		t.Fatalf("GetRepositoryByName: %v", err)
	}
	return final, branchSettled(t, transportManager(t, f.rf), repo.ID, "main")
}

func (f *historyFixture) requireImported(t *testing.T, main models.Branch) {
	t.Helper()
	if main.Status != branchStatusFetched || main.HeadCommitID == "" {
		t.Fatalf("default branch = %q (%s), head %q, want fetched with a head", main.Status, main.ErrorMessage, main.HeadCommitID)
	}
	blob, err := f.rf.ReadFile(context.Background(), main.ID, "large.txt")
	if err != nil || blob.Content != "large\n" {
		t.Errorf("ReadFile large.txt = %q, %v", blob.Content, err)
	}
	if len(f.historyFiles(t)) == 0 {
		t.Errorf("no history file, so the import was never short of room")
	}
}

func TestHistoryImport_AnImportWithTooLittleRoomMovesOldRowsAndFetchesTheDefaultBranch(t *testing.T) {
	f, req := historyImportFixture(t, historyBigMessage())
	f.leaveNoFreeRoom(t)

	_, main := f.importAndSettle(t, req)

	f.requireImported(t, main)
}

func TestHistoryImport_AnImportRefusedAtTheCapIsTakenAfterTheMove(t *testing.T) {
	f, req := historyImportFixture(t, "small")
	f.fillUntilRefused(t)
	req.Name = historyBigMessage()

	_, main := f.importAndSettle(t, req)

	f.requireImported(t, main)
}

func TestHistoryImport_AnImportThatCannotBeTakenAnswersInPlainWords(t *testing.T) {
	f, req := historyImportFixture(t, "small")
	f.leaveRoomOnlyForSmallRows(t)
	req.Name = historyMessageOf(historyTooBigToFitBytes)

	_, err := f.rf.ImportRepo(context.Background(), req)

	if !errors.Is(err, ErrRepositoryFull) {
		t.Fatalf("ImportRepo = %v, want ErrRepositoryFull", err)
	}
	assertNamesNothingOfTheMove(t, "ImportRepo answer", err.Error())
}

func TestHistoryImport_ADefaultBranchThatCannotBeTakenFailsInPlainWords(t *testing.T) {
	message := historyMessageOf(historyTooBigToFitBytes)
	f, req := historyImportFixture(t, message)
	f.leaveRoomOnlyForSmallRows(t)

	_, main := f.importAndSettle(t, req)

	if main.Status != branchStatusFetchFailed || main.ErrorMessage != ErrRepositoryFull.Error() || main.HeadCommitID != "" {
		t.Errorf("default branch = %q %q head %q, want fetch_failed with %q", main.Status, main.ErrorMessage, main.HeadCommitID, ErrRepositoryFull)
	}
	if n := f.commitRowsWithMessage(t, message); n != 0 {
		t.Errorf("%d commit rows left by the refused fetch", n)
	}
}

func TestHistoryImport_AnImportWithNoPlaceForItsCopyNamesNoFolder(t *testing.T) {
	f, req := historyImportFixture(t, "small")
	blocked := blockTemporaryFolder(t)

	job, err := f.rf.ImportRepo(context.Background(), req)
	if err != nil {
		t.Fatalf("ImportRepo: %v", err)
	}
	final := waitImportDone(t, f.rf, job.ID)

	if final.Status != importStatusFailed {
		t.Fatalf("import status = %q, want failed", final.Status)
	}
	assertWordAbsent(t, "import job answer", final.ErrorMessage, blocked)
}
