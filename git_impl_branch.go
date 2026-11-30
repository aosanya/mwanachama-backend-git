// git_impl_branch.go — Branch management implementation for [gitManager].
package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"log"

	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
)

// ── Branch Management ─────────────────────────────────────────────────────────

// CreateBranch creates a new Branch row from the specified source branch.
// If req.FromBranchID is empty, the repository default branch is used.
// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
// Returns [ErrBranchExists] if a branch with the given name already exists.
func (m *gitManager) CreateBranch(ctx context.Context, req CreateBranchRequest) (models.Branch, error) {
	repo, err := m.GetRepository(ctx, req.RepositoryID)
	if err != nil {
		return models.Branch{}, fmt.Errorf("CreateBranch: %w", err)
	}

	var sourceBranch models.Branch
	if req.FromBranchID != "" {
		sourceBranch, err = m.GetBranch(ctx, req.FromBranchID)
		if err != nil {
			return models.Branch{}, fmt.Errorf("CreateBranch: source branch: %w", err)
		}
	} else {
		sourceBranch, err = m.defaultBranch(ctx, repo.ID)
		if err != nil {
			return models.Branch{}, fmt.Errorf("CreateBranch: default branch: %w", err)
		}
	}

	var count int64
	if err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("repository_id = ? AND name = ? AND NOT deleted", repo.ID, req.Name).
		Count(&count).Error; err != nil {
		return models.Branch{}, fmt.Errorf("CreateBranch: check existing: %w", err)
	}
	if count > 0 {
		return models.Branch{}, ErrBranchExists
	}

	now := models.NowRFC3339()
	row := models.Branch{
		Name:          req.Name,
		IsDefault:     false,
		HeadCommitID:  sourceBranch.HeadCommitID,
		SHA:           sourceBranch.SHA,
		WorkflowRunID: req.WorkflowRunID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	row.RepositoryID = repo.ID
	ensureID(&row)
	err = m.inHeadTransaction(ctx, func(s *gitManager) error {
		if err := s.db.WithContext(ctx).Table(m.tables.Branches).Create(&row).Error; err != nil {
			return fmt.Errorf("CreateBranch: create: %w", err)
		}
		if row.HeadCommitID == "" {
			return nil
		}
		return s.indexHeadMove(ctx, row.ID, "", row.HeadCommitID, sourceBranch.ID)
	})
	if err != nil {
		return models.Branch{}, err
	}
	return row, nil
}

// GetBranch retrieves a Branch row by its ID.
// Returns [ErrBranchNotFound] if no branch with that ID exists.
func (m *gitManager) GetBranch(ctx context.Context, branchID string) (models.Branch, error) {
	var row models.Branch
	err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("id = ? AND NOT deleted", branchID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.Branch{}, ErrBranchNotFound
		}
		return models.Branch{}, fmt.Errorf("GetBranch: %w", err)
	}
	return row, nil
}

// ListBranches returns all Branch rows for the specified repository.
// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
func (m *gitManager) ListBranches(ctx context.Context, repoID string) ([]models.Branch, error) {
	if _, err := m.GetRepository(ctx, repoID); err != nil {
		return nil, fmt.Errorf("ListBranches: %w", err)
	}
	rows, err := m.listBranchesByRepo(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("ListBranches: %w", err)
	}
	out := make([]models.Branch, len(rows))
	for i, r := range rows {
		out[i] = r
	}
	return out, nil
}

// GetBranchByName retrieves a Branch row by its human-readable name.
// Returns [ErrBranchNotFound] if no branch with that name exists for the
// specified repository.
func (m *gitManager) GetBranchByName(ctx context.Context, repoID string, branchName string) (models.Branch, error) {
	var row models.Branch
	err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("repository_id = ? AND name = ? AND NOT deleted", repoID, branchName).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.Branch{}, ErrBranchNotFound
		}
		return models.Branch{}, fmt.Errorf("GetBranchByName: %w", err)
	}
	return row, nil
}

// DeleteBranch removes a Branch row.
// Returns [ErrBranchNotFound] if no branch with that ID exists.
// Returns [ErrDefaultBranchDeleteForbidden] if branchID is the default branch.
func (m *gitManager) DeleteBranch(ctx context.Context, branchID string) error {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return err
	}
	if branch.IsDefault {
		return fmt.Errorf("DeleteBranch: %w", ErrDefaultBranchDeleteForbidden)
	}

	// GIT-022b: Delete branch-scoped documentation edges before removing the
	// branch row so no dangling edges are left behind.
	m.deleteDocEdgesForBranch(ctx, branchID, branch.HeadCommitID)

	err = m.inHeadTransaction(ctx, func(s *gitManager) error {
		if err := s.db.WithContext(ctx).Table(m.tables.Branches).
			Where("id = ?", branchID).Update("deleted", true).Error; err != nil {
			return fmt.Errorf("DeleteBranch: %w", err)
		}
		return s.forgetHeadFiles(ctx, branchID)
	})
	return err
}

func (m *gitManager) MergeBranch(ctx context.Context, branchID string) (models.Branch, error) {
	if err := m.mayMergeBranch(ctx, "", branchID); err != nil {
		return models.Branch{}, fmt.Errorf("MergeBranch: %w", err)
	}
	return m.mergeBranch(ctx, branchID)
}

func (m *gitManager) mergeBranch(ctx context.Context, branchID string) (models.Branch, error) {
	sourceBranch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return models.Branch{}, fmt.Errorf("MergeBranch: %w", err)
	}
	repo, err := m.GetRepository(ctx, sourceBranch.RepositoryID)
	if err != nil {
		return models.Branch{}, fmt.Errorf("MergeBranch: %w", err)
	}
	defaultBranchEntity, err := m.defaultBranch(ctx, repo.ID)
	if err != nil {
		return models.Branch{}, fmt.Errorf("MergeBranch: default branch: %w", err)
	}
	if sourceBranch.HeadCommitID == "" {
		return defaultBranchEntity, nil
	}

	var updated models.Branch
	lockErr := m.locker.WithMergeLock(ctx, func() error {
		currentDefault, readErr := m.defaultBranch(ctx, repo.ID)
		if readErr != nil {
			return fmt.Errorf("re-read default branch: %w", readErr)
		}
		return m.writeWithMove(ctx, func() error {
			var mergeErr error
			updated, mergeErr = m.mergeIntoDefault(ctx, sourceBranch, currentDefault)
			return mergeErr
		})
	})
	if lockErr != nil {
		var conflict *ErrMergeConflict
		if errors.As(lockErr, &conflict) {
			m.publish(ctx, TopicMergeConflict, MergeConflictPayload{
				BranchID:         sourceBranch.ID,
				ConflictingFiles: conflict.ConflictingFiles,
				WorkflowRunID:    sourceBranch.WorkflowRunID,
			})
		}
		return models.Branch{}, fmt.Errorf("MergeBranch: advance default head: %w", plainWriteError(lockErr))
	}

	m.forgetMergedHeadFiles(ctx, sourceBranch)
	m.replicateDocEdges(ctx, sourceBranch.ID, defaultBranchEntity.ID, sourceBranch.HeadCommitID)

	m.publish(ctx, TopicBranchMerged, BranchMergedPayload{
		BranchID:      sourceBranch.ID,
		RepoID:        repo.ID,
		WorkflowRunID: sourceBranch.WorkflowRunID,
	})

	return updated, nil
}

func (m *gitManager) mergeIntoDefault(ctx context.Context, source, expectedDefault models.Branch) (models.Branch, error) {
	if expectedDefault.HeadCommitID == source.HeadCommitID {
		return expectedDefault, nil
	}
	if expectedDefault.HeadCommitID == "" {
		return m.moveBranchHeadFrom(ctx, expectedDefault.ID, source.HeadCommitID, expectedDefault.HeadCommitID)
	}
	base, err := m.mergeBase(ctx, expectedDefault.HeadCommitID, source.HeadCommitID)
	if err != nil {
		return models.Branch{}, fmt.Errorf("merge base: %w", err)
	}
	if base == source.HeadCommitID {
		return expectedDefault, nil
	}
	if base == expectedDefault.HeadCommitID {
		return m.advanceBranchHead(ctx, expectedDefault.ID, source.HeadCommitID, expectedDefault.HeadCommitID)
	}

	if m.treesAsEntries() {
		reader := m.newTreeReader(ctx)
		plan, err := m.planMergeOfCommits(reader, base, expectedDefault.HeadCommitID, source.HeadCommitID)
		if !errors.Is(err, errTreeNotStored) {
			if err != nil {
				return models.Branch{}, err
			}
			return m.mergeIntoDefaultByTrees(ctx, plan, reader, source, expectedDefault)
		}
	}
	return m.mergeIntoDefaultByFileMaps(ctx, source, expectedDefault, base)
}

func (m *gitManager) mergeIntoDefaultByFileMaps(ctx context.Context, source, expectedDefault models.Branch, base string) (models.Branch, error) {
	baseTree, err := m.mergeTreeAt(ctx, base)
	if err != nil {
		return models.Branch{}, err
	}
	oursTree, err := m.mergeTreeAt(ctx, expectedDefault.HeadCommitID)
	if err != nil {
		return models.Branch{}, err
	}
	theirsTree, err := m.mergeTreeAt(ctx, source.HeadCommitID)
	if err != nil {
		return models.Branch{}, err
	}
	merged, overlapping := mergeTrees(baseTree, oursTree, theirsTree)
	resolved, conflicts, err := m.resolveOverlaps(ctx, baseTree, oursTree, theirsTree, overlapping)
	if err != nil {
		return models.Branch{}, err
	}
	if len(conflicts) > 0 {
		return models.Branch{}, &ErrMergeConflict{TaskID: source.Name, ConflictingFiles: conflicts}
	}
	if err := m.storeMergedBlobs(ctx, merged, resolved); err != nil {
		return models.Branch{}, err
	}

	message := fmt.Sprintf("Merge branch '%s' into %s", source.Name, expectedDefault.Name)
	mergeCommit, err := m.writeMergeCommit(ctx, source.RepositoryID, merged,
		[]string{expectedDefault.HeadCommitID, source.HeadCommitID}, message)
	if err != nil {
		return models.Branch{}, err
	}
	return m.advanceBranchHead(ctx, expectedDefault.ID, mergeCommit.ID, expectedDefault.HeadCommitID)
}

func (m *gitManager) mergeTreeAt(ctx context.Context, commitID string) (mergeTree, error) {
	tree := mergeTree{}
	if commitID == "" {
		return tree, nil
	}
	blobs, err := m.allBlobsAtCommit(ctx, commitID)
	if err != nil {
		return nil, err
	}
	for _, b := range blobs {
		if b.Path != "" && b.SHA != "" {
			tree[b.Path] = mergeEntry{BlobID: b.ID, SHA: b.SHA}
		}
	}
	return tree, nil
}

// ListBranchesFiltered returns Branch rows for the specified repository
// filtered by [BranchFilter]. When filter.WorkflowRunID is non-empty only
// branches with the matching workflow_run_id column are returned.
// When repoID is empty and filter.WorkflowRunID is set the query is
// cross-repository (used by mwanachama-backend-taskmanager's WorkflowRun closure
// aggregator).
func (m *gitManager) ListBranchesFiltered(ctx context.Context, repoID string, filter BranchFilter) ([]models.Branch, error) {
	if repoID == "" && filter.WorkflowRunID != "" {
		return m.listBranchesByWorkflowRunID(ctx, filter.WorkflowRunID)
	}
	branches, err := m.ListBranches(ctx, repoID)
	if err != nil {
		return nil, err
	}
	if filter.WorkflowRunID == "" {
		return branches, nil
	}
	out := branches[:0]
	for _, b := range branches {
		if b.WorkflowRunID == filter.WorkflowRunID {
			out = append(out, b)
		}
	}
	return out, nil
}

// listBranchesByWorkflowRunID returns all Branch rows across all
// repositories whose workflow_run_id column matches runID. Used by the
// closure aggregator path where no repository is specified.
func (m *gitManager) listBranchesByWorkflowRunID(ctx context.Context, runID string) ([]models.Branch, error) {
	var rows []models.Branch
	if err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("workflow_run_id = ? AND NOT deleted", runID).Limit(maxListPage).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]models.Branch, len(rows))
	for i, r := range rows {
		out[i] = r
	}
	return out, nil
}

// ── Branch internal helpers ───────────────────────────────────────────────────

// listBranchesByRepo returns all Branch rows linked to the given
// repositoryID.
func (m *gitManager) listBranchesByRepo(ctx context.Context, repositoryID string) ([]models.Branch, error) {
	var rows []models.Branch
	err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("repository_id = ? AND NOT deleted", repositoryID).Limit(maxListPage).Find(&rows).Error
	return rows, err
}

// defaultBranch returns the Branch row whose is_default column is true for
// the given repository.
func (m *gitManager) defaultBranch(ctx context.Context, repositoryID string) (models.Branch, error) {
	var row models.Branch
	err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("repository_id = ? AND is_default AND NOT deleted", repositoryID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.Branch{}, ErrBranchNotFound
		}
		return models.Branch{}, err
	}
	return row, nil
}

func (m *gitManager) advanceBranchHead(ctx context.Context, branchID, newCommitID, expectedHeadCommitID string) (models.Branch, error) {
	if expectedHeadCommitID == "" {
		return m.updateBranchHead(ctx, branchID, newCommitID, nil)
	}
	return m.moveBranchHeadFrom(ctx, branchID, newCommitID, expectedHeadCommitID)
}

func (m *gitManager) moveBranchHeadFrom(ctx context.Context, branchID, newCommitID, seenHeadCommitID string) (models.Branch, error) {
	return m.updateBranchHead(ctx, branchID, newCommitID, &seenHeadCommitID)
}

func (m *gitManager) updateBranchHead(ctx context.Context, branchID, newCommitID string, onlyFrom *string) (models.Branch, error) {
	commitRow, err := m.commitByID(ctx, newCommitID)
	if err != nil {
		return models.Branch{}, fmt.Errorf("advanceBranchHead: get commit: %w", err)
	}
	if err := m.requireHeadUnmoved(ctx, branchID, onlyFrom); err != nil {
		return models.Branch{}, err
	}

	now := models.NowRFC3339()
	updates := map[string]any{
		"head_commit_id": newCommitID,
		"updated_at":     now,
	}
	if commitRow.SHA != "" {
		updates["sha"] = commitRow.SHA
	}

	err = m.inHeadTransaction(ctx, func(s *gitManager) error {
		previous, err := s.headOfBranch(ctx, branchID)
		if err != nil {
			return err
		}
		q := s.db.WithContext(ctx).Table(m.tables.Branches).Where("id = ?", branchID)
		if onlyFrom != nil {
			q = q.Where("COALESCE(head_commit_id, '') = ?", *onlyFrom)
		}
		result := q.Updates(updates)
		if result.Error != nil {
			return fmt.Errorf("advanceBranchHead: update: %w", result.Error)
		}
		if onlyFrom != nil && result.RowsAffected == 0 {
			return ErrMergeConcurrencyConflict
		}
		return s.indexHeadMove(ctx, branchID, previous, newCommitID, "")
	})
	if err != nil {
		return models.Branch{}, err
	}

	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return models.Branch{}, err
	}
	m.recordCommitInCatalog(ctx, branch.RepositoryID, commitRow)
	m.ensureDefaultHeadFiles(ctx, branch.RepositoryID)
	return branch, nil
}

func (m *gitManager) forgetMergedHeadFiles(ctx context.Context, merged models.Branch) {
	if merged.IsDefault {
		return
	}
	err := m.inHeadTransaction(ctx, func(s *gitManager) error { return s.forgetHeadFiles(ctx, merged.ID) })
	if err != nil {
		log.Printf("[head-file] branch %s: list of its files not dropped after the merge: %v", merged.ID, err)
	}
}
