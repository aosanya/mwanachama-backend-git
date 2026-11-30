package mwanachamagit

import (
	"fmt"
	"strings"
)

const (
	repoFilePageBytes  = 4096
	repoFileMaxBytes   = 40000000
	repoFileMaxPages   = repoFileMaxBytes / repoFilePageBytes
	databaseFullSignal = "database or disk is full"

	repoDatabaseMoveAtBytes     = 30000000
	repoDatabaseMoveDownToBytes = 20000000
	historyMoveAgainAfterBytes  = 2000000
	historyFileMaxBytes         = repoFileMaxBytes
	historyProtectedDepth       = 50
)

func repoFileDSN(path string) string {
	return fmt.Sprintf("%s?_pragma=busy_timeout(%d)&_pragma=max_page_count(%d)", path, repoFileBusyTimeoutMillis, repoFileMaxPages)
}

func databaseIsFull(err error) bool {
	return err != nil && strings.Contains(err.Error(), databaseFullSignal)
}

func plainWriteError(err error) error {
	if databaseIsFull(err) {
		return ErrRepositoryFull
	}
	return err
}

func plainStoreError(cause error) error {
	if databaseIsFull(cause) {
		return hiddenStorageFailure(ErrRepositoryFull, cause)
	}
	return repositoryUnreadable(cause)
}
