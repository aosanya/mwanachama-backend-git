package mwanachamagit

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	objectRowOverheadBytes = 512
	objectOverflowDivisor  = 256
	beginImmediateSQL      = "BEGIN IMMEDIATE"
	commitSQL              = "COMMIT"
	rollbackSQL            = "ROLLBACK"
)

func objectFootprint(size int) int64 {
	return int64(size) + int64(size)/objectOverflowDivisor + objectRowOverheadBytes
}

func (s *ObjectStore) Put(sha, kind string, data []byte) error {
	key, err := parseObjectSHA(sha)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRepoDatabase(); err != nil {
		return err
	}
	if err := s.refreshSegments(); err != nil {
		return err
	}
	stored, err := s.holds(key)
	if err != nil || stored {
		return err
	}
	for {
		active, db, err := s.activeFile()
		if err != nil {
			return err
		}
		used, err := usedDatabaseBytes(db)
		if err != nil {
			return err
		}
		if used+s.footprint(fitBasisBytes(data)) <= s.maxFileBytes {
			err = insertObject(db, key, kind, data)
			if err == nil {
				return s.recordWrite(active, db, key)
			}
			if !databaseIsFull(err) {
				return fmt.Errorf("put %s: %w", sha, err)
			}
		}
		if err := s.rollOver(active, db); err != nil {
			return fmt.Errorf("put %s: %w", sha, err)
		}
	}
}

func (s *ObjectStore) activeFile() (*objectSegmentRow, *sql.DB, error) {
	if len(s.segments) == 0 {
		return s.startFile(firstObjectsFileNumber, nil)
	}
	active := s.segments[len(s.segments)-1]
	db, err := s.fileHandle(active)
	return active, db, err
}

func (s *ObjectStore) startFile(number int, sealing *objectSegmentRow) (*objectSegmentRow, *sql.DB, error) {
	db, err := s.createObjectsFile(number)
	if err != nil {
		return nil, nil, err
	}
	row := newObjectSegmentRow(number)
	tx, err := s.repo.Begin()
	if err != nil {
		return nil, nil, err
	}
	if sealing != nil {
		if err := saveSegment(tx, sealing); err != nil {
			_ = tx.Rollback()
			return nil, nil, err
		}
	}
	if err := saveSegment(tx, row); err != nil {
		_ = tx.Rollback()
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	s.segments = append(s.segments, row)
	return row, db, nil
}

func (s *ObjectStore) rollOver(active *objectSegmentRow, db *sql.DB) error {
	count, err := countObjects(db)
	if err != nil {
		return err
	}
	if count == 0 {
		return hiddenStorageFailure(ErrFileTooLarge, fmt.Errorf("%w in %s", ErrObjectTooLarge, s.dir))
	}
	used, err := usedDatabaseBytes(db)
	if err != nil {
		return err
	}
	sealed := *active
	sealed.objectCount, sealed.bytes, sealed.sealed = count, used, true
	if _, _, err := s.startFile(active.number+1, &sealed); err != nil {
		return err
	}
	*active = sealed
	s.dropHandle(active.number)
	return nil
}

func (s *ObjectStore) recordWrite(active *objectSegmentRow, db *sql.DB, key []byte) error {
	ctx := context.Background()
	conn, err := s.repo.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, beginImmediateSQL); err != nil {
		return err
	}
	updated, err := s.grownSegment(ctx, conn, active, db, key)
	if err != nil {
		_, _ = conn.ExecContext(ctx, rollbackSQL)
		return err
	}
	if _, err := conn.ExecContext(ctx, commitSQL); err != nil {
		return err
	}
	*active = *updated
	return nil
}

func (s *ObjectStore) grownSegment(ctx context.Context, conn *sql.Conn, active *objectSegmentRow, db *sql.DB, key []byte) (*objectSegmentRow, error) {
	stored, err := loadSegment(ctx, conn, active.number)
	if err != nil {
		return nil, err
	}
	count, err := countObjects(db)
	if err != nil {
		return nil, err
	}
	used, err := usedDatabaseBytes(db)
	if err != nil {
		return nil, err
	}
	bloom, err := grownBloom(stored.bloom, db, count, key)
	if err != nil {
		return nil, err
	}
	updated := *stored
	updated.objectCount, updated.bytes, updated.bloom = count, used, bloom
	if err := saveSegment(connWriter{ctx: ctx, conn: conn}, &updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

func grownBloom(current *objectBloom, db *sql.DB, count int64, key []byte) (*objectBloom, error) {
	if count <= current.capacity() {
		next := objectBloomFromBytes(append([]byte(nil), current.bits...))
		next.add(key)
		return next, nil
	}
	capacity := current.capacity()
	for capacity < count {
		capacity *= 2
	}
	shas, err := listObjectShas(db)
	if err != nil {
		return nil, err
	}
	next := newObjectBloom(capacity)
	for _, sha := range shas {
		next.add(sha)
	}
	return next, nil
}
