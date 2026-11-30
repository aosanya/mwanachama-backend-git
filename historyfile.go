package mwanachamagit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	historyFileNamePattern  = "history-%04d.db"
	firstHistoryFileNumber  = 1
	createHistorySegmentSQL = `CREATE TABLE IF NOT EXISTS history_segment (
		number INTEGER PRIMARY KEY,
		row_count INTEGER NOT NULL,
		bytes INTEGER NOT NULL,
		sealed INTEGER NOT NULL,
		pending INTEGER NOT NULL,
		vacuum_due INTEGER NOT NULL)`
	saveHistorySegmentSQL = `INSERT INTO history_segment (number, row_count, bytes, sealed, pending, vacuum_due)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(number) DO UPDATE SET
			row_count = excluded.row_count,
			bytes = excluded.bytes,
			sealed = excluded.sealed,
			pending = excluded.pending,
			vacuum_due = excluded.vacuum_due`
	loadHistorySegmentsSQL = `SELECT number, row_count, bytes, sealed, pending, vacuum_due FROM history_segment ORDER BY number`
	historyIndexDDLSQL     = `SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND tbl_name IN (?, ?, ?, ?, ?) ORDER BY type DESC, name`
)

var ErrHistoryFileMissing = errors.New("history file is missing")

type historySegment struct {
	number    int
	rowCount  int64
	bytes     int64
	sealed    bool
	pending   bool
	vacuumDue bool
}

type historyQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func HistoryFilePath(dir string, number int) string {
	return filepath.Join(dir, fmt.Sprintf(historyFileNamePattern, number))
}

func createHistorySegmentTable(db *sql.DB) error {
	_, err := db.Exec(createHistorySegmentSQL)
	return err
}

func saveHistorySegmentRow(w segmentWriter, s historySegment) error {
	_, err := w.Exec(saveHistorySegmentSQL, s.number, s.rowCount, s.bytes, s.sealed, s.pending, s.vacuumDue)
	return err
}

func loadHistorySegments(ctx context.Context, q historyQueryer) ([]historySegment, error) {
	rows, err := q.QueryContext(ctx, loadHistorySegmentsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []historySegment
	for rows.Next() {
		var s historySegment
		if err := rows.Scan(&s.number, &s.rowCount, &s.bytes, &s.sealed, &s.pending, &s.vacuumDue); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func historyIndexTables(t tableSet) []string {
	return []string{t.Commits, t.CommitParents, t.Trees, t.TreeBlobs, t.TreeSubtrees}
}

func historyIndexDDL(ctx context.Context, q historyQueryer, t tableSet) ([]string, error) {
	tables := historyIndexTables(t)
	rows, err := q.QueryContext(ctx, historyIndexDDLSQL, tables[0], tables[1], tables[2], tables[3], tables[4])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ddl []string
	for rows.Next() {
		var stmt string
		if err := rows.Scan(&stmt); err != nil {
			return nil, err
		}
		ddl = append(ddl, stmt)
	}
	return ddl, rows.Err()
}

func createHistoryFile(path string, maxFileBytes int64, ddl []string) error {
	db, err := openObjectstoreDatabase(path, objectstoreModeCreate, maxFileBytes/repoFilePageBytes)
	if err != nil {
		return err
	}
	defer db.Close()
	var existing int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	for _, stmt := range ddl {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func requireHistoryFile(path string) error {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return repositoryUnreadable(fmt.Errorf("%w: %s", ErrHistoryFileMissing, path))
		}
		return err
	}
	return nil
}

type historyFiles struct {
	dir               string
	maxFileBytes      int64
	mu                sync.Mutex
	readers           map[int]*gorm.DB
	stayedOverAtBytes atomic.Int64
}

func newHistoryFiles(dir string) *historyFiles {
	return &historyFiles{dir: dir, maxFileBytes: historyFileMaxBytes, readers: map[int]*gorm.DB{}}
}

func (h *historyFiles) path(number int) string { return HistoryFilePath(h.dir, number) }

func (h *historyFiles) moveIsDue(size int64) bool {
	if size < repoDatabaseMoveAtBytes {
		h.stayedOverAtBytes.Store(0)
		return false
	}
	stayed := h.stayedOverAtBytes.Load()
	return stayed == 0 || size >= stayed+historyMoveAgainAfterBytes
}

func (h *historyFiles) noteSizeAfterMove(size int64) {
	if size < repoDatabaseMoveAtBytes {
		size = 0
	}
	h.stayedOverAtBytes.Store(size)
}

func (h *historyFiles) numbers(ctx context.Context, repo *gorm.DB) ([]int, error) {
	var numbers []int
	err := repo.WithContext(ctx).Raw("SELECT number FROM history_segment ORDER BY number DESC").Scan(&numbers).Error
	return numbers, err
}

func (h *historyFiles) databases(ctx context.Context, repo *gorm.DB) ([]*gorm.DB, error) {
	numbers, err := h.numbers(ctx, repo)
	if err != nil || len(numbers) == 0 {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*gorm.DB, 0, len(numbers))
	for _, number := range numbers {
		db, err := h.reader(number)
		if err != nil {
			return nil, err
		}
		out = append(out, db.WithContext(ctx))
	}
	return out, nil
}

func (h *historyFiles) reader(number int) (*gorm.DB, error) {
	path := h.path(number)
	if err := requireHistoryFile(path); err != nil {
		h.dropReader(number)
		return nil, err
	}
	if db, ok := h.readers[number]; ok {
		return db, nil
	}
	handle, err := openObjectstoreDatabase(path, objectstoreModeReadOnly, h.maxFileBytes/repoFilePageBytes)
	if err != nil {
		return nil, repositoryUnreadable(fmt.Errorf("open history file %d in %s: %w", number, h.dir, err))
	}
	db, err := gorm.Open(&sqlite.Dialector{Conn: handle}, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		_ = handle.Close()
		return nil, repositoryUnreadable(fmt.Errorf("open history file %d in %s: %w", number, h.dir, err))
	}
	h.readers[number] = db
	return db, nil
}

func (h *historyFiles) dropReader(number int) {
	if db, ok := h.readers[number]; ok {
		if handle, err := db.DB(); err == nil {
			_ = handle.Close()
		}
		delete(h.readers, number)
	}
}

func (h *historyFiles) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for number := range h.readers {
		h.dropReader(number)
	}
	return nil
}
