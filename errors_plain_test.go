package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
	"github.com/aosanya/mwanachama-backend-shared/dispatch"
)

var plainErrorForbiddenWords = []string{"repo.db", "database", "objects", "history", "segment", "40", "mb", "limit", "convert", "folder", "file"}

type refusingWriteManager struct {
	GitManager
	refusal error
}

func (m refusingWriteManager) WriteFile(context.Context, WriteFileRequest) (models.Commit, error) {
	return models.Commit{}, fmt.Errorf("WriteFile: %w", m.refusal)
}

func writeFileAnswer(t *testing.T, refusal error) (int, string) {
	t.Helper()
	s, err := Operations()
	if err != nil {
		t.Fatalf("Operations: %v", err)
	}
	routes, err := dispatch.Dispatch(s, dispatch.Deps{Manager: refusingWriteManager{refusal: refusal}, Errors: Sentinels()})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	mux := http.NewServeMux()
	for _, route := range routes {
		mux.HandleFunc(route.Pattern(""), route.Handler)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, s.Base+"/branches/b1/files", strings.NewReader(`{"path":"a.txt","content":"a"}`)))
	return rec.Code, rec.Body.String()
}

func assertPlainErrorNamesNothingOfTheSplit(t *testing.T, where, answer string) {
	t.Helper()
	for _, word := range plainErrorForbiddenWords {
		if strings.Contains(strings.ToLower(answer), word) {
			t.Errorf("%s names %q of the repository split: %q", where, word, answer)
		}
	}
}

func TestAFullRepositoryAnswers507AndNamesNothingOfTheSplit(t *testing.T) {
	status, body := writeFileAnswer(t, ErrRepositoryFull)
	if status != http.StatusInsufficientStorage {
		t.Errorf("write into a full repository answered %d, want 507", status)
	}
	assertPlainErrorNamesNothingOfTheSplit(t, "the write answer", body)
	assertPlainErrorNamesNothingOfTheSplit(t, "ErrRepositoryFull", ErrRepositoryFull.Error())
	assertPlainErrorNamesNothingOfTheSplit(t, "the push answer", pushFailureMessage(fmt.Errorf("record push: %w", ErrRepositoryFull)))
}

func TestARepositoryNotYetWrittenAgainNamesNothingOfTheSplit(t *testing.T) {
	status, body := writeFileAnswer(t, ErrRepositoryMustBeConverted)
	if status < 500 {
		t.Errorf("write into a repository not yet written again answered %d, want a server-side status", status)
	}
	assertPlainErrorNamesNothingOfTheSplit(t, "the write answer", body)
	assertPlainErrorNamesNothingOfTheSplit(t, "ErrRepositoryMustBeConverted", ErrRepositoryMustBeConverted.Error())
	assertPlainErrorNamesNothingOfTheSplit(t, "the push answer", pushFailureMessage(fmt.Errorf("record push: %w", ErrRepositoryMustBeConverted)))
	if !errors.Is(fmt.Errorf("read: %w", ErrRepositoryMustBeConverted), ErrRepositoryMustBeConverted) {
		t.Errorf("ErrRepositoryMustBeConverted is no longer found by errors.Is")
	}
}
