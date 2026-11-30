package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

var jobErrorForbiddenWords = append([]string{"sqlite", "locked", "no such", "table", "eng_", "constraint", "sql"}, plainErrorForbiddenWords...)

func assertJobErrorIsPlain(t *testing.T, where string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error, want a refusal", where)
	}
	lower := strings.ToLower(err.Error())
	for _, word := range jobErrorForbiddenWords {
		if strings.Contains(lower, word) {
			t.Errorf("%s names %q: %q", where, word, err.Error())
		}
	}
}

func dropTable(t *testing.T, rf *RepoFile, name string) {
	t.Helper()
	if _, err := rf.sql.Exec("DROP TABLE " + name); err != nil {
		t.Fatalf("drop %s: %v", name, err)
	}
}

func TestTheBusyAnswerNamesNothingAboutStorage(t *testing.T) {
	assertJobErrorIsPlain(t, "ErrRepositoryBusy", ErrRepositoryBusy)
	cause := fmt.Errorf("OpenRepoFile /srv/git/agy1/r1/repo.db: open: %w", errors.New("database is locked (5) (SQLITE_BUSY)"))
	err := repositoryUnreadable(cause)
	assertJobErrorIsPlain(t, "the busy answer", err)
	if !errors.Is(err, ErrRepositoryBusy) || errors.Is(err, ErrRepositoryUnreadable) {
		t.Fatalf("a lock is busy, not unreadable: %v", err)
	}
}

func TestABusyRepositoryStillAnswers409TryAgainWithoutNamingStorage(t *testing.T) {
	status, body := writeFileAnswer(t, ErrRepositoryBusy)
	if status != http.StatusConflict {
		t.Errorf("a busy repository answered %d, want 409", status)
	}
	assertJobErrorIsPlain(t, "the write answer", errors.New(body))
}

func TestAFetchThatCannotReadItsBranchAnswersInPlainWords(t *testing.T) {
	rf, m := newEmptyTransportFile(t)
	dropTable(t, rf, m.tables.Branches)

	_, err := rf.FetchBranch(context.Background(), FetchBranchRequest{RepoID: "r", BranchID: "b"})

	assertJobErrorIsPlain(t, "FetchBranch", err)
}

func TestAnImportThatCannotReadItsRepositoriesAnswersInPlainWords(t *testing.T) {
	rf, m := newEmptyTransportFile(t)
	dropTable(t, rf, m.tables.Repositories)

	_, err := rf.ImportRepo(context.Background(), ImportRepoRequest{Name: "n", SourceURL: "/nowhere", DefaultBranch: "main"})

	assertJobErrorIsPlain(t, "ImportRepo", err)
}

func TestAnImportThatCannotReadItsActiveJobsAnswersInPlainWords(t *testing.T) {
	rf, m := newEmptyTransportFile(t)
	dropTable(t, rf, m.tables.ImportJobs)

	_, err := rf.ImportRepo(context.Background(), ImportRepoRequest{Name: "n", SourceURL: "/nowhere", DefaultBranch: "main"})

	assertJobErrorIsPlain(t, "ImportRepo", err)
}

func TestTheImportStatusCallAnswersInPlainWordsWhenItCannotReadTheJob(t *testing.T) {
	rf, m := newEmptyTransportFile(t)
	dropTable(t, rf, m.tables.ImportJobs)

	_, err := rf.GetImportStatus(context.Background(), "job")

	assertJobErrorIsPlain(t, "GetImportStatus", err)
}

func TestTheFetchStatusCallAnswersInPlainWordsWhenItCannotReadTheJob(t *testing.T) {
	rf, m := newEmptyTransportFile(t)
	dropTable(t, rf, m.tables.FetchBranchJobs)

	_, err := rf.GetFetchBranchStatus(context.Background(), "job")

	assertJobErrorIsPlain(t, "GetFetchBranchStatus", err)
}
