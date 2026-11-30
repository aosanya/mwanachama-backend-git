package mwanachamagit

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

const (
	anyObjectKind         = ""
	textSnippetTokens     = 16
	textSnippetEllipsis   = "…"
	textHitsOfOneFileForm = `SELECT * FROM (
		SELECT %[1]d AS segment, o.sha AS sha, -bm25(object_fts) AS score,
			snippet(object_fts, 0, '', '', '%[3]s', %[4]d) AS snippet
		FROM %[2]s.object_fts
		JOIN %[2]s.object o ON o.id = object_fts.rowid
		WHERE object_fts MATCH ? AND (? = '' OR o.kind = ?)
		ORDER BY bm25(object_fts)
		LIMIT ?)`
)

type TextHit struct {
	Segment int
	SHA     string
	Score   float64
	Snippet string
}

func (s *ObjectStore) SearchText(match string, limit int) ([]TextHit, error) {
	return s.searchTextOfKind(match, anyObjectKind, limit)
}

func (s *ObjectStore) searchTextOfKind(match, kind string, limit int) ([]TextHit, error) {
	if limit <= 0 {
		return []TextHit{}, nil
	}
	hits := []TextHit{}
	statement := func(aliases []string, numbers []int) (string, []any) {
		return textHitsStatement(aliases, numbers, match, kind, limit)
	}
	err := s.queryEachBatch(statement, func(rows *sql.Rows) error {
		batch, err := scanTextHits(rows)
		hits = bestTextHits(append(hits, batch...), limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

func textHitsStatement(aliases []string, numbers []int, match, kind string, limit int) (string, []any) {
	selects := make([]string, 0, len(aliases))
	args := make([]any, 0, 4*len(aliases))
	for i, alias := range aliases {
		selects = append(selects, fmt.Sprintf(textHitsOfOneFileForm, numbers[i], alias, textSnippetEllipsis, textSnippetTokens))
		args = append(args, match, kind, kind, limit)
	}
	return strings.Join(selects, " UNION ALL "), args
}

func scanTextHits(rows *sql.Rows) ([]TextHit, error) {
	var hits []TextHit
	for rows.Next() {
		var hit TextHit
		var sha []byte
		if err := rows.Scan(&hit.Segment, &sha, &hit.Score, &hit.Snippet); err != nil {
			return nil, err
		}
		hit.SHA = hex.EncodeToString(sha)
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

func bestTextHits(hits []TextHit, limit int) []TextHit {
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Segment < hits[j].Segment
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
