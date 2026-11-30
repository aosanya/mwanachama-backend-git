package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type savedChange struct {
	request WriteFileRequest
	remove  bool
}

func (m *gitManager) joinSavesToFetchedHead(ctx context.Context, branchID string, tip models.Commit) (models.Commit, error) {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return models.Commit{}, err
	}
	saved, err := m.savedChangesOnBranch(ctx, branch)
	if err != nil {
		return models.Commit{}, err
	}
	joining := m.withoutCatalog()
	if _, err := joining.moveBranchHeadFrom(ctx, branchID, tip.ID, branch.HeadCommitID); err != nil {
		return models.Commit{}, err
	}
	joining.publisher = nil
	head := tip
	for _, change := range saved {
		change.request.BranchID = branchID
		commit, err := joining.writeOntoLatestHead(ctx, change.request, change.remove)
		if errors.Is(err, ErrFileNotFound) {
			continue
		}
		if err != nil {
			return models.Commit{}, fmt.Errorf("join save of %s: %w", change.request.Path, err)
		}
		head = commit
	}
	return head, nil
}

func (m *gitManager) savedChangesOnBranch(ctx context.Context, branch models.Branch) ([]savedChange, error) {
	if branch.HeadCommitID == "" {
		return nil, nil
	}
	commits, err := m.walkCommitChain(ctx, branch.HeadCommitID, 0)
	if err != nil {
		return nil, err
	}
	slices.Reverse(commits)
	var saved []savedChange
	parentID := ""
	for _, commit := range commits {
		changes, err := m.savedChangesOfCommit(ctx, branch, parentID, commit)
		if err != nil {
			return nil, err
		}
		saved = append(saved, changes...)
		parentID = commit.ID
	}
	return saved, nil
}

func (m *gitManager) savedChangesOfCommit(ctx context.Context, branch models.Branch, parentID string, commit models.Commit) ([]savedChange, error) {
	diffs, err := m.pathsChangedBy(ctx, parentID, commit.ID)
	if err != nil {
		return nil, err
	}
	var changes []savedChange
	for _, diff := range diffs {
		request := WriteFileRequest{
			Path: diff.Path, Message: commit.Message,
			AuthorName: commit.AuthorName, AuthorEmail: commit.AuthorEmail,
		}
		if diff.Operation == "deleted" {
			changes = append(changes, savedChange{request: request, remove: true})
			continue
		}
		blob, err := m.readFileAtCommit(ctx, branch, commit.ID, diff.Path)
		if err != nil {
			return nil, err
		}
		request.Content, request.Encoding = blob.Content, blob.Encoding
		changes = append(changes, savedChange{request: request})
	}
	return changes, nil
}

func (m *gitManager) pathsChangedBy(ctx context.Context, parentID, commitID string) ([]FileDiff, error) {
	if parentID != "" {
		return m.diffCommits(ctx, parentID, commitID)
	}
	blobs, err := m.allBlobsAtCommit(ctx, commitID)
	if err != nil {
		return nil, err
	}
	diffs := make([]FileDiff, 0, len(blobs))
	for _, blob := range blobs {
		diffs = append(diffs, FileDiff{Path: blob.Path, Operation: "added"})
	}
	return diffs, nil
}
