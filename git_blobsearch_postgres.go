package mwanachamagit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-shared/spec"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	postgresRepositoryTreesForm = `held_commit(id) AS (
    SELECT id FROM %[1]s WHERE repository_id = ?
  UNION
    SELECT head_commit_id FROM %[2]s WHERE repository_id = ?
  UNION
    SELECT commit_id FROM %[3]s WHERE repository_id = ?
  UNION
    SELECT cp.parent_id FROM %[4]s cp JOIN held_commit h ON cp.commit_id = h.id
),
held_tree(id) AS (
    SELECT c.tree_id FROM %[1]s c JOIN held_commit h ON c.id = h.id
  UNION
    SELECT ts.subtree_id FROM %[5]s ts JOIN held_tree t ON ts.tree_id = t.id
)`
	postgresRowsInHeldTreesForm = `id IN (SELECT tb.blob_id FROM %s tb JOIN held_tree t ON tb.tree_id = t.id)`
	postgresHeadFilesTable      = `head_file AS (
    SELECT * FROM jsonb_to_recordset(CAST(? AS jsonb)) AS f(file_id text, file_sha text, file_path text)
)`
	postgresRowsAtHeadForm = `%s JOIN head_file ON sha = file_sha AND path = file_path`
	postgresOnePerPathForm = `
WITH RECURSIVE %[1]s,
hit AS (
    SELECT %[2]s AS hit_id,
        coalesce(path, '')      AS hit_path,
        coalesce(name, '')      AS hit_name,
        coalesce(extension, '') AS hit_extension,
        coalesce(content, '')   AS hit_content,
        created_at              AS hit_at,
        ts_rank(%[3]s, plainto_tsquery('english', ?)) AS score
    FROM %[4]s
    WHERE NOT deleted AND %[3]s @@ plainto_tsquery('english', ?) AND %[5]s
),
once AS (
    SELECT DISTINCT ON (hit_path) * FROM hit ORDER BY hit_path, score DESC, hit_at DESC, hit_id
),
best AS (
    SELECT * FROM once ORDER BY score DESC, hit_path LIMIT ?
)
SELECT hit_id AS id, hit_path AS path, hit_name AS name, hit_extension AS extension,
    ts_headline('english', hit_content, plainto_tsquery('english', ?), '%[6]s') AS snippet,
    score
FROM best
ORDER BY score DESC, hit_path
`
	postgresSnippetOptions = "MaxFragments=1,MaxWords=20,MinWords=5,ShortWord=3"
)

type PostgresBlobSearcher struct {
	db     *gorm.DB
	tables tableSet
}

type postgresScope struct {
	table  string
	id     string
	from   string
	filter string
	args   []any
}

type postgresHeadFile struct {
	ID   string `json:"file_id"`
	SHA  string `json:"file_sha"`
	Path string `json:"file_path"`
}

func NewPostgresBlobSearcher(db *gorm.DB, s *spec.Spec) (*PostgresBlobSearcher, error) {
	st, err := newStore(db, s)
	if err != nil {
		return nil, fmt.Errorf("NewPostgresBlobSearcher: %w", err)
	}
	return &PostgresBlobSearcher{db: db, tables: tablesOf(st)}, nil
}

func (s *PostgresBlobSearcher) Search(ctx context.Context, query string, limit int) ([]BlobSearchResult, error) {
	if limit <= 0 {
		limit = defaultBlobSearchLimit
	}

	q := fmt.Sprintf(`
SELECT
    id,
    coalesce(path, '')      AS path,
    coalesce(name, '')      AS name,
    coalesce(extension, '') AS extension,
    ts_headline('english', coalesce(content, ''), plainto_tsquery('english', ?),
        '%[3]s') AS snippet,
    ts_rank(%[2]s, plainto_tsquery('english', ?)) AS score
FROM %[1]s
WHERE NOT deleted
  AND %[2]s @@ plainto_tsquery('english', ?)
ORDER BY score DESC
LIMIT ?
`, s.tables.Blobs, BlobFTSExpr, postgresSnippetOptions)

	return s.scanResults(ctx, q, query, query, query, limit)
}

func (s *PostgresBlobSearcher) searchRepository(ctx context.Context, query, repositoryID string, limit int) ([]BlobSearchResult, error) {
	t := s.tables
	return s.searchOnePerPath(ctx, postgresScope{
		table:  fmt.Sprintf(postgresRepositoryTreesForm, t.Commits, t.Branches, t.Tags, t.CommitParents, t.TreeSubtrees),
		id:     "id",
		from:   t.Blobs,
		filter: fmt.Sprintf(postgresRowsInHeldTreesForm, t.TreeBlobs),
		args:   []any{repositoryID, repositoryID, repositoryID},
	}, query, limit)
}

func (s *PostgresBlobSearcher) searchFiles(ctx context.Context, query string, files []models.Blob, limit int) ([]BlobSearchResult, error) {
	head, err := json.Marshal(oneHeadFilePerContentAndPath(files))
	if err != nil {
		return nil, fileSearchError{cause: err}
	}
	return s.searchOnePerPath(ctx, postgresScope{
		table:  postgresHeadFilesTable,
		id:     "file_id",
		from:   fmt.Sprintf(postgresRowsAtHeadForm, s.tables.Blobs),
		filter: "TRUE",
		args:   []any{string(head)},
	}, query, limit)
}

func (s *PostgresBlobSearcher) searchOnePerPath(ctx context.Context, scope postgresScope, query string, limit int) ([]BlobSearchResult, error) {
	q := fmt.Sprintf(postgresOnePerPathForm,
		scope.table, scope.id, BlobFTSExpr, scope.from, scope.filter, postgresSnippetOptions)
	results, err := s.scanResults(ctx, q, slices.Concat(scope.args, []any{query, query, limit, query})...)
	if err != nil {
		return nil, fileSearchError{cause: err}
	}
	return results, nil
}

func (s *PostgresBlobSearcher) scanResults(ctx context.Context, statement string, args ...any) ([]BlobSearchResult, error) {
	var results []BlobSearchResult
	if err := s.db.WithContext(ctx).Raw(statement, args...).Scan(&results).Error; err != nil {
		return nil, fmt.Errorf("PostgresBlobSearcher.Search: %w", err)
	}
	if results == nil {
		results = []BlobSearchResult{}
	}
	return results, nil
}

func oneHeadFilePerContentAndPath(files []models.Blob) []postgresHeadFile {
	listed := make(map[blobKey]bool, len(files))
	head := make([]postgresHeadFile, 0, len(files))
	for _, f := range files {
		key := blobKey{sha: f.SHA, path: f.Path}
		if !listed[key] {
			listed[key] = true
			head = append(head, postgresHeadFile{ID: f.ID, SHA: f.SHA, Path: f.Path})
		}
	}
	return head
}
