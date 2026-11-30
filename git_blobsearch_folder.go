package mwanachamagit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/aosanya/mwanachama-backend-shared/spec"
)

const (
	defaultBlobSearchLimit = 20
	blobRowsBySHAForm      = `SELECT id, sha, coalesce(path, ''), coalesce(name, ''), coalesce(extension, '')
		FROM %s WHERE NOT deleted AND sha IN (%s) ORDER BY path, created_at, id`
	ftsPhraseQuote = `"`
)

var ErrFileSearchFailed = errors.New("the file search could not be completed")

type fileSearchError struct{ cause error }

func (e fileSearchError) Error() string { return ErrFileSearchFailed.Error() }

func (e fileSearchError) Unwrap() []error { return []error{ErrFileSearchFailed, e.cause} }

type RepositoryFolderSearcher struct {
	dir       string
	blobTable string
}

type blobAtPath struct {
	id        string
	path      string
	name      string
	extension string
}

func NewRepositoryFolderSearcher(dir string, s *spec.Spec) (*RepositoryFolderSearcher, error) {
	o, ok := s.ByRole(roleBlob)
	if !ok {
		return nil, fmt.Errorf("NewRepositoryFolderSearcher: the spec fills no %q role", roleBlob)
	}
	return &RepositoryFolderSearcher{dir: dir, blobTable: s.TableFor(o)}, nil
}

func (r *RepositoryFolderSearcher) Search(ctx context.Context, query string, limit int) ([]BlobSearchResult, error) {
	if limit <= 0 {
		limit = defaultBlobSearchLimit
	}
	match := plainTextMatch(query)
	if match == "" {
		return []BlobSearchResult{}, nil
	}
	results, err := r.search(ctx, match, limit)
	if err != nil {
		return nil, fileSearchError{cause: err}
	}
	return results, nil
}

func (r *RepositoryFolderSearcher) search(ctx context.Context, match string, limit int) ([]BlobSearchResult, error) {
	store, err := OpenObjectStore(r.dir)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	hits, err := store.searchTextOfKind(match, blobKind, limit)
	if err != nil || len(hits) == 0 {
		return []BlobSearchResult{}, err
	}
	paths, err := r.resolveHitPaths(ctx, hits)
	if err != nil {
		return nil, err
	}
	return resultsOfHits(hits, paths, limit), nil
}

func (r *RepositoryFolderSearcher) resolveHitPaths(ctx context.Context, hits []TextHit) (map[string][]blobAtPath, error) {
	db, err := openObjectstoreDatabase(filepath.Join(r.dir, repoDatabaseName), objectstoreModeReadOnly, 0)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	marks := make([]string, 0, len(hits))
	args := make([]any, 0, len(hits))
	for _, hit := range hits {
		marks = append(marks, "?")
		args = append(args, hit.SHA)
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf(blobRowsBySHAForm, r.blobTable, strings.Join(marks, ",")), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return groupBlobRowsBySHA(rows)
}

func groupBlobRowsBySHA(rows *sql.Rows) (map[string][]blobAtPath, error) {
	paths := map[string][]blobAtPath{}
	seen := map[string]bool{}
	for rows.Next() {
		var sha string
		var row blobAtPath
		if err := rows.Scan(&row.id, &sha, &row.path, &row.name, &row.extension); err != nil {
			return nil, err
		}
		key := sha + "\x00" + row.path
		if seen[key] {
			continue
		}
		seen[key] = true
		paths[sha] = append(paths[sha], row)
	}
	return paths, rows.Err()
}

func resultsOfHits(hits []TextHit, paths map[string][]blobAtPath, limit int) []BlobSearchResult {
	results := []BlobSearchResult{}
	for _, hit := range hits {
		for _, row := range paths[hit.SHA] {
			if len(results) == limit {
				return results
			}
			results = append(results, BlobSearchResult{
				ID: row.id, Path: row.path, Name: row.name, Extension: row.extension,
				Snippet: hit.Snippet, Score: hit.Score,
			})
		}
	}
	return results
}

func plainTextMatch(query string) string {
	terms := []string{}
	for i, part := range strings.Split(query, ftsPhraseQuote) {
		if i%2 == 1 {
			terms = appendSearchTerm(terms, part)
			continue
		}
		for _, word := range strings.Fields(part) {
			terms = appendSearchTerm(terms, word)
		}
	}
	return strings.Join(terms, " ")
}

func appendSearchTerm(terms []string, term string) []string {
	if !strings.ContainsFunc(term, isSearchableRune) {
		return terms
	}
	return append(terms, ftsPhraseQuote+term+ftsPhraseQuote)
}

func isSearchableRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
