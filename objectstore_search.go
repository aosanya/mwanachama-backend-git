package mwanachamagit

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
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
		WHERE object_fts MATCH ? AND (? = '' OR o.kind = ?)%[5]s
		ORDER BY bm25(object_fts)
		LIMIT ?)`
	textHitsAmongContentsFilter = ` AND lower(hex(o.sha)) IN (SELECT value FROM json_each(?))`
)

type TextHit struct {
	Segment int
	SHA     string
	Score   float64
	Snippet string
}

type textQuery struct {
	match string
	kind  string
	among []string
}

func (s *ObjectStore) SearchText(match string, limit int) ([]TextHit, error) {
	return s.searchTextFor(textQuery{match: match, kind: anyObjectKind}, limit)
}

func (s *ObjectStore) searchTextFor(query textQuery, limit int) ([]TextHit, error) {
	if limit <= 0 {
		return []TextHit{}, nil
	}
	filter, filterArgs, err := query.contentsFilter()
	if err != nil {
		return nil, err
	}
	hits := []TextHit{}
	statement := func(aliases []string, numbers []int) (string, []any) {
		selects := make([]string, 0, len(aliases))
		args := []any{}
		for i, alias := range aliases {
			selects = append(selects, fmt.Sprintf(textHitsOfOneFileForm, numbers[i], alias, textSnippetEllipsis, textSnippetTokens, filter))
			args = append(args, query.match, query.kind, query.kind)
			args = append(append(args, filterArgs...), limit)
		}
		return strings.Join(selects, " UNION ALL "), args
	}
	err = s.queryEachBatch(statement, func(rows *sql.Rows) error {
		batch, err := scanTextHits(rows)
		hits = bestTextHits(append(hits, batch...), limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

func (q textQuery) contentsFilter() (string, []any, error) {
	if q.among == nil {
		return "", nil, nil
	}
	listed, err := json.Marshal(q.among)
	if err != nil {
		return "", nil, err
	}
	return textHitsAmongContentsFilter, []any{string(listed)}, nil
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
