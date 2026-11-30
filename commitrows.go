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
	treeSHAs, err := m.treeIDsAndSHAs(ctx, treeIDs)
	if err != nil {
		return nil, fmt.Errorf("trees of commits: %w", err)
	}
	parentLinks, err := m.parentLinksOf(ctx, commitIDs)
	if err != nil {
		return nil, fmt.Errorf("parents of commits: %w", err)
	}
	var parentIDs []string
	for _, l := range parentLinks {
		parentIDs = append(parentIDs, l.ParentID)
	}
	parentSHAs, err := m.commitSHAsByID(ctx, parentIDs)
	if err != nil {
		return nil, fmt.Errorf("parents of commits: %w", err)
	}
	parents := map[string][]string{}
	for _, l := range parentLinks {
		if sha, ok := parentSHAs[l.ParentID]; ok {
			parents[l.CommitID] = append(parents[l.CommitID], sha)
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
	rows, err := m.commitsBySHA(ctx, sha)
	if err != nil {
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
