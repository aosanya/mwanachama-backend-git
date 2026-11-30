package mwanachamagit

import (
	"errors"
	"log/slog"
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

func repositoryUnreadable(cause error) error {
	return hiddenStorageFailure(ErrRepositoryUnreadable, cause)
}
