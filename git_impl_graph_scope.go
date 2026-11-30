package mwanachamagit

import (
	"context"
	"fmt"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func (m *gitManager) nodesAtBranchHead(ctx context.Context, branch models.Branch, head *headFiles) (map[string]bool, error) {
	allowed := map[string]bool{}
	if branch.HeadCommitID == "" {
		return allowed, nil
	}
	db := m.db.WithContext(ctx)

	commitIDs, err := m.commitIDsOfRepository(ctx, branch.RepositoryID)
	if err != nil {
		return nil, fmt.Errorf("nodesAtBranchHead: commits: %w", err)
	}
	for _, id := range commitIDs {
		allowed[id] = true
	}
	allowed[branch.HeadCommitID] = true

	frontier := []string{}
	linkedTrees := map[string]bool{}
	if head.treeID != "" {
		frontier = append(frontier, head.treeID)
		allowed[head.treeID] = true
		linkedTrees[head.treeID] = true
	}
	for len(frontier) > 0 {
		subtrees, err := m.subtreeIDsOf(ctx, frontier)
		if err != nil {
			return nil, fmt.Errorf("nodesAtBranchHead: subtrees: %w", err)
		}
		var next []string
		for _, id := range subtrees {
			if !allowed[id] {
				allowed[id] = true
				linkedTrees[id] = true
				next = append(next, id)
			}
		}
		frontier = next
	}

	if m.readsByWalking() {
		if err := m.assignHolders(ctx, head, linkedTrees); err != nil {
			return nil, fmt.Errorf("nodesAtBranchHead: %w", err)
		}
	}
	for _, id := range head.blobIDs() {
		allowed[id] = true
	}

	var keywordIDs []string
	if err := db.Table(m.tables.Keywords).Pluck("id", &keywordIDs).Error; err != nil {
		return nil, fmt.Errorf("nodesAtBranchHead: keywords: %w", err)
	}
	for _, id := range keywordIDs {
		allowed[id] = true
	}
	return allowed, nil
}
