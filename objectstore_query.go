package mwanachamagit

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

const (
	objectAllView         = "object_all"
	objectAttachAliasForm = "o%d"
	attachObjectsFileSQL  = "ATTACH DATABASE ? AS "
	detachObjectsFileSQL  = "DETACH DATABASE "
	dropObjectAllViewSQL  = "DROP VIEW temp." + objectAllView
	objectAllSelectForm   = "SELECT %d AS segment, id, sha, kind, size, data FROM %s.object"
)

type batchStatement func(aliases []string, numbers []int) (string, []any)

func (s *ObjectStore) QueryAll(query string, args []any, merge func(*sql.Rows) error) error {
	return s.queryEachBatch(func([]string, []int) (string, []any) { return query, args }, merge)
}

func (s *ObjectStore) queryEachBatch(statement batchStatement, merge func(*sql.Rows) error) error {
	numbers, err := s.existingFileNumbers()
	if err != nil {
		return err
	}
	if len(numbers) == 0 {
		return nil
	}
	db, err := openObjectstoreDatabase(s.repoDatabasePath(), objectstoreModeReadOnly, 0)
	if err != nil {
		return fmt.Errorf("query objects files: %w", err)
	}
	defer db.Close()
	for start := 0; start < len(numbers); start += objectsFileMaxAttached {
		end := min(start+objectsFileMaxAttached, len(numbers))
		if err := s.queryBatch(db, numbers[start:end], statement, merge); err != nil {
			return err
		}
	}
	return nil
}

func (s *ObjectStore) existingFileNumbers() ([]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireRepoDatabase(); err != nil {
		return nil, err
	}
	numbers := make([]int, 0, len(s.segments))
	for _, segment := range s.segments {
		if err := s.requireObjectsFile(segment.number); err != nil {
			return nil, err
		}
		numbers = append(numbers, segment.number)
	}
	return numbers, nil
}

func (s *ObjectStore) queryBatch(db *sql.DB, numbers []int, statement batchStatement, merge func(*sql.Rows) error) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	selects := make([]string, 0, len(numbers))
	aliases := make([]string, 0, len(numbers))
	for i, number := range numbers {
		alias := fmt.Sprintf(objectAttachAliasForm, i+1)
		if _, err := conn.ExecContext(ctx, attachObjectsFileSQL+alias, objectstoreURI(ObjectsFilePath(s.dir, number), objectstoreModeReadOnly)); err != nil {
			return fmt.Errorf("attach objects file %d: %w", number, err)
		}
		aliases = append(aliases, alias)
		selects = append(selects, fmt.Sprintf(objectAllSelectForm, number, alias))
	}
	defer func() {
		for _, alias := range aliases {
			_, _ = conn.ExecContext(ctx, detachObjectsFileSQL+alias)
		}
	}()
	view := "CREATE TEMP VIEW " + objectAllView + " AS " + strings.Join(selects, " UNION ALL ")
	if _, err := conn.ExecContext(ctx, view); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(ctx, dropObjectAllViewSQL) }()
	query, args := statement(aliases, numbers)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if err := merge(rows); err != nil {
		return err
	}
	return rows.Err()
}
