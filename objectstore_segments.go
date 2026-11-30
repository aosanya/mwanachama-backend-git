package mwanachamagit

import (
	"context"
	"database/sql"
)

const (
	createSegmentTableSQL = `CREATE TABLE IF NOT EXISTS object_segment (
		number INTEGER PRIMARY KEY,
		object_count INTEGER NOT NULL,
		bytes INTEGER NOT NULL,
		sealed INTEGER NOT NULL,
		bloom BLOB NOT NULL)`
	saveSegmentSQL = `INSERT INTO object_segment (number, object_count, bytes, sealed, bloom)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(number) DO UPDATE SET
			object_count = excluded.object_count,
			bytes = excluded.bytes,
			sealed = excluded.sealed,
			bloom = excluded.bloom`
	loadSegmentSQL  = `SELECT number, object_count, bytes, sealed, bloom FROM object_segment WHERE number = ?`
	loadSegmentsSQL = `SELECT number, object_count, bytes, sealed, bloom FROM object_segment ORDER BY number`
)

type objectSegmentRow struct {
	number      int
	objectCount int64
	bytes       int64
	sealed      bool
	bloom       *objectBloom
}

type segmentWriter interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (r *objectSegmentRow) summary() ObjectSegment {
	return ObjectSegment{Number: r.number, ObjectCount: r.objectCount, Bytes: r.bytes, Sealed: r.sealed}
}

func newObjectSegmentRow(number int) *objectSegmentRow {
	return &objectSegmentRow{number: number, bloom: newObjectBloom(bloomInitialCapacity)}
}

func createSegmentTable(db *sql.DB) error {
	_, err := db.Exec(createSegmentTableSQL)
	return err
}

func saveSegment(w segmentWriter, row *objectSegmentRow) error {
	_, err := w.Exec(saveSegmentSQL, row.number, row.objectCount, row.bytes, row.sealed, row.bloom.bits)
	return err
}

func loadSegments(db *sql.DB) ([]*objectSegmentRow, error) {
	rows, err := db.Query(loadSegmentsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*objectSegmentRow
	for rows.Next() {
		row := &objectSegmentRow{}
		var raw []byte
		if err := rows.Scan(&row.number, &row.objectCount, &row.bytes, &row.sealed, &raw); err != nil {
			return nil, err
		}
		row.bloom = objectBloomFromBytes(raw)
		out = append(out, row)
	}
	return out, rows.Err()
}

type connWriter struct {
	ctx  context.Context
	conn *sql.Conn
}

func (w connWriter) Exec(query string, args ...any) (sql.Result, error) {
	return w.conn.ExecContext(w.ctx, query, args...)
}

func loadSegment(ctx context.Context, conn *sql.Conn, number int) (*objectSegmentRow, error) {
	row := &objectSegmentRow{}
	var raw []byte
	err := conn.QueryRowContext(ctx, loadSegmentSQL, number).Scan(&row.number, &row.objectCount, &row.bytes, &row.sealed, &raw)
	if err != nil {
		return nil, err
	}
	row.bloom = objectBloomFromBytes(raw)
	return row, nil
}
