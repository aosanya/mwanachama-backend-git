package mwanachamagit

import (
	"context"
	"errors"
	"time"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"gorm.io/gorm"
)

func (m *gitManager) withDB(db *gorm.DB) *gitManager {
	scoped := *m
	scoped.db = db
	return &scoped
}

func (s *lazyStorage) readingThrough(ctx context.Context, m *gitManager) *lazyStorage {
	scoped := newLazyStorage(ctx, m)
	scoped.Storage = s.Storage
	return scoped
}

func (m *gitManager) recordFilePush(ctx context.Context, snap *fileSnapshot, cmd *packp.Command) error {
	start := time.Now()
	repoRow := snap.repo
	branchRef, newSHA := cmd.Name.String(), cmd.New.String()
	var indexed indexedPush
	var branchID string
	facts, err := m.storeFilePushBytes(ctx, snap, cmd.New)
	if err != nil {
		return err
	}
	m.moveWhenOverUnderLock(ctx)
	record := func() error {
		return m.recordFilePushRows(ctx, snap, cmd, facts, &indexed, &branchID)
	}
	if err := m.retryAfterMove(ctx, record); err != nil {
		return err
	}
	m.recordCommitInCatalog(ctx, repoRow.ID, indexed.head)
	m.ensureDefaultHeadFiles(ctx, repoRow.ID)
	m.announcePush(ctx, repoRow, branchRef, newSHA, branchID, indexed, start)
	m.moveWhenOverUnderLock(ctx)
	return nil
}

func (m *gitManager) recordFilePushRows(ctx context.Context, snap *fileSnapshot, cmd *packp.Command, facts pushedBlobFacts, indexed *indexedPush, branchID *string) error {
	repoRow := snap.repo
	branchRef, oldSHA, newSHA := cmd.Name.String(), cmd.Old.String(), cmd.New.String()
	return m.inWriteTransaction(ctx, func(scoped *gitManager) error {
		repo, err := gogit.Open(snap.storage.readingThrough(ctx, scoped), nil)
		if err != nil {
			return err
		}
		if err := scoped.requireBranchAt(ctx, repoRow.ID, branchRef, oldSHA); err != nil {
			return err
		}
		if *indexed, err = scoped.indexPushedObjects(ctx, repo, repoRow, branchRef, oldSHA, newSHA); err != nil {
			return err
		}
		if err = scoped.storePushedObjects(ctx, repo, repoRow, cmd.New, facts); err != nil {
			return err
		}
		*branchID, err = scoped.movePushedBranch(ctx, repoRow, branchRef, oldSHA, indexed.head)
		return err
	})
}

func (m *gitManager) storeFilePushBytes(ctx context.Context, snap *fileSnapshot, tip gogitplumbing.Hash) (pushedBlobFacts, error) {
	repo, err := gogit.Open(snap.storage.readingThrough(ctx, m), nil)
	if err != nil {
		return nil, err
	}
	return m.storePushedBlobBytes(ctx, repo, tip)
}

func (m *gitManager) inWriteTransaction(ctx context.Context, write func(scoped *gitManager) error) error {
	err := m.runWriteTransaction(ctx, write)
	if m.headIndex != nil && !m.headDropOnly && databaseIsFull(err) {
		dropping := *m
		dropping.headDropOnly = true
		err = dropping.runWriteTransaction(ctx, write)
	}
	return err
}

func (m *gitManager) runWriteTransaction(ctx context.Context, write func(scoped *gitManager) error) error {
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := takeWriteLock(tx, m.tables.Branches); err != nil {
			return err
		}
		return write(m.withDB(tx))
	})
}

func takeWriteLock(tx *gorm.DB, table string) error {
	return tx.Table(table).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error
}

func acceptedRefs(status *packp.ReportStatus) map[string]bool {
	accepted := map[string]bool{}
	if status.UnpackStatus != "ok" {
		return accepted
	}
	for _, cs := range status.CommandStatuses {
		if cs.Status == "ok" {
			accepted[cs.ReferenceName.String()] = true
		}
	}
	return accepted
}

func pushFailureMessage(err error) string {
	if errors.Is(err, errStalePush) {
		return errStalePush.Error()
	}
	var refusal pushRefusal
	if errors.As(err, &refusal) {
		return refusal.Error()
	}
	if databaseIsFull(err) {
		return ErrRepositoryFull.Error()
	}
	return "the hub could not record this push: " + err.Error()
}
