package mwanachamagit

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	fileRowsFileNamePattern  = "files-%04d.db"
	firstFileRowsNumber      = 1
	fileRowsSealAtBytes      = 20000000
	fileRowsRouteAtBytes     = repoDatabaseMoveAtBytes
	createFileRowsSegmentSQL = `CREATE TABLE IF NOT EXISTS file_rows_segment (
		number INTEGER PRIMARY KEY,
		row_count INTEGER NOT NULL,
		bytes INTEGER NOT NULL,
		sealed INTEGER NOT NULL)`
	saveFileRowsSegmentSQL = `INSERT INTO file_rows_segment (number, row_count, bytes, sealed)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(number) DO UPDATE SET
			row_count = excluded.row_count,
			bytes = excluded.bytes,
			sealed = excluded.sealed`
	loadFileRowsSegmentsSQL = `SELECT number, row_count, bytes, sealed FROM file_rows_segment ORDER BY number`
	fileRowsTableDDLSQL     = `SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND tbl_name = ? ORDER BY CASE type WHEN 'table' THEN 0 ELSE 1 END, name`
)

type fileRowsSegment struct {
	Number   int
	RowCount int64
	Bytes    int64
	Sealed   bool
}

type fileRowFiles struct {
	dir          string
	routeAtBytes int64
	sealAtBytes  int64
	maxFileBytes int64
	mu           sync.Mutex
	open         map[int]*gorm.DB
}

func newFileRowFiles(dir string) *fileRowFiles {
	return &fileRowFiles{
		dir:          dir,
		routeAtBytes: fileRowsRouteAtBytes,
		sealAtBytes:  fileRowsSealAtBytes,
		maxFileBytes: repoFileMaxBytes,
		open:         map[int]*gorm.DB{},
	}
}

func fileRowsFilePath(dir string, number int) string {
	return filepath.Join(dir, fmt.Sprintf(fileRowsFileNamePattern, number))
}

func openFileRowFiles(path string, handle *sql.DB) (*fileRowFiles, error) {
	if filepath.Base(path) != repoDatabaseName {
		return nil, nil
	}
	if _, err := handle.Exec(createFileRowsSegmentSQL); err != nil {
		return nil, err
	}
	return newFileRowFiles(filepath.Dir(path)), nil
}

func withFileRowFiles(files *fileRowFiles) Option {
	return func(m *gitManager) { m.fileRows = files }
}

func usedBytesOf(ctx context.Context, db *gorm.DB) (int64, error) {
	var pages, pageSize int64
	if err := db.WithContext(ctx).Raw(objectstoreCountPagesSQL).Scan(&pages).Error; err != nil {
		return 0, err
	}
	if err := db.WithContext(ctx).Raw(objectstorePageSizeSQL).Scan(&pageSize).Error; err != nil {
		return 0, err
	}
	return pages * pageSize, nil
}

func (f *fileRowFiles) segments(ctx context.Context, repo *gorm.DB) ([]fileRowsSegment, error) {
	var out []fileRowsSegment
	err := repo.WithContext(ctx).Raw(loadFileRowsSegmentsSQL).Scan(&out).Error
	return out, err
}

func (f *fileRowFiles) saveSegment(ctx context.Context, repo *gorm.DB, s fileRowsSegment) error {
	return repo.WithContext(ctx).Exec(saveFileRowsSegmentSQL, s.Number, s.RowCount, s.Bytes, s.Sealed).Error
}

func (f *fileRowFiles) newestOpenSegment(ctx context.Context, repo *gorm.DB) (fileRowsSegment, error) {
	segments, err := f.segments(ctx, repo)
	if err != nil {
		return fileRowsSegment{}, err
	}
	if len(segments) == 0 {
		return fileRowsSegment{Number: firstFileRowsNumber}, nil
	}
	newest := segments[len(segments)-1]
	if newest.Sealed {
		return fileRowsSegment{Number: newest.Number + 1}, nil
	}
	return newest, nil
}

func (f *fileRowFiles) insert(ctx context.Context, repo *gorm.DB, table string, row any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	segment, err := f.newestOpenSegment(ctx, repo)
	if err != nil {
		return err
	}
	for {
		file, err := f.writer(ctx, repo, table, segment.Number)
		if err != nil {
			return err
		}
		err = file.WithContext(ctx).Table(table).Create(row).Error
		if databaseIsFull(err) && segment.RowCount > 0 {
			segment.Sealed = true
			if err := f.saveSegment(ctx, repo, segment); err != nil {
				return err
			}
			segment = fileRowsSegment{Number: segment.Number + 1}
			continue
		}
		if err != nil {
			return plainWriteError(err)
		}
		bytes, err := usedBytesOf(ctx, file)
		if err != nil {
			return err
		}
		segment.RowCount++
		segment.Bytes = bytes
		segment.Sealed = bytes >= f.sealAtBytes
		return f.saveSegment(ctx, repo, segment)
	}
}

func (f *fileRowFiles) writer(ctx context.Context, repo *gorm.DB, table string, number int) (*gorm.DB, error) {
	if db, ok := f.open[number]; ok {
		return db, nil
	}
	var ddl []string
	if err := repo.WithContext(ctx).Raw(fileRowsTableDDLSQL, table).Scan(&ddl).Error; err != nil {
		return nil, err
	}
	path := fileRowsFilePath(f.dir, number)
	if err := createHistoryFile(path, f.maxFileBytes, ddl); err != nil {
		return nil, err
	}
	return f.openFile(number)
}

func (f *fileRowFiles) openFile(number int) (*gorm.DB, error) {
	path := fileRowsFilePath(f.dir, number)
	handle, err := openObjectstoreDatabase(path, objectstoreModeReadWrite, f.maxFileBytes/repoFilePageBytes)
	if err != nil {
		return nil, repositoryUnreadable(fmt.Errorf("open file rows %d in %s: %w", number, f.dir, err))
	}
	db, err := gorm.Open(&sqlite.Dialector{Conn: handle}, &gorm.Config{Logger: logger.Discard})
	if err != nil {
		_ = handle.Close()
		return nil, repositoryUnreadable(fmt.Errorf("open file rows %d in %s: %w", number, f.dir, err))
	}
	f.open[number] = db
	return db, nil
}

func (f *fileRowFiles) databases(ctx context.Context, repo *gorm.DB) ([]*gorm.DB, error) {
	segments, err := f.segments(ctx, repo)
	if err != nil || len(segments) == 0 {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*gorm.DB, 0, len(segments))
	for _, s := range segments {
		db, ok := f.open[s.Number]
		if !ok {
			if err := requireHistoryFile(fileRowsFilePath(f.dir, s.Number)); err != nil {
				return nil, err
			}
			if db, err = f.openFile(s.Number); err != nil {
				return nil, err
			}
		}
		out = append(out, db.WithContext(ctx))
	}
	return out, nil
}

func (f *fileRowFiles) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for number, db := range f.open {
		if handle, err := db.DB(); err == nil {
			_ = handle.Close()
		}
		delete(f.open, number)
	}
	return nil
}
