package mwanachamagit

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestALockedRepositoryStillReadsAsBusySoTheCallerIsToldToTryAgain(t *testing.T) {
	cause := fmt.Errorf("OpenRepoFile /srv/git/agy1/r1/repo.db: open: %w", errors.New("database is locked (5) (SQLITE_BUSY)"))
	err := repositoryUnreadable(cause)
	text := err.Error()
	for _, hidden := range []string{"repo.db", "/srv/git", "objects", "segment"} {
		if strings.Contains(text, hidden) {
			t.Fatalf("answer %q names %q", text, hidden)
		}
	}
	if !errors.Is(err, ErrRepositoryBusy) || errors.Is(err, ErrRepositoryUnreadable) {
		t.Fatalf("a lock is busy, not unreadable: %v", err)
	}
}

func TestAnUnlockedFailureStaysUnreadable(t *testing.T) {
	err := repositoryUnreadable(errors.New("open /srv/git/agy1/r1/repo.db: no such file"))
	if err.Error() != ErrRepositoryUnreadable.Error() || errors.Is(err, ErrRepositoryBusy) {
		t.Fatalf("got %q", err.Error())
	}
}
