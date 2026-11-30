package mwanachamagit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/aosanya/mwanachama-backend-shared/spec"

	"github.com/aosanya/mwanachama-backend-git/models"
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

type pathsOfHits func(ctx context.Context, hits []TextHit) (map[string][]blobAtPath, error)

func (r *RepositoryFolderSearcher) Search(ctx context.Context, query string, limit int) ([]BlobSearchResult, error) {
	if limit <= 0 {
		limit = defaultBlobSearchLimit
	}
	return r.searchPlainText(ctx, textQuery{match: plainTextMatch(query), kind: blobKind}, r.resolveHitPaths, limit)
}

func (r *RepositoryFolderSearcher) searchFiles(ctx context.Context, query string, files []models.Blob, limit int) ([]BlobSearchResult, error) {
	paths, contents := pathsByContent(files)
	known := func(context.Context, []TextHit) (map[string][]blobAtPath, error) { return paths, nil }
	return r.searchPlainText(ctx, textQuery{match: plainTextMatch(query), kind: blobKind, among: contents}, known, limit)
}

func (r *RepositoryFolderSearcher) searchPlainText(ctx context.Context, query textQuery, pathsOf pathsOfHits, limit int) ([]BlobSearchResult, error) {
	if query.match == "" {
		return []BlobSearchResult{}, nil
	}
	results, err := r.searchOnePerPath(ctx, query, pathsOf, limit)
	if err != nil {
		return nil, fileSearchError{cause: err}
	}
	return results, nil
}

func (r *RepositoryFolderSearcher) searchOnePerPath(ctx context.Context, query textQuery, pathsOf pathsOfHits, limit int) ([]BlobSearchResult, error) {
	store, err := OpenObjectStore(r.dir)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	for wanted := limit; ; wanted *= 2 {
		hits, err := store.searchTextFor(query, wanted)
		if err != nil || len(hits) == 0 {
			return []BlobSearchResult{}, err
		}
		paths, err := pathsOf(ctx, hits)
		if err != nil {
			return nil, err
		}
		results := firstResultPerPath(resultsOfHits(hits, paths), limit)
		if len(results) == limit || len(hits) < wanted {
			return results, nil
		}
	}
}

func (r *RepositoryFolderSearcher) resolveHitPaths(ctx context.Context, hits []TextHit) (map[string][]blobAtPath, error) {
	db, err := openObjectstoreDatabase(filepath.Join(r.dir, repoDatabaseName), objectstoreModeReadOnly, 0)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	shas := make([]string, 0, len(hits))
	for _, hit := range hits {
		shas = append(shas, hit.SHA)
	}
	paths := map[string][]blobAtPath{}
	for _, chunk := range chunked(shas) {
		found, err := r.blobRowsBySHA(ctx, db, chunk)
		if err != nil {
			return nil, err
		}
		maps.Copy(paths, found)
	}
	return paths, nil
}

func (r *RepositoryFolderSearcher) blobRowsBySHA(ctx context.Context, db *sql.DB, shas []string) (map[string][]blobAtPath, error) {
	marks := make([]string, 0, len(shas))
	args := make([]any, 0, len(shas))
	for _, sha := range shas {
		marks = append(marks, "?")
		args = append(args, sha)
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

func resultsOfHits(hits []TextHit, paths map[string][]blobAtPath) []BlobSearchResult {
	results := []BlobSearchResult{}
	for _, hit := range hits {
		for _, row := range paths[hit.SHA] {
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
