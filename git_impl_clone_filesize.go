package mwanachamagit

import (
	"errors"
	"fmt"
	"io"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	gogitobject "github.com/go-git/go-git/v5/plumbing/object"
)

func (m *gitManager) refuseOversizedDefaultBranch(repo *gogit.Repository, defaultBranch string) error {
	ref, err := findBranchRef(repo, defaultBranch)
	if err != nil {
		return nil
	}
	return m.refuseOversizedFiles(repo, ref.Hash())
}

func (m *gitManager) refuseOversizedFiles(repo *gogit.Repository, tip gogitplumbing.Hash) error {
	commit, err := repo.CommitObject(tip)
	if err != nil {
		return fmt.Errorf("read tip commit %s: %w", shortSHA(tip.String()), err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return fmt.Errorf("read tip tree %s: %w", shortSHA(tip.String()), err)
	}
	limit := m.fileLimit()
	walker := gogitobject.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		path, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("walk tip tree %s: %w", shortSHA(tip.String()), err)
		}
		if !entry.Mode.IsFile() {
			continue
		}
		if size, err := repo.Storer.EncodedObjectSize(entry.Hash); err == nil && size > limit {
			return fileTooLargeError(path, limit)
		}
	}
}
