package mwanachamagit

import (
	"context"
	"fmt"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	gogitobject "github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type pushedBlobFact struct {
	size     int64
	encoding string
}

type pushedBlobFacts map[string]pushedBlobFact

func (m *gitManager) storePushedBlobBytes(ctx context.Context, repo *gogit.Repository, tip gogitplumbing.Hash) (pushedBlobFacts, error) {
	facts := pushedBlobFacts{}
	walked := map[gogitplumbing.Hash]bool{}
	visitedTrees := map[gogitplumbing.Hash]bool{}
	queue := []gogitplumbing.Hash{tip}
	for len(queue) > 0 {
		hash := queue[0]
		queue = queue[1:]
		if walked[hash] || hash.IsZero() {
			continue
		}
		walked[hash] = true
		if m.commitObjectStored(ctx, hash) {
			continue
		}
		commit, err := repo.CommitObject(hash)
		if err != nil {
			return nil, fmt.Errorf("read commit %s: %w", shortSHA(hash.String()), err)
		}
		tree, err := commit.Tree()
		if err != nil {
			return nil, fmt.Errorf("read tree of %s: %w", shortSHA(hash.String()), err)
		}
		if err := m.storeTreeBlobBytes(repo, tree, visitedTrees, facts); err != nil {
			return nil, err
		}
		queue = append(queue, commit.ParentHashes...)
	}
	return facts, nil
}

func (m *gitManager) commitObjectStored(ctx context.Context, hash gogitplumbing.Hash) bool {
	var rows []models.Commit
	err := m.db.WithContext(ctx).Table(m.tables.Commits).
		Where("sha = ?", hash.String()).Find(&rows).Error
	if err != nil {
		return false
	}
	for _, row := range rows {
		if m.commitObjectRecorded(row) {
			return true
		}
	}
	return false
}

func (m *gitManager) storeTreeBlobBytes(repo *gogit.Repository, tree *gogitobject.Tree, visited map[gogitplumbing.Hash]bool, facts pushedBlobFacts) error {
	if visited[tree.Hash] {
		return nil
	}
	visited[tree.Hash] = true
	for _, entry := range tree.Entries {
		if entry.Mode.IsFile() {
			if err := m.storePushedBlob(repo, entry.Hash, facts); err != nil {
				return err
			}
			continue
		}
		sub, err := repo.TreeObject(entry.Hash)
		if err != nil {
			continue
		}
		if err := m.storeTreeBlobBytes(repo, sub, visited, facts); err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) storePushedBlob(repo *gogit.Repository, hash gogitplumbing.Hash, facts pushedBlobFacts) error {
	if _, seen := facts[hash.String()]; seen {
		return nil
	}
	raw, err := encodedBytes(repo, gogitplumbing.BlobObject, hash)
	if err != nil {
		return fmt.Errorf("read blob %s: %w", shortSHA(hash.String()), err)
	}
	if len(raw) == 0 {
		return nil
	}
	if err := m.putBlobBytes(hash.String(), raw); err != nil {
		return err
	}
	encoding := encodingUTF8
	if isBinaryBytes(raw) {
		encoding = encodingBase64
	}
	facts[hash.String()] = pushedBlobFact{size: int64(len(raw)), encoding: encoding}
	return nil
}
