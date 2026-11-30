package mwanachamagit

import (
	"context"
	"fmt"
	"log"

	"gorm.io/gorm/clause"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func (m *gitManager) replicateDocEdges(ctx context.Context, sourceBranchID, defaultBranchID, headCommitID string) {
	if headCommitID == "" || !m.branchHasDocEdges(ctx, sourceBranchID) {
		return
	}
	blobIDs, err := m.contentRowIDsAtCommit(ctx, headCommitID)
	if err != nil {
		return
	}
	if len(blobIDs) == 0 {
		return
	}

	m.replicateTaggedWith(ctx, blobIDs, sourceBranchID, defaultBranchID)
	m.replicateReferences(ctx, blobIDs, sourceBranchID, defaultBranchID)
}

func (m *gitManager) replicateTaggedWith(ctx context.Context, blobIDs []string, sourceBranchID, defaultBranchID string) {
	var rows []models.BlobKeywordTag
	for _, chunk := range chunked(blobIDs) {
		var found []models.BlobKeywordTag
		if err := m.db.WithContext(ctx).Table(m.tables.BlobKeywordTags).
			Where("branch_id = ? AND blob_id IN ?", sourceBranchID, chunk).Find(&found).Error; err != nil {
			return
		}
		rows = append(rows, found...)
	}
	now := models.NowRFC3339()
	for _, r := range rows {
		newRow := models.BlobKeywordTag{
			BranchID: defaultBranchID, BlobID: r.BlobID, KeywordID: r.KeywordID,
			Signal: r.Signal, Note: r.Note, CreatedAt: now,
		}
		if err := m.db.WithContext(ctx).Table(m.tables.BlobKeywordTags).
			Clauses(clause.OnConflict{DoNothing: true}).Create(&newRow).Error; err != nil {
			log.Printf("[replicateDocEdges] tagged_with (%s→%s): %v", r.BlobID, r.KeywordID, err)
		}
	}
}

func (m *gitManager) replicateReferences(ctx context.Context, blobIDs []string, sourceBranchID, defaultBranchID string) {
	var rows []models.BlobReference
	for _, chunk := range chunked(blobIDs) {
		var found []models.BlobReference
		if err := m.db.WithContext(ctx).Table(m.tables.BlobReferences).
			Where("branch_id = ? AND from_blob_id IN ? AND name = ?", sourceBranchID, chunk, "references").
			Find(&found).Error; err != nil {
			return
		}
		rows = append(rows, found...)
	}
	now := models.NowRFC3339()
	for _, r := range rows {
		newRow := models.BlobReference{
			BranchID: defaultBranchID, FromBlobID: r.FromBlobID, Name: r.Name, ToBlobID: r.ToBlobID,
			Descriptor: r.Descriptor, CreatedAt: now,
		}
		if err := m.db.WithContext(ctx).Table(m.tables.BlobReferences).
			Clauses(clause.OnConflict{DoNothing: true}).Create(&newRow).Error; err != nil {
			log.Printf("[replicateDocEdges] references (%s→%s): %v", r.FromBlobID, r.ToBlobID, err)
		}
	}
}

func (m *gitManager) deleteDocEdgesForBranch(ctx context.Context, branchID, headCommitID string) {
	if headCommitID == "" || !m.branchHasDocEdges(ctx, branchID) {
		return
	}
	blobIDs, err := m.contentRowIDsAtCommit(ctx, headCommitID)
	if err != nil {
		return
	}
	if len(blobIDs) == 0 {
		return
	}
	m.deleteBranchDocEdges(ctx, branchID, blobIDs)
}

func (m *gitManager) deleteDocEdgesForBlob(ctx context.Context, blobID, branchID string) {
	if !m.branchHasDocEdges(ctx, branchID) {
		return
	}
	blobIDs := []string{blobID}
	if m.readsByWalking() {
		held, err := m.contentHeldByAnotherFile(ctx, blobID, branchID)
		if err != nil || held {
			return
		}
		if blobIDs, err = m.contentRowIDsOf(ctx, blobIDs); err != nil {
			return
		}
	}
	m.deleteBranchDocEdges(ctx, branchID, blobIDs)
}

func (m *gitManager) deleteBranchDocEdges(ctx context.Context, branchID string, blobIDs []string) {
	for _, chunk := range chunked(blobIDs) {
		_ = m.db.WithContext(ctx).Table(m.tables.BlobKeywordTags).
			Where("branch_id = ? AND blob_id IN ?", branchID, chunk).
			Delete(&models.BlobKeywordTag{}).Error
		_ = m.db.WithContext(ctx).Table(m.tables.BlobReferences).
			Where("branch_id = ? AND from_blob_id IN ? AND name = ?", branchID, chunk, "references").
			Delete(&models.BlobReference{}).Error
	}
}

func (m *gitManager) contentHeldByAnotherFile(ctx context.Context, blobID, branchID string) (bool, error) {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return false, err
	}
	head, err := m.headFilesOf(ctx, branch)
	if err != nil {
		return false, err
	}
	return len(head.idsBySHA[head.shaByID[blobID]]) > 1, nil
}

func strMapProp(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

func (m *gitManager) MigrateDocEdges(ctx context.Context, branchID, headCommitID, oldBlobID, newBlobID string) error {
	if err := m.db.WithContext(ctx).Table(m.tables.BlobKeywordTags).
		Where("branch_id = ? AND blob_id = ?", branchID, oldBlobID).
		Update("blob_id", newBlobID).Error; err != nil {
		return fmt.Errorf("MigrateDocEdges tagged_with: %w", err)
	}
	if err := m.db.WithContext(ctx).Table(m.tables.BlobReferences).
		Where("branch_id = ? AND from_blob_id = ? AND name = ?", branchID, oldBlobID, "references").
		Update("from_blob_id", newBlobID).Error; err != nil {
		return fmt.Errorf("MigrateDocEdges references: %w", err)
	}
	return nil
}

func (m *gitManager) branchHasDocEdges(ctx context.Context, branchID string) bool {
	for _, table := range []string{m.tables.BlobKeywordTags, m.tables.BlobReferences} {
		var ids []string
		err := m.db.WithContext(ctx).Table(table).Where("branch_id = ?", branchID).Limit(1).Pluck("branch_id", &ids).Error
		if err != nil || len(ids) > 0 {
			return true
		}
	}
	return false
}
