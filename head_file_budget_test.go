package mwanachamagit

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

const (
	headFilePadMegabytesOverTheDropPoint = 31
	headFilePadMegabytesBetweenPoints    = 25
)

func padRepoFile(t *testing.T, rf *RepoFile, megabytes int) {
	t.Helper()
	statements := []string{"CREATE TABLE IF NOT EXISTS head_file_pad (body BLOB)", "DELETE FROM head_file_pad"}
	for _, statement := range statements {
		if _, err := rf.sql.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	for i := 0; i < megabytes; i++ {
		if _, err := rf.sql.Exec("INSERT INTO head_file_pad (body) VALUES (zeroblob(1048576))"); err != nil {
			t.Fatalf("pad %d MB: %v", i+1, err)
		}
	}
	if _, err := rf.sql.Exec("VACUUM"); err != nil {
		t.Fatalf("VACUUM: %v", err)
	}
}

func headFileRowTotal(t *testing.T, m *gitManager, when string) int {
	t.Helper()
	var rows int
	if err := m.db.Raw("SELECT count(*) FROM head_file").Scan(&rows).Error; err != nil {
		t.Fatalf("%s: count head_file rows: %v", when, err)
	}
	return rows
}

func requireNoBranchKeepsRows(t *testing.T, rf *RepoFile, when string) {
	t.Helper()
	m := transportManager(t, rf)
	if rows := headFileRowTotal(t, m, when); rows != 0 {
		t.Fatalf("%s: head_file holds %d rows, want none for every branch", when, rows)
	}
	var folded int
	if err := m.db.Raw("SELECT count(*) FROM head_file_fold").Scan(&folded).Error; err != nil {
		t.Fatalf("%s: count head_file_fold rows: %v", when, err)
	}
	if folded != 0 {
		t.Fatalf("%s: head_file_fold holds %d folded paths, want none once the lists are dropped", when, folded)
	}
}

func headFileTwoBranches(t *testing.T) (*RepoFile, string, string) {
	t.Helper()
	rf, repo, main := newFeatureRepo(t)
	writeFeatureFiles(t, rf, main.ID, headFileSeed)
	topic := repoFeatureBranch(t, rf, repo, "topic", "")
	writeFeatureFiles(t, rf, topic.ID, []featureFile{{Path: "topic.md", Content: "topic\n"}})
	requireIndexed(t, rf, main.ID, "main before the file fills")
	requireIndexed(t, rf, topic.ID, "topic before the file fills")
	return rf, main.ID, topic.ID
}

func TestHeadFile_WhenTheMainFileIsNearlyFullNoBranchKeepsItsList(t *testing.T) {
	rf, main, _ := headFileTwoBranches(t)
	padRepoFile(t, rf, headFilePadMegabytesOverTheDropPoint)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "over the line.md", Content: "over\n"}})
	requireNoBranchKeepsRows(t, rf, "after a write on a nearly full file")
	if got := mergeReload(t, rf, main); got.HeadCommitID == "" {
		t.Fatalf("the write on a nearly full file left main without a head")
	}
	assertBranchReads(t, rf, main, map[string]string{"over the line.md": "over\n", "README.md": "# widgets\n"})
}

func TestHeadFile_AListIsKeptAgainOnlyWellBelowTheDropPoint(t *testing.T) {
	rf, main, topic := headFileTwoBranches(t)
	padRepoFile(t, rf, headFilePadMegabytesOverTheDropPoint)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "one.md", Content: "one\n"}})
	requireNoBranchKeepsRows(t, rf, "after the drop")

	padRepoFile(t, rf, headFilePadMegabytesBetweenPoints)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "two.md", Content: "two\n"}})
	writeFeatureFiles(t, rf, topic, []featureFile{{Path: "topic two.md", Content: "two\n"}})
	requireNoBranchKeepsRows(t, rf, "between the rebuild point and the drop point")

	padRepoFile(t, rf, 0)
	writeFeatureFiles(t, rf, main, []featureFile{{Path: "three.md", Content: "three\n"}})
	requireIndexed(t, rf, main, "main well below the drop point")
	if rows, err := headFileBranchRows(transportManager(t, rf), topic, ""); err != nil || len(rows) != 0 {
		t.Fatalf("topic before its own head moves = %v (%v), want no list until it moves", rows, err)
	}
	writeFeatureFiles(t, rf, topic, []featureFile{{Path: "topic three.md", Content: "three\n"}})
	requireIndexed(t, rf, topic, "topic after its own head moved")
}

func failInsertsIntoHeadFile(t *testing.T, m *gitManager) *atomic.Int32 {
	t.Helper()
	var refused atomic.Int32
	err := m.db.Callback().Raw().Before("gorm:raw").Register("headfile:full", func(db *gorm.DB) {
		sql := strings.ToUpper(db.Statement.SQL.String())
		if strings.Contains(sql, "INSERT") && strings.Contains(sql, "HEAD_FILE") && refused.Load() >= 0 {
			refused.Add(1)
			_ = db.AddError(errors.New("database or disk is full"))
		}
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	return &refused
}

func TestHeadFile_AFullFileWhileKeepingTheListsDropsThemAndTheWriteSucceeds(t *testing.T) {
	rf, main, _ := headFileTwoBranches(t)
	m := transportManager(t, rf)
	refused := failInsertsIntoHeadFile(t, m)
	if _, err := rf.WriteFile(context.Background(), WriteFileRequest{BranchID: main, Path: "full.md", Content: "full\n"}); err != nil {
		t.Fatalf("WriteFile on a file too full for the list: %v; want success, since the write fits without it", err)
	}
	if refused.Load() == 0 {
		t.Fatalf("the list was never written, so the full file was never met")
	}
	requireNoBranchKeepsRows(t, rf, "after the full answer")
	assertBranchReads(t, rf, main, map[string]string{"full.md": "full\n"})
}

func TestHeadFile_AFullFileThatTheWriteItselfMeetsAnswersRepositoryFullAndKeepsTheList(t *testing.T) {
	rf, main, _ := headFileTwoBranches(t)
	m := transportManager(t, rf)
	before := mergeReload(t, rf, main).HeadCommitID
	err := m.db.Callback().Update().Before("gorm:update").Register("headfile:headfull", func(db *gorm.DB) {
		values, ok := db.Statement.Dest.(map[string]any)
		if ok && values["head_commit_id"] != nil {
			_ = db.AddError(errors.New("database or disk is full"))
		}
	})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	_, writeErr := rf.WriteFile(context.Background(), WriteFileRequest{BranchID: main, Path: "refused.md", Content: "refused\n"})
	if !errors.Is(writeErr, ErrRepositoryFull) {
		t.Fatalf("WriteFile = %v, want %v", writeErr, ErrRepositoryFull)
	}
	if after := mergeReload(t, rf, main).HeadCommitID; after != before {
		t.Fatalf("the refused write moved the head from %s to %s", before, after)
	}
	requireIndexed(t, rf, main, "after the refused write")
}
