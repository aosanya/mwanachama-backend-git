package mwanachamagit

import (
	"errors"
	"fmt"
	"io"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	gogitobject "github.com/go-git/go-git/v5/plumbing/object"
)

type historySizeCheck struct {
	repo       *gogit.Repository
	limit      int64
	seenTrees  map[gogitplumbing.Hash]bool
	seenBlobs  map[gogitplumbing.Hash]bool
	tipForText string
}

func (m *gitManager) newHistorySizeCheck(repo *gogit.Repository, tip gogitplumbing.Hash) *historySizeCheck {
	return &historySizeCheck{
		repo:       repo,
		limit:      m.fileLimit(),
		seenTrees:  map[gogitplumbing.Hash]bool{},
		seenBlobs:  map[gogitplumbing.Hash]bool{},
		tipForText: shortSHA(tip.String()),
	}
}

func (m *gitManager) refuseOversizedDefaultBranch(repo *gogit.Repository, defaultBranch string) error {
	ref, err := findBranchRef(repo, defaultBranch)
	if err != nil {
		return nil
	}
	check := m.newHistorySizeCheck(repo, ref.Hash())
	commit, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return fmt.Errorf("read tip commit %s: %w", check.tipForText, err)
	}
	return check.commitTree(commit)
}

func (m *gitManager) refuseOversizedHistory(repo *gogit.Repository, tip gogitplumbing.Hash) error {
	check := m.newHistorySizeCheck(repo, tip)
	commits, err := repo.Log(&gogit.LogOptions{From: tip})
	if err != nil {
		return fmt.Errorf("read tip commit %s: %w", check.tipForText, err)
	}
	defer commits.Close()
	for {
		commit, err := commits.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("walk history of %s: %w", check.tipForText, err)
		}
		if err := check.commitTree(commit); err != nil {
			return err
		}
	}
}

func (c *historySizeCheck) commitTree(commit *gogitobject.Commit) error {
	tree, err := commit.Tree()
	if err != nil {
		return fmt.Errorf("read tree of commit %s: %w", shortSHA(commit.Hash.String()), err)
	}
	return c.tree(tree, "")
}

func (c *historySizeCheck) tree(tree *gogitobject.Tree, prefix string) error {
	if c.seenTrees[tree.Hash] {
		return nil
	}
	c.seenTrees[tree.Hash] = true
	for _, entry := range tree.Entries {
		path := prefix + entry.Name
		switch {
		case entry.Mode == filemode.Dir:
			sub, err := c.repo.TreeObject(entry.Hash)
			if err != nil {
				return fmt.Errorf("read tree %s: %w", path, err)
			}
			if err := c.tree(sub, path+"/"); err != nil {
				return err
			}
		case entry.Mode.IsFile():
			if err := c.blob(entry.Hash, path); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *historySizeCheck) blob(hash gogitplumbing.Hash, path string) error {
	if c.seenBlobs[hash] {
		return nil
	}
	c.seenBlobs[hash] = true
	if size, err := c.repo.Storer.EncodedObjectSize(hash); err == nil && size > c.limit {
		return fileTooLargeError(path, c.limit)
	}
	return nil
}
