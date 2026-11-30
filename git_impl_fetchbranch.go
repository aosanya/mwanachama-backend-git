package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	gogitobject "github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

// fetchJobStatus values for the FetchBranchJob row "status" column.
const (
	fetchJobStatusPending   = "pending"
	fetchJobStatusRunning   = "running"
	fetchJobStatusCompleted = "completed"
	fetchJobStatusFailed    = "failed"
)

// fetchCancelEntry holds the cancel function for an in-flight fetch goroutine.
type fetchCancelEntry struct {
	cancel context.CancelFunc
}

// fetchJobsMu guards fetchJobs.
var fetchJobsMu sync.Mutex

// fetchJobs maps jobID → cancel entry for all active fetch goroutines.
var fetchJobs = make(map[string]fetchCancelEntry)

func (m *gitManager) FetchBranch(ctx context.Context, req FetchBranchRequest) (models.FetchBranchJob, error) {
	var branchRow models.Branch
	err := m.db.WithContext(ctx).Table(m.tables.Branches).
		Where("id = ? AND NOT deleted", req.BranchID).First(&branchRow).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.FetchBranchJob{}, ErrBranchNotFound
		}
		return models.FetchBranchJob{}, plainStoreError(fmt.Errorf("FetchBranch %s: get branch: %w", req.BranchID, err))
	}
	if branchRow.Status == branchStatusFetching || branchRow.Status == branchStatusFetched {
		return models.FetchBranchJob{}, ErrBranchAlreadyFetched
	}

	if branchRow.HeadCommitID != "" && !branchWaitsForItsHistory(branchRow) {
		return m.createFetchJob(ctx, req.RepoID, branchRow, fetchJobStatusCompleted, branchStatusFetched)
	}

	job, err := m.createFetchJob(ctx, req.RepoID, branchRow, fetchJobStatusPending, branchStatusFetching)
	if err != nil {
		return models.FetchBranchJob{}, err
	}

	jobCtx, cancel := context.WithCancel(context.Background())
	fetchJobsMu.Lock()
	fetchJobs[job.ID] = fetchCancelEntry{cancel: cancel}
	fetchJobsMu.Unlock()

	go m.runFetchBranch(jobCtx, job.ID, req.RepoID, req.BranchID, branchRow.Name)

	return job, nil
}

func branchWaitsForItsHistory(branch models.Branch) bool {
	return branch.Status == branchStatusStub || branch.Status == branchStatusFetchFailed
}

func (m *gitManager) createFetchJob(ctx context.Context, repoID string, branch models.Branch, jobStatus, branchStatus string) (models.FetchBranchJob, error) {
	now := models.NowRFC3339()
	job := models.FetchBranchJob{
		RepoID: repoID, BranchName: branch.Name,
		Status: jobStatus, CreatedAt: now, UpdatedAt: now,
	}
	ensureID(&job)
	err := m.retryAfterMove(ctx, func() error {
		return m.inWriteTransaction(ctx, func(scoped *gitManager) error {
			if err := scoped.db.Table(scoped.tables.FetchBranchJobs).Create(&job).Error; err != nil {
				return fmt.Errorf("create job row: %w", err)
			}
			if err := scoped.updateBranchFetchStatus(ctx, branch.ID, branchStatus, ""); err != nil {
				return fmt.Errorf("mark branch %s: %w", branchStatus, err)
			}
			return nil
		})
	})
	if err != nil {
		return models.FetchBranchJob{}, plainStoreError(fmt.Errorf("FetchBranch %s: %w", branch.ID, err))
	}
	return job, nil
}

// GetFetchBranchStatus returns the current state of a fetch job.
// Returns [ErrImportJobNotFound] if no job with the given ID exists.
func (m *gitManager) GetFetchBranchStatus(ctx context.Context, jobID string) (models.FetchBranchJob, error) {
	var row models.FetchBranchJob
	err := m.db.WithContext(ctx).Table(m.tables.FetchBranchJobs).Where("id = ?", jobID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.FetchBranchJob{}, ErrImportJobNotFound
		}
		return models.FetchBranchJob{}, plainStoreError(fmt.Errorf("GetFetchBranchStatus %s: %w", jobID, err))
	}
	applyUnrecordedClosure(jobID, &row.Status, &row.ErrorMessage)
	return row, nil
}

func (m *gitManager) runFetchBranch(ctx context.Context, jobID, repoID, branchID, branchName string) {
	runStart := time.Now()
	log.Printf("[fetchbranch] job=%s branch=%q repoID=%s: starting", jobID, branchName, repoID)
	defer func() {
		fetchJobsMu.Lock()
		delete(fetchJobs, jobID)
		fetchJobsMu.Unlock()
	}()

	fail := func(msg string) {
		if ctx.Err() != nil {
			msg = "context cancelled"
		}
		log.Printf("[fetchbranch] job=%s branch=%q: FAILED — %s (elapsed %s)", jobID, branchName, msg, time.Since(runStart))
		m.recordFetchFailure(context.Background(), jobID, branchID, msg)
	}
	failStoring := func(step string, cause error) {
		fail(plainStoreError(fmt.Errorf("fetch job %s branch %q: %s: %w", jobID, branchName, step, cause)).Error())
	}

	if err := m.retryAfterMove(ctx, func() error { return m.updateFetchJobStatus(ctx, jobID, fetchJobStatusRunning, "") }); err != nil {
		failStoring("mark job running", err)
		return
	}

	var repoRow models.Repository
	if err := m.db.WithContext(ctx).Table(m.tables.Repositories).Where("id = ?", repoID).First(&repoRow).Error; err != nil {
		failStoring("get repository row", err)
		return
	}
	sourceURL := repoRow.SourceURL
	if sourceURL == "" {
		var branchRow models.Branch
		if err := m.db.WithContext(ctx).Table(m.tables.Branches).Where("id = ?", branchID).First(&branchRow).Error; err == nil {
			sourceURL = branchRow.SourceURL
		}
	}

	repo, newCloneDir, err := m.deepenClone(ctx, repoID, jobID, branchName, sourceURL)
	if err != nil {
		fail(fmt.Sprintf("full clone branch=%q: %v", branchName, plainCloneError(err)))
		return
	}
	copyIsKept := false
	defer func() {
		if !copyIsKept {
			removeFetchCopy(newCloneDir)
		}
	}()

	ref, err := findBranchRef(repo, branchName)
	if err != nil {
		fail(fmt.Sprintf("find ref for branch=%q: %v", branchName, err))
		return
	}

	if err := m.refuseOversizedHistory(repo, ref.Hash()); err != nil {
		fail(plainCloneError(err).Error())
		return
	}

	older, releaseCopies, err := m.carryOverOlderCopy(ctx, repoID, newCloneDir)
	if err != nil {
		fail(plainCloneError(err).Error())
		return
	}
	defer releaseCopies()

	head, err := m.storeFetchedBranch(ctx, fetchedBranch{
		jobID: jobID, repoID: repoID, branchID: branchID, cloneDir: newCloneDir, repo: repo, ref: ref,
	})
	if err != nil {
		failStoring("store fetched branch", err)
		return
	}
	copyIsKept = true
	removeSupersededCopy(older, newCloneDir)
	releaseCopies()

	bg := context.Background()
	m.recordCommitInCatalog(bg, repoID, head)
	m.publish(bg, TopicBranchFetched, BranchFetchedPayload{JobID: jobID, BranchID: branchID})
	m.moveWhenOverUnderLock(bg)
	log.Printf("[fetchbranch] job=%s branch=%q: ALL DONE — total elapsed %s", jobID, branchName, time.Since(runStart))
}

type fetchedBranch struct {
	jobID    string
	repoID   string
	branchID string
	cloneDir string
	repo     *gogit.Repository
	ref      *gogitplumbing.Reference
}

func (m *gitManager) storeFetchedBranch(ctx context.Context, fetched fetchedBranch) (models.Commit, error) {
	var head models.Commit
	m.moveWhenOverUnderLock(ctx)
	var err error
	for attempt := 0; attempt < writeAttemptsMax; attempt++ {
		err = m.retryAfterMove(ctx, func() error {
			return m.inWriteTransaction(ctx, func(scoped *gitManager) error {
				var err error
				head, err = scoped.writeFetchedRows(ctx, fetched)
				return err
			})
		})
		if !errors.Is(err, ErrMergeConcurrencyConflict) {
			break
		}
	}
	return head, err
}

func (m *gitManager) writeFetchedRows(ctx context.Context, fetched fetchedBranch) (models.Commit, error) {
	var none models.Commit
	if err := m.db.WithContext(ctx).Table(m.tables.Repositories).Where("id = ?", fetched.repoID).
		Updates(map[string]any{"bare_clone_path": fetched.cloneDir, "updated_at": models.NowRFC3339()}).Error; err != nil {
		return none, fmt.Errorf("save clone path: %w", err)
	}
	if err := m.walkCommitsOnly(ctx, fetched.repo, fetched.ref, map[string]bool{}); err != nil {
		return none, fmt.Errorf("walk commits: %w", err)
	}
	tipSHA := fetched.ref.Hash().String()
	tipCommit, err := fetched.repo.CommitObject(fetched.ref.Hash())
	if err != nil {
		return none, fmt.Errorf("resolve tip commit %s: %w", shortSHA(tipSHA), err)
	}
	tipTree, err := tipCommit.Tree()
	if err != nil {
		return none, fmt.Errorf("resolve tip tree: %w", err)
	}
	rootTreeID, err := m.upsertTreeMetadataWithEdges(ctx, fetched.repo, tipTree, "", models.NowRFC3339())
	if err != nil {
		return none, fmt.Errorf("walk tip tree: %w", err)
	}
	head, err := m.commitBySHA(ctx, tipSHA)
	if err != nil {
		return none, fmt.Errorf("find tip commit row %s: %w", shortSHA(tipSHA), err)
	}
	if rootTreeID != "" {
		if err := m.db.WithContext(ctx).Table(m.tables.Commits).Where("id = ?", head.ID).
			Update("tree_id", rootTreeID).Error; err != nil {
			return none, fmt.Errorf("set tip commit tree: %w", err)
		}
	}
	head, err = m.joinSavesToFetchedHead(ctx, fetched.branchID, head)
	if err != nil {
		return none, fmt.Errorf("advance branch head: %w", err)
	}
	if err := m.updateBranchFetchStatus(ctx, fetched.branchID, branchStatusFetched, ""); err != nil {
		return none, fmt.Errorf("mark branch fetched: %w", err)
	}
	if err := m.updateFetchJobStatus(ctx, fetched.jobID, fetchJobStatusCompleted, ""); err != nil {
		return none, fmt.Errorf("mark job completed: %w", err)
	}
	return head, nil
}

func (m *gitManager) withoutCatalog() *gitManager {
	scoped := *m
	scoped.catalog = nil
	return &scoped
}

func (m *gitManager) recordFetchFailure(ctx context.Context, jobID, branchID, msg string) {
	err := m.retryAfterMove(ctx, func() error {
		return m.inWriteTransaction(ctx, func(scoped *gitManager) error {
			if err := scoped.updateFetchJobStatus(ctx, jobID, fetchJobStatusFailed, msg); err != nil {
				return err
			}
			return scoped.updateBranchFetchStatus(ctx, branchID, branchStatusFetchFailed, msg)
		})
	})
	if err != nil {
		log.Printf("[fetchbranch] job=%s: WARNING failed to record the failure: %v", jobID, err)
		rememberUnrecordedClosure(jobID, fetchJobStatusFailed, msg)
	}
}

func (m *gitManager) deepenClone(ctx context.Context, repoID, jobID, branchName, sourceURL string) (*gogit.Repository, string, error) {
	if sourceURL == "" {
		return nil, "", fmt.Errorf("deepenClone: source_url is empty for branch %q", branchName)
	}
	dir, err := cloneRootDir(fetchCopyName(repoID, jobID, branchName))
	if err != nil {
		return nil, "", fmt.Errorf("deepenClone: create temp dir: %w", err)
	}
	cloneRef := gogitplumbing.ReferenceName("refs/heads/" + branchName)
	repo, err := gogit.PlainCloneContext(ctx, dir, true, &gogit.CloneOptions{
		URL:           sourceURL,
		SingleBranch:  true,
		ReferenceName: cloneRef,
		Tags:          gogit.NoTags,
	})
	if err != nil {
		removeFetchCopy(dir)
		return nil, "", fmt.Errorf("deepenClone: clone branch %q: %w", branchName, err)
	}
	return repo, dir, nil
}

func fetchCopyName(repoID, jobID, branchName string) string {
	return repoID + "-" + jobID + "-" + strings.ReplaceAll(branchName, "/", "_") + "-full"
}

func removeFetchCopy(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		log.Printf("[fetchbranch] WARNING could not remove the copy %s: %v", dir, err)
	}
}

// walkCommitsOnly walks all commits reachable from ref and upserts Commit
// rows in one batch, then links their parents (linkCommitParents) so Log can
// walk the fetched history. seenSHAs deduplicates across multiple FetchBranch
// calls.
func (m *gitManager) walkCommitsOnly(ctx context.Context, repo *gogit.Repository, ref *gogitplumbing.Reference, seenSHAs map[string]bool) error {
	iter, err := repo.Log(&gogit.LogOptions{
		From:  ref.Hash(),
		Order: gogit.LogOrderCommitterTime,
	})
	if err != nil {
		return fmt.Errorf("log %s: %w", ref.Name().Short(), err)
	}
	defer iter.Close()

	now := models.NowRFC3339()
	var rows []models.Commit
	parentSHAs := map[string][]string{}
	if err := iter.ForEach(func(c *gogitobject.Commit) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sha := c.Hash.String()
		if seenSHAs[sha] {
			return nil
		}
		seenSHAs[sha] = true
		for _, p := range c.ParentHashes {
			parentSHAs[sha] = append(parentSHAs[sha], p.String())
		}
		rows = append(rows, models.Commit{
			SHA:            sha,
			Message:        c.Message,
			AuthorName:     c.Author.Name,
			AuthorEmail:    c.Author.Email,
			AuthorAt:       c.Author.When.UTC().Format(time.RFC3339),
			CommitterName:  c.Committer.Name,
			CommitterEmail: c.Committer.Email,
			CommittedAt:    c.Committer.When.UTC().Format(time.RFC3339),
			CreatedAt:      now,
		})
		return nil
	}); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	t0 := time.Now()
	ensureID(&rows)
	err = m.db.WithContext(ctx).Table(m.tables.Commits).CreateInBatches(&rows, 200).Error
	if elapsed := time.Since(t0); elapsed > 500*time.Millisecond {
		log.Printf("[fetchbranch] SLOW bulk-insert %d commits took %s", len(rows), elapsed)
	}
	if err != nil {
		return err
	}
	return m.linkCommitParents(ctx, rows, parentSHAs)
}

func (m *gitManager) upsertTreeMetadataWithEdges(ctx context.Context, repo *gogit.Repository, tree *gogitobject.Tree, pathPrefix, now string) (string, error) {
	treeID, err := m.fetchedTreeRowID(ctx, repo, tree, pathPrefix, now)
	if err != nil {
		return "", err
	}

	for _, entry := range tree.Entries {
		if ctx.Err() != nil {
			return treeID, ctx.Err()
		}
		var entryPath string
		if pathPrefix == "" {
			entryPath = entry.Name
		} else {
			entryPath = pathPrefix + "/" + entry.Name
		}
		if entry.Mode.IsFile() {
			blobID, err := m.upsertBlobMetadataWithID(ctx, repo, entry, entryPath, now)
			if err != nil {
				return treeID, err
			}
			if blobID != "" && !m.treesAsEntries() {
				if err := m.db.WithContext(ctx).Table(m.tables.TreeBlobs).
					Clauses(clause.OnConflict{DoNothing: true}).
					Create(&models.TreeBlob{TreeID: treeID, BlobID: blobID}).Error; err != nil {
					return treeID, fmt.Errorf("link tree_blobs path=%q: %w", entryPath, err)
				}
			}
		} else {
			subTree, err := repo.TreeObject(entry.Hash)
			if err != nil {
				log.Printf("[upsertTree] SKIP subtree path=%q sha=%s: TreeObject err=%v", entryPath, entry.Hash.String()[:8], err)
				continue
			}
			subTreeID, err := m.upsertTreeMetadataWithEdges(ctx, repo, subTree, entryPath, now)
			if err != nil {
				return treeID, err
			}
			if subTreeID != "" {
				if err := m.db.WithContext(ctx).Table(m.tables.TreeSubtrees).
					Clauses(clause.OnConflict{DoNothing: true}).
					Create(&models.TreeSubtree{TreeID: treeID, SubtreeID: subTreeID}).Error; err != nil {
					return treeID, fmt.Errorf("link tree_subtrees path=%q: %w", entryPath, err)
				}
			}
		}
	}
	return treeID, nil
}

// upsertBlobMetadataWithID creates a Blob row with sha, path, name,
// extension, and size — content is omitted for lazy population by ReadFile
// (GIT-023e). Returns the row ID of the created blob.
func (m *gitManager) upsertBlobMetadataWithID(ctx context.Context, repo *gogit.Repository, entry gogitobject.TreeEntry, fullPath, now string) (string, error) {
	blobSHA := entry.Hash.String()

	// Size: read from the storer only when the raw object bytes are available
	// (i.e. objects that were pushed, not import-job metadata-only entities).
	// For metadata-only blobs we use size 0 — it will be backfilled lazily.
	var blobSize int64
	if err := repo.Storer.HasEncodedObject(entry.Hash); err == nil {
		if blobObj, blobErr := repo.BlobObject(entry.Hash); blobErr == nil {
			blobSize = blobObj.Size
		}
	}

	ext := strings.TrimPrefix(filepath.Ext(entry.Name), ".")
	name := filepath.Base(fullPath)

	row := models.Blob{
		SHA:       blobSHA,
		Path:      fullPath,
		Name:      name,
		Extension: ext,
		Size:      blobSize,
		CreatedAt: now,
	}
	ensureID(&row)
	if err := m.db.WithContext(ctx).Table(m.tables.Blobs).Create(&row).Error; err != nil {
		return "", fmt.Errorf("create blob metadata %s path=%q: %w", blobSHA, fullPath, err)
	}
	return row.ID, nil
}

// updateFetchJobStatus transitions a FetchBranchJob row to the given status.
func (m *gitManager) updateFetchJobStatus(ctx context.Context, jobID, status, errMsg string) error {
	return m.db.WithContext(ctx).Table(m.tables.FetchBranchJobs).Where("id = ?", jobID).Updates(map[string]any{
		"status":        status,
		"error_message": errMsg,
		"updated_at":    models.NowRFC3339(),
	}).Error
}

// updateBranchFetchStatus patches the Branch row status and optional error_message.
func (m *gitManager) updateBranchFetchStatus(ctx context.Context, branchID, status, errMsg string) error {
	updates := map[string]any{
		"status":     status,
		"updated_at": models.NowRFC3339(),
	}
	if errMsg != "" {
		updates["error_message"] = errMsg
	}
	return m.db.WithContext(ctx).Table(m.tables.Branches).Where("id = ?", branchID).Updates(updates).Error
}

// findBranchRef resolves a branch name to a reference in the local clone.
// Checks refs/heads/<name> first, then refs/remotes/origin/<name>.
func findBranchRef(repo *gogit.Repository, branchName string) (*gogitplumbing.Reference, error) {
	candidates := []gogitplumbing.ReferenceName{
		gogitplumbing.ReferenceName("refs/heads/" + branchName),
		gogitplumbing.ReferenceName("refs/remotes/origin/" + branchName),
	}
	for _, name := range candidates {
		ref, err := repo.Reference(name, true)
		if err == nil {
			return ref, nil
		}
	}
	return nil, fmt.Errorf("branch %q not found in local clone", branchName)
}

func (m *gitManager) fetchedTreeRowID(ctx context.Context, repo *gogit.Repository, tree *gogitobject.Tree, pathPrefix, now string) (string, error) {
	treeSHA := tree.Hash.String()
	if m.treesAsEntries() {
		raw, err := encodedBytes(repo, gogitplumbing.TreeObject, tree.Hash)
		if err != nil {
			return "", fmt.Errorf("read tree %s: %w", shortSHA(treeSHA), err)
		}
		id, _, err := m.storeTree(ctx, raw)
		return id, err
	}
	treeRow := models.Tree{SHA: treeSHA, Path: pathPrefix, CreatedAt: now}
	ensureID(&treeRow)
	if err := m.db.WithContext(ctx).Table(m.tables.Trees).Create(&treeRow).Error; err != nil {
		return "", fmt.Errorf("create tree %s path=%q: %w", treeSHA, pathPrefix, err)
	}
	return treeRow.ID, nil
}
