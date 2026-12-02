// git.go defines the flat [GitManager] interface for mwanachama-backend-git.
//
// A single flat interface: all domain operations — repository
// lifecycle, branches, tags, merge requests, file writes, and history — are
// methods on [GitManager]. Callers (an HTTP handler in mwanachama-backend-api-gateway)
// hold the interface, never the concrete type. The method set is unchanged
// across the entitygraph->GORM storage migration — see this repo's
// CLAUDE.md — only [NewGitManager]'s signature and everything behind it
// changed shape.
package mwanachamagit

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
	"github.com/aosanya/mwanachama-backend-shared/events"
	"github.com/aosanya/mwanachama-backend-shared/spec"
)

// Repository, Branch, MergeRequest, Tag, Keyword, ImportJob and
// FetchBranchJob are aliases of their models. counterparts, so a caller
// needs only this package's import, never models's directly.
type (
	Repository     = models.Repository
	Branch         = models.Branch
	MergeRequest   = models.MergeRequest
	Tag            = models.Tag
	Keyword        = models.Keyword
	ImportJob      = models.ImportJob
	FetchBranchJob = models.FetchBranchJob
)

// GitManager is the primary interface for Git-like repository management.
// HTTP handlers hold this interface — never the concrete type.
//
// Each GitManager instance is scoped to a single deployment's database;
// there is no in-process multi-tenancy.
//
// Implementations must be safe for concurrent use.
type GitManager interface {
	// ── Repository Lifecycle ──────────────────────────────────────────────────

	// InitRepo creates a new Repository entity.
	// Returns [ErrRepoAlreadyExists] if a repository with the same name already exists.
	// Publishes "git.repo.created" after a successful write.
	InitRepo(ctx context.Context, req CreateRepoRequest) (models.Repository, error)

	// ListRepositories returns all Repository entities.
	ListRepositories(ctx context.Context) ([]models.Repository, error)

	ListRepositorySummaries(ctx context.Context) ([]models.RepositorySummary, error)

	// GetRepository retrieves a Repository entity by its ID.
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	GetRepository(ctx context.Context, repoID string) (models.Repository, error)

	// GetRepositoryByName retrieves a Repository entity by its human-readable
	// name. Returns [ErrRepoNotInitialised] if no repository with that name
	// exists.
	GetRepositoryByName(ctx context.Context, repoName string) (models.Repository, error)

	// GetBranchByName retrieves a Branch entity by its human-readable name.
	// Returns [ErrBranchNotFound] if no branch with that name exists.
	GetBranchByName(ctx context.Context, repoID string, branchName string) (models.Branch, error)

	// DeleteRepo marks the specified repository entity as archived (soft delete).
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	DeleteRepo(ctx context.Context, repoID string) error

	// PurgeRepo permanently removes all data for the specified repository.
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	PurgeRepo(ctx context.Context, repoID string) error

	// ── Branch Management ─────────────────────────────────────────────────────

	// CreateBranch creates a new Branch entity from the specified source.
	// If req.FromBranchID is empty, the repository default branch is used.
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	// Returns [ErrBranchExists] if a branch with the given name already exists.
	CreateBranch(ctx context.Context, req CreateBranchRequest) (models.Branch, error)

	// GetBranch retrieves a Branch entity by its ID.
	// Returns [ErrBranchNotFound] if no branch with that ID exists.
	GetBranch(ctx context.Context, branchID string) (models.Branch, error)

	// ListBranches returns all Branch entities for the specified repository.
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	ListBranches(ctx context.Context, repoID string) ([]models.Branch, error)

	// DeleteBranch removes a Branch entity.
	// Returns [ErrBranchNotFound] if no branch with that ID exists.
	// Returns an error if branchID refers to the repository's default branch.
	DeleteBranch(ctx context.Context, branchID string) error

	// MergeBranch merges the given branch into the repository's default branch.
	// Returns the updated default Branch on success.
	// Returns [ErrMergeConflict] with conflicting paths if a rebase conflict
	// cannot be auto-resolved.
	// Returns [ErrBranchNotFound] if no branch with that ID exists.
	MergeBranch(ctx context.Context, branchID string) (models.Branch, error)
	RebaseBranch(ctx context.Context, req RebaseBranchRequest) (models.Branch, error)

	// ListBranchesFiltered returns Branch entities for the specified repository
	// filtered by [BranchFilter]. When filter.WorkflowRunID is non-empty only
	// branches with the matching workflow_run_id property are returned.
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	ListBranchesFiltered(ctx context.Context, repoID string, filter BranchFilter) ([]models.Branch, error)

	// ── Merge Request Management (FEAT-20260602-001) ──────────────────────────

	// CreateMergeRequest opens a new [MergeRequest] for the given source branch.
	// When req.TargetBranchID is empty the repository's default branch is used.
	// Publishes [TopicMergeRequested] on success.
	// Returns [ErrRepoNotInitialised] if the repository does not exist.
	// Returns [ErrBranchNotFound] if the source or target branch does not exist.
	CreateMergeRequest(ctx context.Context, req CreateMergeRequestRequest) (models.MergeRequest, error)

	// GetMergeRequest retrieves a [MergeRequest] entity by its ID.
	// Returns [ErrMergeRequestNotFound] if no MR with that ID exists.
	GetMergeRequest(ctx context.Context, mrID string) (models.MergeRequest, error)

	// ListMergeRequests returns [MergeRequest] entities matching the given
	// filter. An empty filter returns every MR.
	ListMergeRequests(ctx context.Context, filter MergeRequestFilter) ([]models.MergeRequest, error)

	// CompleteMergeRequest performs the merge of the MR's source branch into
	// its target branch, transitions the MR status to "merged", and publishes
	// [TopicMergeCompleted]. On failure transitions to "failed" and publishes
	// [TopicMergeFailed].
	// Returns [ErrMergeRequestNotFound] if no MR with that ID exists.
	// Returns [ErrMergeRequestNotOpen] if the MR is not in "open" status.
	CompleteMergeRequest(ctx context.Context, mrID, mergedBy string) (models.MergeRequest, error)

	// CloseMergeRequest transitions an open MR to "closed" without merging.
	// Used to abandon an MR. No event is published.
	// Returns [ErrMergeRequestNotFound] if no MR with that ID exists.
	// Returns [ErrMergeRequestNotOpen] if the MR is not in "open" status.
	CloseMergeRequest(ctx context.Context, mrID string) (models.MergeRequest, error)

	// ── Workflow-run rollback (FEAT-20260602-004) ─────────────────────────────

	// RollbackByWorkflowRun is the Git leg of the cross-service workflow-run
	// rollback coordinator owned by mwanachama-backend-taskmanager. It hard-deletes
	// every non-default Branch entity tagged with the given workflow_run_id
	// and flips every MergeRequest tagged with the same run to status
	// "rolled_back" (preserving merged_commit_sha for audit).
	//
	// The operation is idempotent: re-invoking it on a previously-rolled-back
	// run is a no-op for already-deleted branches and already-rolled-back MRs.
	//
	// A [TopicMergeRolledBack] event fires for every MR transition and a
	// single [TopicWorkflowRunRolledBack] summary event fires at the end.
	//
	// Returns [ErrWorkflowRunIDRequired] if workflowRunID is empty.
	RollbackByWorkflowRun(ctx context.Context, workflowRunID string) (RollbackResult, error)

	// ── Tag Management ────────────────────────────────────────────────────────

	// CreateTag creates an immutable Tag entity pointing to the specified commit.
	// Returns [ErrTagAlreadyExists] if a tag with the given name already exists.
	// Returns [ErrBranchNotFound] if req.CommitID does not resolve to a Commit
	// entity.
	CreateTag(ctx context.Context, req CreateTagRequest) (models.Tag, error)

	// GetTag retrieves a Tag entity by its ID.
	// Returns [ErrTagNotFound] if no tag with that ID exists.
	GetTag(ctx context.Context, tagID string) (models.Tag, error)

	// ListTags returns all Tag entities for the specified repository.
	// Returns [ErrRepoNotInitialised] if no repository with that ID exists.
	ListTags(ctx context.Context, repoID string) ([]models.Tag, error)

	// DeleteTag removes a Tag entity.
	// Returns [ErrTagNotFound] if no tag with that ID exists.
	DeleteTag(ctx context.Context, tagID string) error

	// ── File Operations ───────────────────────────────────────────────────────

	// WriteFile commits a single file to the specified branch, creating
	// Commit, Tree, and Blob rows.
	// Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrRepoNotInitialised] if no repository entity exists.
	WriteFile(ctx context.Context, req WriteFileRequest) (models.Commit, error)

	// ReadFile retrieves the Blob entity for a file at the branch's current HEAD.
	// Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrFileNotFound] if the path does not exist on the branch.
	ReadFile(ctx context.Context, branchID, path string) (models.Blob, error)

	// DeleteFile removes a file from the specified branch by creating a deletion
	// commit. Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrFileNotFound] if the path does not exist on the branch.
	DeleteFile(ctx context.Context, req DeleteFileRequest) (models.Commit, error)

	// ListDirectory returns the immediate children (files and sub-directories)
	// at the given path on the branch.
	// Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrFileNotFound] if the path does not exist on the branch.
	ListDirectory(ctx context.Context, branchID, path string) ([]FileEntry, error)

	// ── History ───────────────────────────────────────────────────────────────

	// Log returns the commit history for the branch, optionally filtered to a
	// specific file path via filter.Path. Results are ordered newest to oldest.
	// Returns [ErrBranchNotFound] if the branch does not exist.
	Log(ctx context.Context, branchID string, filter LogFilter) ([]CommitEntry, error)

	// Diff returns per-file change summaries between two refs.
	// fromRef and toRef may be branch IDs or commit SHAs.
	// Returns [ErrRefNotFound] if either ref cannot be resolved.
	Diff(ctx context.Context, fromRef, toRef string) ([]FileDiff, error)

	Compare(ctx context.Context, req CompareRequest) (Comparison, error)

	// ── Repository Import ───────────────────────────────────────────────

	// ImportRepo begins an async import of a public Git repository.
	// It returns immediately with an ImportJob whose ID can be used to poll
	// GetImportStatus.
	//
	// Returns [ErrRepoAlreadyExists] if a Repository entity with the same name
	// already exists.
	// Returns [ErrImportInProgress] if a job with status "pending" or "running"
	// already exists.
	ImportRepo(ctx context.Context, req ImportRepoRequest) (models.ImportJob, error)

	// GetImportStatus returns the current state of an import job.
	// Returns [ErrImportJobNotFound] if no job with the given ID exists.
	GetImportStatus(ctx context.Context, jobID string) (models.ImportJob, error)

	// CancelImport cancels a pending or running import job. The background
	// goroutine's context is cancelled and the temp clone directory is removed.
	// Returns [ErrImportJobNotFound] if the job does not exist.
	// Returns [ErrImportJobNotCancellable] if the job has already reached a
	// terminal state (completed, failed, or cancelled).
	CancelImport(ctx context.Context, jobID string) error

	// ── Keyword CRUD (GIT-019c) ────────────────────────────────────────────────

	// CreateKeyword creates a new Keyword entity in the taxonomy.
	// If req.ParentID is set the keyword is added as a child of that parent.
	// Returns [ErrKeywordAlreadyExists] if a keyword with the same name exists
	// under the same parent (or at root level when ParentID is empty).
	// Returns [ErrKeywordNotFound] if req.ParentID does not resolve to a keyword.
	CreateKeyword(ctx context.Context, req CreateKeywordRequest) (models.Keyword, error)

	// GetKeyword retrieves a Keyword entity by its ID.
	// Returns [ErrKeywordNotFound] if no keyword with that ID exists.
	GetKeyword(ctx context.Context, keywordID string) (models.Keyword, error)

	// ListKeywords returns Keyword entities matching the given filter.
	// When filter.ParentID is empty, root keywords (no parent) are returned.
	// Set filter.ParentID to a keyword ID to list its direct children.
	ListKeywords(ctx context.Context, filter KeywordFilter) ([]models.Keyword, error)

	// GetKeywordTree returns the full taxonomy subtree rooted at the given
	// keywordID, or the full forest of root keywords when keywordID is empty.
	// Tree depth is unlimited; each node's Children field is populated.
	GetKeywordTree(ctx context.Context, keywordID string) ([]KeywordTreeNode, error)

	// UpdateKeyword updates the mutable fields of a Keyword entity.
	// Returns [ErrKeywordNotFound] if no keyword with that ID exists.
	UpdateKeyword(ctx context.Context, keywordID string, req UpdateKeywordRequest) (models.Keyword, error)

	// DeleteKeyword removes a Keyword entity. Children are re-parented to the
	// deleted keyword's parent (or become root keywords if the deleted
	// keyword had no parent).
	// Returns [ErrKeywordNotFound] if no keyword with that ID exists.
	DeleteKeyword(ctx context.Context, keywordID string) error

	// ── Branch-Scoped Edge CRUD (GIT-019e) ───────────────────────────────────

	// CreateEdge creates a documentation edge between two entities on the
	// specified branch. Supported relationship names: "tagged_with",
	// "references", "documents", "documented_by", "depends_on", "imported_by".
	// Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrInvalidRelationship] if the relationship name is not a valid
	// documentation edge type.
	CreateEdge(ctx context.Context, req CreateEdgeRequest) error

	// DeleteEdge removes a documentation edge between two entities.
	// Supported relationship names are the same as CreateEdge.
	// Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrEdgeNotFound] if no matching edge exists.
	// Returns [ErrInvalidRelationship] if the relationship name is invalid.
	DeleteEdge(ctx context.Context, req DeleteEdgeRequest) error

	// ── Graph Queries (GIT-020) ───────────────────────────────────────────────
	// GetNeighborhood returns all entities and edges reachable from entityID
	// within the given depth, bounded by a 100-node hard cap. The starting
	// entity is always included in the result.
	//
	// depth is clamped to the range [1, 3]. Values outside this range are
	// silently corrected. When depth is 0 it is treated as 1.
	//
	// Returns [ErrBranchNotFound] if the branch does not exist.
	// Returns [ErrEntityNotFound] if entityID does not exist.
	GetNeighborhood(ctx context.Context, branchID, entityID string, depth int) (GraphResult, error)

	// SearchByKeywords returns Blob entities tagged (via "tagged_with" edges)
	// with the specified keywords, optionally cascading down the keyword
	// hierarchy.
	//
	// When req.Cascade is true, each keyword in req.Keywords is expanded to
	// include all of its descendants before matching. When req.MatchMode is
	// [KeywordMatchModeAND], a result entity must be tagged with every
	// (expanded) keyword; when [KeywordMatchModeOR], a match on any keyword
	// suffices. Defaults to [KeywordMatchModeOR] when MatchMode is empty.
	//
	// Returns [ErrBranchNotFound] if req.BranchID does not exist.
	// Returns an empty [GraphResult] when no entities match (never nil).
	SearchByKeywords(ctx context.Context, req SearchByKeywordsRequest) (GraphResult, error)

	// QueryGraph returns up to req.Limit Blob nodes filtered across five
	// dimensions (signals, keyword_ids, file_types, folders, relationships) and
	// sorted by descending signal layer. An empty request body returns the top
	// 50 highest-signal Blob nodes with their inter-node edges.
	//
	// Returns [ErrBranchNotFound] if req.BranchID does not exist.
	QueryGraph(ctx context.Context, req QueryGraphRequest) (GraphResult, error)

	// ── Lazy Import v2 (GIT-023b) ─────────────────────────────────────────────

	// FetchBranch triggers an async on-demand fetch of the full commit history
	// and file tree for a stub branch. The branch must currently have
	// status == "stub" (created by the lazy import v2 runImport path).
	//
	// The method returns immediately with a [FetchBranchJob] whose ID can be
	// passed to [GitManager.GetFetchBranchStatus] to poll for progress. A
	// background goroutine deepens the bare shallow clone, walks the tip tree,
	// and materialises Commit, Tree, and Blob rows, transitioning the
	// branch status through "fetching" -> "fetched" | "fetch_failed".
	//
	// Returns [ErrBranchNotFound] if no branch with req.BranchID exists.
	// Returns [ErrBranchAlreadyFetched] if the branch status is "fetching" or
	// "fetched" — callers should poll the existing job instead.
	FetchBranch(ctx context.Context, req FetchBranchRequest) (models.FetchBranchJob, error)

	// GetFetchBranchStatus returns the current state of a fetch job.
	// Returns [ErrImportJobNotFound] if no job with the given ID exists.
	GetFetchBranchStatus(ctx context.Context, jobID string) (models.FetchBranchJob, error)

	// IndexPushedBranch indexes the commits that were just pushed and
	// materialises Commit, Tree, and Blob rows, then advances the branch HEAD
	// pointer.
	// repoName is the human-readable repository name (not an entity ID).
	// branchRef is the full ref name, e.g. "refs/heads/main".
	// oldSHA is the previous branch tip (all-zeros string for a new branch).
	// newSHA is the new branch tip written by the push.
	IndexPushedBranch(ctx context.Context, repoName, branchRef, oldSHA, newSHA string) error

	// SmartHTTPHandler returns an http.Handler serving the real git Smart
	// HTTP wire protocol (G6) — ref advertisement, upload-pack (clone/
	// fetch), and receive-pack (push, which calls IndexPushedBranch on
	// success). The caller mounts it at whatever base path it chooses
	// (e.g. a gateway's "/v1/git/smart/"); the handler's own routing reads
	// the request path relative to that mount point as
	// "/{repoName}/info/refs", "/{repoName}/git-upload-pack", and
	// "/{repoName}/git-receive-pack" — see git_smarthttp.go. A repository
	// named in a request that has no Repository row yet is created
	// automatically on first contact, mirroring a real git server's usual
	// "push creates the remote" behaviour.
	SmartHTTPHandler() http.Handler

	// ── Blob full-text search ─────────────────────────────────────────────────

	// SearchBlobs performs a ranked full-text search over Blob name and content
	// fields. Results are sorted by relevance.
	// Returns an empty slice when no results match or when no BlobSearcher is
	// configured (graceful degradation).
	SearchBlobs(ctx context.Context, req SearchBlobsRequest) ([]BlobSearchResult, error)
}

// BlobSearcher is the interface satisfied by the full-text search backend
// (Postgres tsvector/ts_rank — see git_blobsearch_postgres.go). It is
// injected into the concrete GitManager implementation at construction time
// so the core package stays backend-agnostic. A nil BlobSearcher causes
// SearchBlobs to return an empty result without error.
type BlobSearcher interface {
	// Search runs a ranked full-text search against the blob store.
	Search(ctx context.Context, query string, limit int) ([]BlobSearchResult, error)
}

// RefLocker serialises default-branch mutations for this deployment.
// The default implementation is an in-process [sync.Mutex].
// Inject a distributed lock implementation for multi-instance deployments.
type RefLocker interface {
	// WithMergeLock acquires an exclusive lock, calls fn, then releases the
	// lock. If ctx is cancelled before the lock is acquired, ctx.Err() is
	// returned immediately without calling fn.
	WithMergeLock(ctx context.Context, fn func() error) error
}

// mutexLocker is the default in-process [RefLocker] implementation.
type mutexLocker struct {
	mu sync.Mutex
}

// WithMergeLock implements [RefLocker] using an in-process [sync.Mutex].
// Context cancellation is checked before fn is called; if the context is
// already done the lock is never acquired.
func (l *mutexLocker) WithMergeLock(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		done <- fn()
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

// gitManager is the concrete implementation of [GitManager], backed by
// GORM-mapped relational tables (see gormstore/) rather than
// entitygraph.DataManager — see this repo's CLAUDE.md for the migration
// record. IndexPushedBranch and SmartHTTPHandler (G6 — real git-push wire
// protocol) are implemented for real, see git_impl_push.go/
// git_smarthttp.go; SearchBlobs (G7) works today and gracefully no-ops
// until a real BlobSearcher is injected.
type gitManager struct {
	db         *gorm.DB
	store      *store
	tables     tableSet
	publisher  events.Publisher
	locker     RefLocker
	searcher   BlobSearcher
	maxFile    int64
	maxPush    int64
	directPush []string
	merging    MergeGate

	catalog        RepositoryCatalog
	repositoryFile RepositoryFile

	singleRepository bool
	blobBytes        blobBytes
	history          *historyFiles
	headIndex        *headFileIndex
	headDropOnly     bool
}

// NewGitManager constructs a [GitManager] reading and writing the fifteen
// tables named by t (see [DefaultTableNames]). Callers must run [Migrate]
// against the same db and t before use.
//
// pub may be nil — events are skipped when no publisher is set.
// locker may be nil — a default in-process [mutexLocker] is used.
// searcher may be nil — SearchBlobs returns an empty result without error.
// Returns an error if db is nil.
func NewGitManager(
	db *gorm.DB,
	s *spec.Spec,
	pub events.Publisher,
	locker RefLocker,
	searcher BlobSearcher,
	opts ...Option,
) (GitManager, error) {
	if db == nil {
		return nil, fmt.Errorf("NewGitManager: db must not be nil")
	}
	st, err := newStore(db, s)
	if err != nil {
		return nil, fmt.Errorf("NewGitManager: %w", err)
	}
	if locker == nil {
		locker = &mutexLocker{}
	}
	m := &gitManager{
		db:        db,
		store:     st,
		tables:    tablesOf(st),
		publisher: pub,
		locker:    locker,
		searcher:  searcher,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m, nil
}

// publish emits a topic/payload pair via the optional [events.Publisher].
// A nil publisher is silently skipped; errors are swallowed — events are
// best-effort and must not fail the originating operation.
func (m *gitManager) publish(ctx context.Context, topic string, payload any) {
	if m.publisher == nil {
		return
	}
	_ = m.publisher.Publish(ctx, topic, payload)
}
