package mwanachamagit

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const rowsPerLookup = 500

type commitLinks struct {
	treeSHA    string
	parentSHAs []string
}

func chunked(ids []string) [][]string {
	var chunks [][]string
	for len(ids) > rowsPerLookup {
		chunks = append(chunks, ids[:rowsPerLookup])
		ids = ids[rowsPerLookup:]
	}
	if len(ids) > 0 {
		chunks = append(chunks, ids)
	}
	return chunks
}

func (m *gitManager) commitLinksOf(ctx context.Context, rows []models.Commit) (map[string]commitLinks, error) {
	links := make(map[string]commitLinks, len(rows))
	var commitIDs, treeIDs []string
	seen := map[string]bool{}
	for _, r := range rows {
		if !seen[r.ID] {
			seen[r.ID] = true
			commitIDs = append(commitIDs, r.ID)
		}
		if r.TreeID != "" && !seen[r.TreeID] {
			seen[r.TreeID] = true
			treeIDs = append(treeIDs, r.TreeID)
		}
	}
	treeSHAs := map[string]string{}
	for _, chunk := range chunked(treeIDs) {
		var found []struct{ ID, SHA string }
		if err := m.db.WithContext(ctx).Table(m.tables.Trees).Select("id", "sha").Where("id IN ?", chunk).Scan(&found).Error; err != nil {
			return nil, fmt.Errorf("trees of commits: %w", err)
		}
		for _, f := range found {
			treeSHAs[f.ID] = f.SHA
		}
	}
	parents := map[string][]string{}
	query := fmt.Sprintf("SELECT cp.commit_id AS commit_id, c.sha AS sha FROM %s cp JOIN %s c ON c.id = cp.parent_id WHERE cp.commit_id IN ? ORDER BY cp.commit_id, cp.parent_index", m.tables.CommitParents, m.tables.Commits)
	for _, chunk := range chunked(commitIDs) {
		var found []struct{ CommitID, SHA string }
		if err := m.db.WithContext(ctx).Raw(query, chunk).Scan(&found).Error; err != nil {
			return nil, fmt.Errorf("parents of commits: %w", err)
		}
		for _, f := range found {
			parents[f.CommitID] = append(parents[f.CommitID], f.SHA)
		}
	}
	for _, r := range rows {
		links[r.ID] = commitLinks{treeSHA: treeSHAs[r.TreeID], parentSHAs: parents[r.ID]}
	}
	return links, nil
}

func commitBytesFrom(row models.Commit, links commitLinks) ([]byte, bool) {
	if row.Data != "" {
		raw, err := base64.StdEncoding.DecodeString(row.Data)
		return raw, err == nil && plumbing.ComputeHash(plumbing.CommitObject, raw).String() == row.SHA
	}
	if links.treeSHA == "" {
		return nil, false
	}
	raw, err := regeneratedCommitBytes(row, links.treeSHA, links.parentSHAs)
	return raw, err == nil && plumbing.ComputeHash(plumbing.CommitObject, raw).String() == row.SHA
}

func (m *gitManager) storedCommitBytes(ctx context.Context, sha string) ([]byte, bool, error) {
	var rows []models.Commit
	if err := m.db.WithContext(ctx).Table(m.tables.Commits).Where("sha = ?", sha).Order("id").Find(&rows).Error; err != nil {
		return nil, false, fmt.Errorf("commit %s: %w", shortSHA(sha), err)
	}
	links, err := m.commitLinksOf(ctx, rows)
	if err != nil {
		return nil, false, err
	}
	for _, row := range rows {
		if raw, ok := commitBytesFrom(row, links[row.ID]); ok {
			return raw, true, nil
		}
	}
	return nil, false, nil
}

func (m *gitManager) commitFieldChecker(ctx context.Context, commits []models.Commit) (func(models.Commit) error, error) {
	if !m.treesAsEntries() {
		return func(models.Commit) error { return nil }, nil
	}
	var recordedAsFields []models.Commit
	for _, c := range commits {
		if c.Data == "" && c.Size > 0 {
			recordedAsFields = append(recordedAsFields, c)
		}
	}
	links, err := m.commitLinksOf(ctx, recordedAsFields)
	if err != nil {
		return nil, err
	}
	return func(c models.Commit) error {
		link, recorded := links[c.ID]
		if !recorded {
			return nil
		}
		if _, ok := commitBytesFrom(c, link); !ok {
			return fmt.Errorf("commit %s: %w", shortSHA(c.SHA), ErrContentTampered)
		}
		return nil
	}, nil
}
