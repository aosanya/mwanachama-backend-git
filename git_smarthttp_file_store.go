package mwanachamagit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	gogitobject "github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func (m *gitManager) storePushedObjects(ctx context.Context, repo *gogit.Repository, repoRow models.Repository, tip gogitplumbing.Hash, facts pushedBlobFacts) error {
	now := models.NowRFC3339()
	visited := map[gogitplumbing.Hash]bool{}
	storedTrees := map[gogitplumbing.Hash]bool{}
	queue := []gogitplumbing.Hash{tip}
	for len(queue) > 0 {
		hash := queue[0]
		queue = queue[1:]
		if visited[hash] || hash.IsZero() {
			continue
		}
		visited[hash] = true

		var row models.Commit
		if err := m.db.WithContext(ctx).Table(m.tables.Commits).Where("sha = ?", hash.String()).First(&row).Error; err != nil {
			return fmt.Errorf("find commit row %s: %w", shortSHA(hash.String()), err)
		}
		if m.commitObjectRecorded(row) {
			continue
		}
		commit, err := repo.CommitObject(hash)
		if err != nil {
			return fmt.Errorf("read commit %s: %w", shortSHA(hash.String()), err)
		}
		raw, err := encodedBytes(repo, gogitplumbing.CommitObject, hash)
		if err != nil {
			return fmt.Errorf("read commit bytes %s: %w", shortSHA(hash.String()), err)
		}
		tree, err := commit.Tree()
		if err != nil {
			return fmt.Errorf("read tree of %s: %w", shortSHA(hash.String()), err)
		}
		rootID, err := m.upsertTreeIdempotent(ctx, repo, tree, "", now)
		if err != nil {
			return err
		}
		if err := m.storeTreeObjects(ctx, repo, tree, storedTrees, facts); err != nil {
			return err
		}
		err = m.db.WithContext(ctx).Table(m.tables.Commits).Where("id = ?", row.ID).Updates(map[string]any{
			"data":          m.commitDataToKeep(row, commit, raw),
			"size":          int64(len(raw)),
			"tree_id":       rootID,
			"repository_id": repoRow.ID,
		}).Error
		if err != nil {
			return fmt.Errorf("store commit %s: %w", shortSHA(hash.String()), err)
		}
		queue = append(queue, commit.ParentHashes...)
	}
	return nil
}

type storedTreeEntry struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
}

func (m *gitManager) storeTreeObjects(ctx context.Context, repo *gogit.Repository, tree *gogitobject.Tree, done map[gogitplumbing.Hash]bool, facts pushedBlobFacts) error {
	if done[tree.Hash] {
		return nil
	}
	done[tree.Hash] = true

	if !m.treesAsEntries() {
		if err := m.storeLinkedTreeBytes(ctx, repo, tree); err != nil {
			return err
		}
	}

	for _, entry := range tree.Entries {
		if entry.Mode.IsFile() {
			if err := m.storeBlobObject(ctx, entry.Hash, facts); err != nil {
				return err
			}
			continue
		}
		sub, err := repo.TreeObject(entry.Hash)
		if err != nil {
			continue
		}
		if err := m.storeTreeObjects(ctx, repo, sub, done, facts); err != nil {
			return err
		}
	}
	return nil
}

func (m *gitManager) storeBlobObject(ctx context.Context, hash gogitplumbing.Hash, facts pushedBlobFacts) error {
	fact, ok := facts[hash.String()]
	if !ok {
		return nil
	}
	err := m.db.WithContext(ctx).Table(m.tables.Blobs).
		Where("sha = ? AND (encoding = '' OR encoding IS NULL)", hash.String()).
		Updates(map[string]any{"encoding": fact.encoding, "size": fact.size}).Error
	if err != nil {
		return fmt.Errorf("store blob %s: %w", shortSHA(hash.String()), err)
	}
	return nil
}

func (m *gitManager) storeLinkedTreeBytes(ctx context.Context, repo *gogit.Repository, tree *gogitobject.Tree) error {
	raw, err := encodedBytes(repo, gogitplumbing.TreeObject, tree.Hash)
	if err != nil {
		return fmt.Errorf("read tree bytes %s: %w", shortSHA(tree.Hash.String()), err)
	}
	entries := make([]storedTreeEntry, 0, len(tree.Entries))
	for _, e := range tree.Entries {
		entries = append(entries, storedTreeEntry{Name: e.Name, Mode: e.Mode.String(), SHA: e.Hash.String()})
	}
	entriesJSON, err := json.Marshal(entries)
	if err != nil {
		return fmt.Errorf("encode tree entries %s: %w", shortSHA(tree.Hash.String()), err)
	}
	err = m.db.WithContext(ctx).Table(m.tables.Trees).
		Where("sha = ? AND (data = '' OR data IS NULL)", tree.Hash.String()).
		Updates(map[string]any{
			"data":    base64.StdEncoding.EncodeToString(raw),
			"size":    int64(len(raw)),
			"entries": string(entriesJSON),
		}).Error
	if err != nil {
		return fmt.Errorf("store tree %s: %w", shortSHA(tree.Hash.String()), err)
	}
	return nil
}

func (m *gitManager) commitObjectRecorded(row models.Commit) bool {
	return row.Data != "" || (m.treesAsEntries() && row.Size > 0)
}

func (m *gitManager) commitDataToKeep(row models.Commit, commit *gogitobject.Commit, raw []byte) string {
	parents := make([]string, len(commit.ParentHashes))
	for i, p := range commit.ParentHashes {
		parents[i] = p.String()
	}
	if m.treesAsEntries() && commitRegenerates(row, commit.TreeHash.String(), parents) {
		return ""
	}
	return base64.StdEncoding.EncodeToString(raw)
}
