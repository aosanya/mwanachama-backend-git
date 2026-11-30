package mwanachamagit

import (
	"database/sql"
	"fmt"
	"net/url"
)

const (
	objectstoreDriverName    = "sqlite"
	objectstoreModeReadOnly  = "ro"
	objectstoreModeReadWrite = "rw"
	objectstoreModeCreate    = "rwc"
	objectstoreCountPagesSQL = "PRAGMA page_count"
	objectstorePageSizeSQL   = "PRAGMA page_size"
)

func objectstoreURI(path, mode string, pragmas ...string) string {
	query := url.Values{}
	query.Add("mode", mode)
	for _, pragma := range pragmas {
		query.Add("_pragma", pragma)
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String()
}

func openObjectstoreDatabase(path, mode string, maxPages int64) (*sql.DB, error) {
	pragmas := []string{fmt.Sprintf("busy_timeout(%d)", repoFileBusyTimeoutMillis)}
	if mode != objectstoreModeReadOnly {
		pragmas = append(pragmas,
			fmt.Sprintf("page_size(%d)", repoFilePageBytes),
			fmt.Sprintf("max_page_count(%d)", maxPages))
	}
	db, err := sql.Open(objectstoreDriverName, objectstoreURI(path, mode, pragmas...))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func usedDatabaseBytes(db *sql.DB) (int64, error) {
	var pages, pageSize int64
	if err := db.QueryRow(objectstoreCountPagesSQL).Scan(&pages); err != nil {
		return 0, err
	}
	if err := db.QueryRow(objectstorePageSizeSQL).Scan(&pageSize); err != nil {
		return 0, err
	}
	return pages * pageSize, nil
}
