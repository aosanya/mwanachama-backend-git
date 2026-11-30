package mwanachamagit

import (
	"database/sql"
	"errors"
	"fmt"
)

func (s *ObjectStore) Get(sha string) (StoredObject, error) {
	key, err := parseObjectSHA(sha)
	if err != nil {
		return StoredObject{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRepoDatabase(); err != nil {
		return StoredObject{}, err
	}
	var found StoredObject
	ok, err := s.eachCandidate(key, func(db *sql.DB) (bool, error) {
		row := db.QueryRow(selectObjectSQL, key)
		err := row.Scan(&found.Kind, &found.Size, &found.Data)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return StoredObject{}, err
	}
	if !ok {
		return StoredObject{}, fmt.Errorf("%w: %s", ErrObjectNotFound, sha)
	}
	return found, nil
}

func (s *ObjectStore) holds(key []byte) (bool, error) {
	return s.eachCandidate(key, func(db *sql.DB) (bool, error) {
		var present int
		err := db.QueryRow(existsObjectSQL, key).Scan(&present)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
}

func (s *ObjectStore) eachCandidate(key []byte, visit func(*sql.DB) (bool, error)) (bool, error) {
	for i := len(s.segments) - 1; i >= 0; i-- {
		segment := s.segments[i]
		if !segment.bloom.maybe(key) {
			continue
		}
		db, err := s.fileHandle(segment)
		if err != nil {
			return false, err
		}
		done, err := visit(db)
		if err != nil || done {
			return done, err
		}
	}
	return false, nil
}
