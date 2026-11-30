package mwanachamagit

import (
	"context"
	"fmt"

	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const convertBatchRows = 200

func copyRows[T any](ctx context.Context, from, to *gorm.DB, fromTable, toTable string) error {
	var rows []T
	if err := from.WithContext(ctx).Table(fromTable).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	return to.WithContext(ctx).Table(toTable).CreateInBatches(&rows, convertBatchRows).Error
}

func (r *convertRun) copyWorkState() error {
	o, n := r.old.manager, r.nm
	if err := n.db.WithContext(r.ctx).Table(n.tables.Repositories).Create(&r.repo).Error; err != nil {
		return err
	}
	if err := r.copyBranches(); err != nil {
		return err
	}
	if err := copyRows[models.Keyword](r.ctx, o.db, n.db, o.tables.Keywords, n.tables.Keywords); err != nil {
		return err
	}
	if err := copyRows[models.MergeRequest](r.ctx, o.db, n.db, o.tables.MergeRequests, n.tables.MergeRequests); err != nil {
		return err
	}
	if err := copyRows[models.ImportJob](r.ctx, o.db, n.db, o.tables.ImportJobs, n.tables.ImportJobs); err != nil {
		return err
	}
	if err := copyRows[models.FetchBranchJob](r.ctx, o.db, n.db, o.tables.FetchBranchJobs, n.tables.FetchBranchJobs); err != nil {
		return err
	}
	return r.copySettings()
}

func (r *convertRun) copySettings() error {
	for _, table := range r.nm.store.Spec().SettingsTables() {
		var rows []map[string]any
		if err := r.old.db.WithContext(r.ctx).Table(table).Find(&rows).Error; err != nil {
			continue
		}
		if len(rows) == 0 {
			continue
		}
		err := r.nm.db.WithContext(r.ctx).Table(table).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&rows, convertBatchRows).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *convertRun) oldBranches() ([]models.Branch, error) {
	var rows []models.Branch
	err := r.old.db.WithContext(r.ctx).Table(r.old.manager.tables.Branches).Order("created_at, id").Find(&rows).Error
	return rows, err
}

func (r *convertRun) copyBranches() error {
	branches, err := r.oldBranches()
	if err != nil {
		return err
	}
	for _, branch := range branches {
		if err := r.nm.db.WithContext(r.ctx).Table(r.nm.tables.Branches).Create(r.unplacedBranch(branch)).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *convertRun) unplacedBranch(branch models.Branch) *models.Branch {
	placed := branch
	placed.HeadCommitID, placed.SHA = "", ""
	return &placed
}

func (r *convertRun) tipOf(branch models.Branch) (string, error) {
	if branch.SHA != "" {
		return branch.SHA, nil
	}
	if branch.HeadCommitID == "" {
		return "", nil
	}
	return r.oldCommitSHA(branch.HeadCommitID)
}

func (r *convertRun) oldCommitSHA(id string) (string, error) {
	var shas []string
	err := r.old.db.WithContext(r.ctx).Table(r.old.manager.tables.Commits).Where("id = ?", id).Limit(1).Pluck("sha", &shas).Error
	if err != nil || len(shas) == 0 {
		return "", err
	}
	return shas[0], nil
}

func (r *convertRun) writeRefs() error {
	branches, err := r.oldBranches()
	if err != nil {
		return err
	}
	for _, branch := range branches {
		if branch.Deleted {
			continue
		}
		tip, err := r.tipOf(branch)
		if err != nil {
			return err
		}
		if tip == "" {
			continue
		}
		if err := r.moveRef(tip, &branch); err != nil {
			return fmt.Errorf("branch %s: %w", branch.Name, err)
		}
	}
	return r.writeRemainingCommits()
}

func (r *convertRun) moveRef(tip string, branch *models.Branch) error {
	tipHash := gogitplumbing.NewHash(tip)
	facts, err := r.nm.storePushedBlobBytes(r.ctx, r.old.repo, tipHash)
	if err != nil {
		return err
	}
	ref := convertedRef(branch)
	err = r.nm.db.WithContext(r.ctx).Transaction(func(tx *gorm.DB) error {
		if err := takeWriteLock(tx, r.nm.tables.Branches); err != nil {
			return err
		}
		scoped := r.nm.withDB(tx)
		indexed, err := scoped.indexPushedObjects(r.ctx, r.old.repo, r.repo, ref, zeroSHA, tip)
		if err != nil {
			return err
		}
		if err := scoped.storePushedObjects(r.ctx, r.old.repo, r.repo, tipHash, facts); err != nil {
			return err
		}
		if branch == nil {
			return nil
		}
		_, err = scoped.movePushedBranch(r.ctx, r.repo, ref, zeroSHA, indexed.head)
		return err
	})
	if err != nil || branch == nil {
		return err
	}
	return r.nm.db.WithContext(r.ctx).Table(r.nm.tables.Branches).Where("id = ?", branch.ID).Update("updated_at", branch.UpdatedAt).Error
}

func convertedRef(branch *models.Branch) string {
	if branch == nil {
		return "refs/convert/history"
	}
	return branchRefPrefix + branch.Name
}

func (r *convertRun) newCommitID(sha string) (string, error) {
	var ids []string
	err := r.nm.db.WithContext(r.ctx).Table(r.nm.tables.Commits).Where("sha = ?", sha).Limit(1).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return "", err
	}
	return ids[0], nil
}

func (r *convertRun) ensureCommit(sha string) (string, error) {
	id, err := r.newCommitID(sha)
	if err != nil || id != "" {
		return id, err
	}
	if err := r.moveRef(sha, nil); err != nil {
		return "", err
	}
	return r.newCommitID(sha)
}

func (r *convertRun) writeRemainingCommits() error {
	for _, c := range r.survey.commits {
		if _, err := r.ensureCommit(c.SHA); err != nil {
			return err
		}
	}
	return nil
}

func (r *convertRun) linkRows() error {
	if err := r.linkTags(); err != nil {
		return err
	}
	if err := r.linkDeletedBranches(); err != nil {
		return err
	}
	if err := r.restoreBlobEncodings(); err != nil {
		return err
	}
	return r.linkBlobRows()
}

func (r *convertRun) restoreBlobEncodings() error {
	var rows []models.Blob
	err := r.old.db.WithContext(r.ctx).Table(r.old.manager.tables.Blobs).
		Select("sha", "path", "encoding").Where("encoding <> ''").Find(&rows).Error
	if err != nil {
		return err
	}
	for _, row := range rows {
		err := r.nm.db.WithContext(r.ctx).Table(r.nm.tables.Blobs).
			Where("sha = ? AND path = ?", row.SHA, row.Path).Update("encoding", row.Encoding).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *convertRun) linkTags() error {
	var tags []models.Tag
	if err := r.old.db.WithContext(r.ctx).Table(r.old.manager.tables.Tags).Order("created_at, id").Find(&tags).Error; err != nil {
		return err
	}
	for _, tag := range tags {
		id, err := r.ensureCommit(tag.SHA)
		if err != nil {
			return err
		}
		tag.CommitID = id
		if err := r.nm.db.WithContext(r.ctx).Table(r.nm.tables.Tags).Create(&tag).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *convertRun) linkDeletedBranches() error {
	branches, err := r.oldBranches()
	if err != nil {
		return err
	}
	for _, branch := range branches {
		if !branch.Deleted {
			continue
		}
		sha, err := r.oldCommitSHA(branch.HeadCommitID)
		if err != nil {
			return err
		}
		id := ""
		if sha != "" {
			if id, err = r.newCommitID(sha); err != nil {
				return err
			}
		}
		updates := map[string]any{"head_commit_id": id, "sha": branch.SHA}
		if err := r.nm.db.WithContext(r.ctx).Table(r.nm.tables.Branches).Where("id = ?", branch.ID).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *convertRun) newBlobID(oldID string) (string, error) {
	var rows []models.Blob
	err := r.old.db.WithContext(r.ctx).Table(r.old.manager.tables.Blobs).Select("sha", "path").Where("id = ?", oldID).Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return r.nm.findRowIDBySHAAndPath(r.ctx, r.nm.tables.Blobs, rows[0].SHA, rows[0].Path)
}

func (r *convertRun) linkBlobRows() error {
	o, n := r.old.manager, r.nm
	var tagged []models.BlobKeywordTag
	if err := o.db.WithContext(r.ctx).Table(o.tables.BlobKeywordTags).Find(&tagged).Error; err != nil {
		return err
	}
	for _, row := range tagged {
		id, err := r.newBlobID(row.BlobID)
		if err != nil {
			return err
		}
		if id == "" {
			continue
		}
		row.BlobID = id
		err = n.db.WithContext(r.ctx).Table(n.tables.BlobKeywordTags).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
		if err != nil {
			return err
		}
	}
	var references []models.BlobReference
	if err := o.db.WithContext(r.ctx).Table(o.tables.BlobReferences).Find(&references).Error; err != nil {
		return err
	}
	for _, row := range references {
		from, err := r.newBlobID(row.FromBlobID)
		if err != nil {
			return err
		}
		to, err := r.newBlobID(row.ToBlobID)
		if err != nil {
			return err
		}
		if from == "" || to == "" {
			continue
		}
		row.FromBlobID, row.ToBlobID = from, to
		err = n.db.WithContext(r.ctx).Table(n.tables.BlobReferences).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
		if err != nil {
			return err
		}
	}
	return nil
}
