package mwanachamagit

import (
	"errors"
	"log/slog"
	"strings"
)

var ErrRepositoryUnreadable = errors.New("the repository could not be read")

type repositoryStorageError struct {
	plain error
	cause error
}

func (e repositoryStorageError) Error() string { return e.plain.Error() }

func (e repositoryStorageError) Unwrap() []error { return []error{e.plain, e.cause} }

func hiddenStorageFailure(plain, cause error) error {
	var already repositoryStorageError
	if errors.As(cause, &already) {
		return already
	}
	slog.Default().Error("a repository store failed; the caller was told the plain text",
		"error", cause.Error(), "reply", plain.Error())
	return repositoryStorageError{plain: plain, cause: cause}
}

var ErrRepositoryBusy = errors.New("the repository is busy, database is locked; try again")

var repositoryBusyMarkers = []string{"database is locked", "database table is locked", "SQLITE_BUSY"}

func repositoryUnreadable(cause error) error {
	if repositoryIsBusy(cause) {
		return hiddenStorageFailure(ErrRepositoryBusy, cause)
	}
	return hiddenStorageFailure(ErrRepositoryUnreadable, cause)
}

func repositoryIsBusy(cause error) bool {
	text := cause.Error()
	for _, marker := range repositoryBusyMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
