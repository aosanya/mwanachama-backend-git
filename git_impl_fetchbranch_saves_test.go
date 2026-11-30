package mwanachamagit

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

func saveWhenFetchStarts(t *testing.T, m *gitManager, save func()) {
	t.Helper()
	var taken atomic.Bool
	err := m.db.Callback().Update().Before("gorm:begin_transaction").Register("fetchsaves:before", func(db *gorm.DB) {
		values, ok := db.Statement.Dest.(map[string]any)
		if !ok || db.Statement.Table != m.tables.FetchBranchJobs || values["status"] != fetchJobStatusRunning {
			return
		}
		if taken.CompareAndSwap(false, true) {
			save()
		}
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
}

func fetchFeatureWhileSaving(t *testing.T, imp importedTransport, saves func(t *testing.T)) {
	t.Helper()
	saveWhenFetchStarts(t, imp.m, func() { saves(t) })
	job, err := imp.rf.FetchBranch(context.Background(), FetchBranchRequest{RepoID: imp.repo.ID, BranchID: imp.feature.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	final := waitFetchJobDone(t, imp.rf, job.ID)
	if final.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
}

func saveFile(t *testing.T, imp importedTransport, path, content, message string) {
	t.Helper()
	_, err := imp.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: imp.feature.ID, Path: path, Content: content, Message: message})
	if err != nil {
		t.Errorf("WriteFile %s: %v", path, err)
	}
}

func TestAFileSavedWhileABranchIsFetchedIsJoinedToTheFetchedHistory(t *testing.T) {
	imp := importTransportSource(t)

	fetchFeatureWhileSaving(t, imp, func(t *testing.T) {
		saveFile(t, imp, "tool.txt", "tool\n", "saved while fetching")
	})

	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA)
	assertBranchReads(t, imp.rf, imp.feature.ID, map[string]string{"c.txt": "gamma\n", "tool.txt": "tool\n"})
	messages := logMessagesOf(t, imp.rf, imp.feature.ID)
	if len(messages) == 0 || messages[0] != "saved while fetching" {
		t.Errorf("newest commit messages = %q, want the save on top of the fetched history", messages)
	}
}

func TestSeveralSavesWhileABranchIsFetchedAreJoinedInTheirOrder(t *testing.T) {
	imp := importTransportSource(t)

	fetchFeatureWhileSaving(t, imp, func(t *testing.T) {
		saveFile(t, imp, "notes/one.txt", "one\n", "save a")
		saveFile(t, imp, "notes/two.txt", "two\n", "save b")
		_, err := imp.rf.DeleteFile(context.Background(), DeleteFileRequest{BranchID: imp.feature.ID, Path: "notes/one.txt", Message: "delete a"})
		if err != nil {
			t.Errorf("DeleteFile: %v", err)
		}
	})

	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA)
	assertBranchReads(t, imp.rf, imp.feature.ID, map[string]string{"c.txt": "gamma\n", "notes/two.txt": "two\n"})
	if _, err := imp.rf.ReadFile(context.Background(), imp.feature.ID, "notes/one.txt"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("ReadFile of the deleted file: %v, want ErrFileNotFound", err)
	}
	messages := logMessagesOf(t, imp.rf, imp.feature.ID)
	if len(messages) < 4 || !slices.Equal(messages[:3], []string{"delete a", "save b", "save a"}) || !slices.Contains(messages[3:], "feature work") {
		t.Errorf("commit messages = %q, want the three saves in order on top of the fetched history", messages)
	}
}

func TestAFileSavedWhileABranchIsFetchedWinsOverTheFetchedFileOfTheSamePath(t *testing.T) {
	imp := importTransportSource(t)

	fetchFeatureWhileSaving(t, imp, func(t *testing.T) {
		saveFile(t, imp, "c.txt", "saved\n", "saved c")
	})

	assertBranchKeeps(t, imp.rf, imp.feature.ID, imp.src.FeatureSHA)
	assertBranchReads(t, imp.rf, imp.feature.ID, map[string]string{"c.txt": "saved\n"})
}
