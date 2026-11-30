package mwanachamagit

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	repoDatabaseName       = "repo.db"
	objectsFileNamePattern = "objects-%04d.db"
	objectsFileMaxAttached = 10
	firstObjectsFileNumber = 1
	dataVersionSQL         = "PRAGMA data_version"
)

var (
	ErrObjectNotFound      = errors.New("object is not stored")
	ErrObjectsFileMissing  = errors.New("objects file is missing")
	ErrRepoDatabaseMissing = errors.New("repo.db is missing")
	ErrObjectTooLarge      = errors.New("object does not fit an empty objects file")
)

type StoredObject struct {
	Kind string
	Size int64
	Data []byte
}

type ObjectSegment struct {
	Number      int
	ObjectCount int64
	Bytes       int64
	Sealed      bool
}

type ObjectStore struct {
	dir          string
	maxFileBytes int64
	footprint    func(size int) int64
	mu           sync.Mutex
	repo         *sql.DB
	segments     []*objectSegmentRow
	files        map[int]*sql.DB
	seenVersion  int64
}

type ObjectStoreOption func(*ObjectStore)

func withObjectFileLimit(bytes int64) ObjectStoreOption {
	return func(s *ObjectStore) { s.maxFileBytes = bytes }
}

func withObjectFootprint(footprint func(size int) int64) ObjectStoreOption {
	return func(s *ObjectStore) { s.footprint = footprint }
}

func ObjectsFilePath(dir string, number int) string {
	return filepath.Join(dir, fmt.Sprintf(objectsFileNamePattern, number))
}

func OpenObjectStore(dir string, opts ...ObjectStoreOption) (*ObjectStore, error) {
	s := &ObjectStore{dir: dir, maxFileBytes: repoFileMaxBytes, footprint: objectFootprint, files: map[int]*sql.DB{}}
	for _, opt := range opts {
		opt(s)
	}
	if err := s.requireRepoDatabase(); err != nil {
		return nil, err
	}
	repo, err := openObjectstoreDatabase(s.repoDatabasePath(), objectstoreModeReadWrite, repoFileMaxPages)
	if err != nil {
		return nil, repositoryUnreadable(fmt.Errorf("open object store %s: %w", dir, err))
	}
	s.repo = repo
	if err := createSegmentTable(repo); err != nil {
		_ = repo.Close()
		return nil, repositoryUnreadable(fmt.Errorf("open object store %s: %w", dir, err))
	}
	if err := s.refreshSegments(); err != nil {
		_ = repo.Close()
		return nil, repositoryUnreadable(fmt.Errorf("open object store %s: %w", dir, err))
	}
	return s, nil
}

func (s *ObjectStore) refreshSegments() error {
	var version int64
	if err := s.repo.QueryRow(dataVersionSQL).Scan(&version); err != nil {
		return err
	}
	if s.segments != nil && version == s.seenVersion {
		return nil
	}
	fresh, err := loadSegments(s.repo)
	if err != nil {
		return err
	}
	s.segments = fresh
	s.seenVersion = version
	return nil
}

func (s *ObjectStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for number, db := range s.files {
		if err := db.Close(); err != nil && first == nil {
			first = err
		}
		delete(s.files, number)
	}
	if err := s.repo.Close(); err != nil && first == nil {
		first = err
	}
	return first
}

func (s *ObjectStore) Segments() ([]ObjectSegment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRepoDatabase(); err != nil {
		return nil, err
	}
	out := make([]ObjectSegment, 0, len(s.segments))
	for _, segment := range s.segments {
		out = append(out, segment.summary())
	}
	return out, nil
}

func (s *ObjectStore) repoDatabasePath() string {
	return filepath.Join(s.dir, repoDatabaseName)
}

func (s *ObjectStore) requireRepoDatabase() error {
	if _, err := os.Stat(s.repoDatabasePath()); err != nil {
		if os.IsNotExist(err) {
			return repositoryUnreadable(fmt.Errorf("%w: %s", ErrRepoDatabaseMissing, s.repoDatabasePath()))
		}
		return err
	}
	return nil
}
