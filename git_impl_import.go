package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"gorm.io/gorm"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

// importJobStatus values used as the "status" column of the ImportJob row.
const (
	importStatusPending   = "pending"
	importStatusRunning   = "running"
	importStatusCompleted = "completed"
	importStatusFailed    = "failed"
	importStatusCancelled = "cancelled"
)

// branchStatus values for the Branch row "status" column (lazy import v2).
const (
	branchStatusStub        = "stub"
	branchStatusFetching    = "fetching"
	branchStatusFetched     = "fetched"
	branchStatusFetchFailed = "fetch_failed"
)

// cloneRootDir returns the persistent directory that holds the bare clone for
// this import job.  If the directory already exists (e.g., from a previous
// failed run) it is removed and recreated so that PlainClone always starts
// with an empty target.
func clonesRoot() string {
	return filepath.Join(os.TempDir(), "mwanachama-backend-git-clones")
}

func cloneRootDir(jobID string) (string, error) {
	base := filepath.Join(clonesRoot(), jobID)
	if err := os.RemoveAll(base); err != nil {
		return "", fmt.Errorf("cloneRootDir remove stale %s: %w", base, err)
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("cloneRootDir %s: %w", base, err)
	}
	return base, nil
}

// importCancelEntry holds the cancel function and in-memory progress log for an
// in-flight import goroutine. A pointer is stored in importJobs so that step
// messages can be appended without replacing the map entry.
type importCancelEntry struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	steps  []string
}

// appendStep adds a progress message to the entry.
func (e *importCancelEntry) appendStep(msg string) {
	e.mu.Lock()
	e.steps = append(e.steps, msg)
	e.mu.Unlock()
}

// getSteps returns a copy of the current progress steps.
func (e *importCancelEntry) getSteps() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.steps))
	copy(out, e.steps)
	return out
}

// importJobsMu guards importJobs.
var importJobsMu sync.Mutex

// importJobs maps jobID → cancel entry for all active (pending/running) import goroutines.
// Goroutines remove their entry on completion, failure, or cancellation.
var importJobs = make(map[string]*importCancelEntry)

// appendImportStep appends a progress message for the given job (no-op if terminal).
func appendImportStep(jobID, msg string) {
	importJobsMu.Lock()
	entry, ok := importJobs[jobID]
	importJobsMu.Unlock()
	if ok {
		entry.appendStep(msg)
	}
}

func (m *gitManager) ImportRepo(ctx context.Context, req ImportRepoRequest) (models.ImportJob, error) {
	var repoCount int64
	if err := m.db.WithContext(ctx).Table(m.tables.Repositories).
		Where("NOT deleted").Count(&repoCount).Error; err != nil {
		return models.ImportJob{}, plainStoreError(fmt.Errorf("ImportRepo: check existing repos: %w", err))
	}
	if repoCount > 0 {
		return models.ImportJob{}, ErrRepoAlreadyExists
	}

	var activeCount int64
	if err := m.db.WithContext(ctx).Table(m.tables.ImportJobs).
		Where("status IN ? AND NOT deleted", []string{importStatusPending, importStatusRunning}).
		Count(&activeCount).Error; err != nil {
		return models.ImportJob{}, plainStoreError(fmt.Errorf("ImportRepo: check active jobs: %w", err))
	}
	if activeCount > 0 {
		return models.ImportJob{}, ErrImportInProgress
	}

	now := models.NowRFC3339()
	if req.DefaultBranch == "" {
		req.DefaultBranch = "main"
	}
	jobRow := models.ImportJob{
		Name:          req.Name,
		SourceURL:     req.SourceURL,
		DefaultBranch: req.DefaultBranch,
		Status:        importStatusPending,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	ensureID(&jobRow)
	if err := m.retryAfterMove(ctx, func() error {
		return m.db.WithContext(ctx).Table(m.tables.ImportJobs).Create(&jobRow).Error
	}); err != nil {
		return models.ImportJob{}, plainStoreError(fmt.Errorf("ImportRepo: create job row: %w", err))
	}
	jobID := jobRow.ID
	job := jobRow

	jobCtx, cancel := context.WithCancel(context.Background())
	entry := &importCancelEntry{cancel: cancel}
	importJobsMu.Lock()
	importJobs[jobID] = entry
	importJobsMu.Unlock()

	go m.runImport(jobCtx, jobID, req, req.DefaultBranch)

	return job, nil
}

// GetImportStatus returns the current state of an import job.
// Returns [ErrImportJobNotFound] if no job with the given ID exists.
func (m *gitManager) GetImportStatus(ctx context.Context, jobID string) (models.ImportJob, error) {
	var row models.ImportJob
	err := m.db.WithContext(ctx).Table(m.tables.ImportJobs).Where("id = ?", jobID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.ImportJob{}, ErrImportJobNotFound
		}
		return models.ImportJob{}, plainStoreError(fmt.Errorf("GetImportStatus %s: %w", jobID, err))
	}
	job := row
	applyUnrecordedClosure(jobID, &job.Status, &job.ErrorMessage)
	importJobsMu.Lock()
	entry, ok := importJobs[jobID]
	importJobsMu.Unlock()
	if ok {
		job.ProgressSteps = entry.getSteps()
	}
	return job, nil
}

func (m *gitManager) CancelImport(ctx context.Context, jobID string) error {
	job, err := m.GetImportStatus(ctx, jobID)
	if err != nil {
		return err
	}

	switch job.Status {
	case importStatusCompleted, importStatusFailed, importStatusCancelled:
		return ErrImportJobNotCancellable
	}

	importJobsMu.Lock()
	entry, ok := importJobs[jobID]
	importJobsMu.Unlock()
	if ok {
		entry.cancel()
	}

	if err := m.saveImportJobStatus(context.Background(), jobID, importStatusCancelled, ""); err != nil {
		return plainStoreError(fmt.Errorf("CancelImport %s: %w", jobID, err))
	}
	return nil
}

func (m *gitManager) runImport(ctx context.Context, jobID string, req ImportRepoRequest, defaultBranch string) {
	defer func() {
		importJobsMu.Lock()
		delete(importJobs, jobID)
		importJobsMu.Unlock()
	}()

	runStart := time.Now()
	appendImportStep(jobID, "Starting import…")

	if err := m.saveImportJobStatus(ctx, jobID, importStatusRunning, ""); err != nil {
		if ctx.Err() == nil {
			m.failImportJob(ctx, jobID, plainStoreError(fmt.Errorf("import job %s: mark running: %w", jobID, err)).Error())
		}
		return
	}

	cloneDir, err := cloneRootDir(jobID)
	if err != nil {
		m.failImportJob(ctx, jobID, fmt.Sprintf("allocate clone dir: %v", plainCloneError(err)))
		return
	}

	appendImportStep(jobID, fmt.Sprintf("Cloning %s (shallow, all branches)…", req.SourceURL))
	t0 := time.Now()
	log.Printf("[import] job=%s: starting bare shallow clone of %s", jobID, req.SourceURL)
	cloneOpts := &gogit.CloneOptions{
		URL:          req.SourceURL,
		Depth:        1,
		SingleBranch: false,
		Tags:         gogit.NoTags,
	}
	repo, err := gogit.PlainCloneContext(ctx, cloneDir, true, cloneOpts)
	if err != nil {
		if ctx.Err() != nil {
			m.closeImportJob(jobID, importStatusCancelled, "")
			m.publish(context.Background(), TopicRepoImportCancelled, RepoImportCancelledPayload{JobID: jobID})
			return
		}
		m.failImportJob(ctx, jobID, fmt.Sprintf("bare shallow clone %s: %v", req.SourceURL, plainCloneError(err)))
		return
	}
	log.Printf("[import] job=%s: bare shallow clone done in %s", jobID, time.Since(t0))
	if err := m.refuseOversizedDefaultBranch(repo, defaultBranch); err != nil {
		m.failImportJob(ctx, jobID, plainCloneError(err).Error())
		return
	}
	appendImportStep(jobID, "Clone complete. Discovering branches…")

	now := models.NowRFC3339()
	repoRow := models.Repository{
		Name:          req.Name,
		Description:   req.Description,
		DefaultBranch: defaultBranch,
		SourceURL:     req.SourceURL,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	repoRow.BareClonePath = cloneDir
	ensureID(&repoRow)
	if err := m.retryAfterMove(ctx, func() error {
		return m.db.WithContext(ctx).Table(m.tables.Repositories).Create(&repoRow).Error
	}); err != nil {
		m.failImportJob(ctx, jobID, plainStoreError(fmt.Errorf("import job %s: create Repository row: %w", jobID, err)).Error())
		return
	}
	repoID := repoRow.ID
	appendImportStep(jobID, fmt.Sprintf("Repository row created (id=%s).", repoID))

	refs, err := repo.References()
	if err != nil {
		m.failImportJob(ctx, jobID, fmt.Sprintf("list refs: %v", plainCloneError(err)))
		return
	}

	var branchCount int
	seenBranches := make(map[string]bool)
	if err := refs.ForEach(func(ref *gogitplumbing.Reference) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		var branchName string
		switch {
		case ref.Name().IsBranch():
			branchName = ref.Name().Short()
		case ref.Name().IsRemote():
			short := ref.Name().Short()
			const prefix = "origin/"
			if !strings.HasPrefix(short, prefix) {
				return nil
			}
			branchName = strings.TrimPrefix(short, prefix)
			if branchName == "HEAD" || branchName == "" {
				return nil
			}
		default:
			return nil
		}

		if seenBranches[branchName] {
			return nil
		}
		seenBranches[branchName] = true

		branchCount++
		appendImportStep(jobID, fmt.Sprintf("Creating stub branch: %s", branchName))
		return m.retryAfterMove(ctx, func() error {
			return m.upsertStubBranchNamed(ctx, branchName, ref.Hash().String(), repoID, req.SourceURL, now)
		})
	}); err != nil {
		if ctx.Err() != nil {
			m.closeImportJob(jobID, importStatusCancelled, "")
			m.publish(context.Background(), TopicRepoImportCancelled, RepoImportCancelledPayload{JobID: jobID})
			return
		}
		m.failImportJob(ctx, jobID, plainStoreError(fmt.Errorf("import job %s: walk refs: %w", jobID, err)).Error())
		return
	}
	appendImportStep(jobID, fmt.Sprintf("%d branch stub(s) discovered.", branchCount))

	appendImportStep(jobID, fmt.Sprintf("Auto-fetching default branch %q…", defaultBranch))
	var defaultBranchRow models.Branch
	err = m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("repository_id = ? AND name = ? AND NOT deleted", repoID, defaultBranch).First(&defaultBranchRow).Error
	if err == nil {
		_, fetchErr := m.FetchBranch(ctx, FetchBranchRequest{RepoID: repoID, BranchID: defaultBranchRow.ID})
		if fetchErr != nil {
			appendImportStep(jobID, fmt.Sprintf("Auto-fetch for %q skipped: %v", defaultBranch, fetchErr))
		} else {
			appendImportStep(jobID, fmt.Sprintf("Default branch %q fetch started in background.", defaultBranch))
		}
	} else {
		appendImportStep(jobID, fmt.Sprintf("Default branch %q not found in stubs; skipping auto-fetch.", defaultBranch))
	}

	m.publish(ctx, TopicRepoImported, RepoImportedPayload{JobID: jobID})
	m.closeImportJob(jobID, importStatusCompleted, "")
	log.Printf("[import] job=%s: import phase done (stub+auto-fetch triggered) — total elapsed %s", jobID, time.Since(runStart))
}

func (m *gitManager) upsertStubBranchNamed(ctx context.Context, branchName, tipSHA, repoID, sourceURL, now string) error {
	var existing models.Branch
	err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("repository_id = ? AND name = ? AND NOT deleted", repoID, branchName).First(&existing).Error
	switch {
	case err == nil:
		updates := map[string]any{
			"sha":        tipSHA,
			"status":     branchStatusStub,
			"source_url": sourceURL,
			"updated_at": now,
		}
		if err := m.db.WithContext(ctx).Table(m.tables.Branches).
			Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("stub branch %s: update: %w", branchName, err)
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		row := models.Branch{
			Name:      branchName,
			SHA:       tipSHA,
			CreatedAt: now,
			UpdatedAt: now,
		}
		row.RepositoryID = repoID
		row.Status = branchStatusStub
		row.SourceURL = sourceURL
		ensureID(&row)
		if err := m.db.WithContext(ctx).Table(m.tables.Branches).Create(&row).Error; err != nil {
			return fmt.Errorf("stub branch %s: create: %w", branchName, err)
		}
	default:
		return fmt.Errorf("stub branch %s: list: %w", branchName, err)
	}
	return nil
}

// ── helpers ──────────────────────────────────────────────────────────────────

// updateImportJobStatus transitions an ImportJob row to the given status.
func (m *gitManager) updateImportJobStatus(ctx context.Context, jobID, status, errMsg string) error {
	return m.db.WithContext(ctx).Table(m.tables.ImportJobs).Where("id = ?", jobID).Updates(map[string]any{
		"status":        status,
		"error_message": errMsg,
		"updated_at":    models.NowRFC3339(),
	}).Error
}

func (m *gitManager) saveImportJobStatus(ctx context.Context, jobID, status, errMsg string) error {
	return m.retryAfterMove(ctx, func() error { return m.updateImportJobStatus(ctx, jobID, status, errMsg) })
}

func (m *gitManager) closeImportJob(jobID, status, errMsg string) {
	if err := m.saveImportJobStatus(context.Background(), jobID, status, errMsg); err != nil {
		log.Printf("[import] job=%s: WARNING failed to mark import %s: %v", jobID, status, err)
		rememberUnrecordedClosure(jobID, status, errMsg)
	}
}

func plainCloneError(cause error) error {
	var pathError *fs.PathError
	var linkError *os.LinkError
	if errors.As(cause, &pathError) || errors.As(cause, &linkError) || errors.Is(cause, syscall.ENOSPC) {
		return repositoryUnreadable(cause)
	}
	return cause
}

func (m *gitManager) failImportJob(ctx context.Context, jobID, errMsg string) {
	log.Printf("[import] job=%s: FAILED — %s", jobID, errMsg)
	m.closeImportJob(jobID, importStatusFailed, errMsg)
	m.publish(ctx, TopicRepoImportFailed, RepoImportFailedPayload{JobID: jobID, ErrorMessage: errMsg})
}
