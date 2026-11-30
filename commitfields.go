package mwanachamagit

import (
	"fmt"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	botAuthorName  = "mwanachama-bot"
	botAuthorEmail = "bot@mwanachama.local"
)

func orBot(value, bot string) string {
	if value == "" {
		return bot
	}
	return value
}

func storedSignature(name, email, at string) (object.Signature, error) {
	when, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return object.Signature{}, fmt.Errorf("commit time %q: %w", at, err)
	}
	return object.Signature{Name: orBot(name, botAuthorName), Email: orBot(email, botAuthorEmail), When: when}, nil
}

func regeneratedCommitBytes(row models.Commit, treeSHA string, parentSHAs []string) ([]byte, error) {
	author, err := storedSignature(row.AuthorName, row.AuthorEmail, row.AuthorAt)
	if err != nil {
		return nil, err
	}
	committer, err := storedSignature(row.CommitterName, row.CommitterEmail, row.CommittedAt)
	if err != nil {
		return nil, err
	}
	parents := make([]plumbing.Hash, len(parentSHAs))
	for i, sha := range parentSHAs {
		parents[i] = plumbing.NewHash(sha)
	}
	commit := &object.Commit{
		TreeHash:     plumbing.NewHash(treeSHA),
		ParentHashes: parents,
		Author:       author,
		Committer:    committer,
		Message:      row.Message,
	}
	obj := &plumbing.MemoryObject{}
	if err := commit.Encode(obj); err != nil {
		return nil, fmt.Errorf("encode commit: %w", err)
	}
	return rawObjectBytes(obj)
}

func commitRegenerates(row models.Commit, treeSHA string, parentSHAs []string) bool {
	raw, err := regeneratedCommitBytes(row, treeSHA, parentSHAs)
	return err == nil && plumbing.ComputeHash(plumbing.CommitObject, raw).String() == row.SHA
}
