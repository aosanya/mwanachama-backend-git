package mwanachamagit

import "database/sql"

const (
	objectTextMaxBytes         = 1 << 20
	objectTextFootprintPercent = 135
	createFullTextTableSQL     = `CREATE VIRTUAL TABLE IF NOT EXISTS object_fts USING fts5(data, content='object', content_rowid='id')`
	insertFullTextSQL          = `INSERT INTO object_fts (rowid, data) VALUES (?, ?)`
)

func isIndexableText(data []byte) bool {
	return len(data) <= objectTextMaxBytes && !isBinaryBytes(data)
}

func fitBasisBytes(data []byte) int {
	if isIndexableText(data) {
		return len(data) * objectTextFootprintPercent / 100
	}
	return len(data)
}

func insertObject(db *sql.DB, key []byte, kind string, data []byte) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if err := insertObjectRows(tx, key, kind, data); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func insertObjectRows(tx *sql.Tx, key []byte, kind string, data []byte) error {
	result, err := tx.Exec(insertObjectSQL, key, kind, len(data), data)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 || !isIndexableText(data) {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.Exec(insertFullTextSQL, id, string(data))
	return err
}
