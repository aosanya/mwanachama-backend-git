package mwanachamagit

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
)

const (
	shaBytes             = 20
	shaHexLength         = shaBytes * 2
	createObjectTableSQL = `CREATE TABLE IF NOT EXISTS object (
		id INTEGER PRIMARY KEY,
		sha BLOB NOT NULL UNIQUE,
		kind TEXT NOT NULL,
		size INTEGER NOT NULL,
		data BLOB NOT NULL)`
	insertObjectSQL     = `INSERT OR IGNORE INTO object (sha, kind, size, data) VALUES (?, ?, ?, ?)`
	selectObjectSQL     = `SELECT kind, size, data FROM object WHERE sha = ?`
	existsObjectSQL     = `SELECT 1 FROM object WHERE sha = ?`
	selectObjectSizeSQL = `SELECT size FROM object WHERE sha = ?`
	countObjectsSQL     = `SELECT count(*) FROM object`
	selectAllShasSQL    = `SELECT sha FROM object`
)

func parseObjectSHA(sha string) ([]byte, error) {
	if len(sha) != shaHexLength {
		return nil, fmt.Errorf("sha %q is not %d hex characters", sha, shaHexLength)
	}
	raw, err := hex.DecodeString(sha)
	if err != nil {
		return nil, fmt.Errorf("sha %q is not hex: %w", sha, err)
	}
	return raw, nil
}

func (s *ObjectStore) maxFilePages() int64 {
	return s.maxFileBytes / repoFilePageBytes
}

func (s *ObjectStore) createObjectsFile(number int) (*sql.DB, error) {
	db, err := openObjectstoreDatabase(ObjectsFilePath(s.dir, number), objectstoreModeCreate, s.maxFilePages())
	if err != nil {
		return nil, repositoryUnreadable(fmt.Errorf("create objects file %d in %s: %w", number, s.dir, err))
	}
	if err := createObjectTables(db); err != nil {
		_ = db.Close()
		return nil, repositoryUnreadable(fmt.Errorf("create objects file %d in %s: %w", number, s.dir, err))
	}
	s.files[number] = db
	return db, nil
}

func (s *ObjectStore) requireObjectsFile(number int) error {
	path := ObjectsFilePath(s.dir, number)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			s.dropHandle(number)
			return repositoryUnreadable(fmt.Errorf("%w: %s", ErrObjectsFileMissing, path))
		}
		return err
	}
	return nil
}

func (s *ObjectStore) dropHandle(number int) {
	if db, ok := s.files[number]; ok {
		_ = db.Close()
		delete(s.files, number)
	}
}

func (s *ObjectStore) fileHandle(segment *objectSegmentRow) (*sql.DB, error) {
	if err := s.requireObjectsFile(segment.number); err != nil {
		return nil, err
	}
	if db, ok := s.files[segment.number]; ok {
		return db, nil
	}
	mode := objectstoreModeReadWrite
	if segment.sealed {
		mode = objectstoreModeReadOnly
	}
	db, err := openObjectstoreDatabase(ObjectsFilePath(s.dir, segment.number), mode, s.maxFilePages())
	if err != nil {
		return nil, repositoryUnreadable(fmt.Errorf("open objects file %d in %s: %w", segment.number, s.dir, err))
	}
	if mode == objectstoreModeReadWrite {
		if err := createObjectTables(db); err != nil {
			_ = db.Close()
			return nil, repositoryUnreadable(fmt.Errorf("open objects file %d in %s: %w", segment.number, s.dir, err))
		}
	}
	s.files[segment.number] = db
	return db, nil
}

func createObjectTables(db *sql.DB) error {
	if _, err := db.Exec(createObjectTableSQL); err != nil {
		return err
	}
	_, err := db.Exec(createFullTextTableSQL)
	return err
}

func countObjects(db *sql.DB) (int64, error) {
	var count int64
	err := db.QueryRow(countObjectsSQL).Scan(&count)
	return count, err
}

func listObjectShas(db *sql.DB) ([][]byte, error) {
	rows, err := db.Query(selectAllShasSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var sha []byte
		if err := rows.Scan(&sha); err != nil {
			return nil, err
		}
		out = append(out, sha)
	}
	return out, rows.Err()
}
