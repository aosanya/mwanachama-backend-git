// File operations and commit history implementations for [gitManager].
//
// WriteFile creates Commit, Tree, and Blob rows, wires them, and advances
// the branch HEAD pointer. ReadFile, DeleteFile, and ListDirectory traverse
// the commit + tree graph (via allBlobsAtCommit, git_impl_converters.go) to
// locate blobs. Log walks the commit-parent chain; Diff compares two commit
// trees.
package mwanachamagit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm/clause"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

// ── File Operations ───────────────────────────────────────────────────────────

// treeRecord holds the git object data for one tree node built by buildNestedTrees.
type treeRecord struct {
	path    string // directory path: "" = root, "lib", "lib/providers", …
	sha     string
	rawData []byte
	size    int64
	entries string // JSON [{name,mode,sha}] for storage
}

// buildNestedTrees constructs a complete, properly-nested git tree from a flat
// map of full file paths to blob hashes. It processes directories bottom-up so
// subtree hashes are known before parent trees are encoded.
// Returns the root tree hash and one treeRecord per directory.
func buildNestedTrees(files map[string]plumbing.Hash) (plumbing.Hash, []treeRecord, error) {
	// Collect every directory that appears as an ancestor of any file path.
	dirSet := map[string]bool{"": true}
	for p := range files {
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			dirSet[strings.Join(parts[:i], "/")] = true
		}
	}

	// Sort directories deepest-first so subtrees are built before their parents.
	dirs := make([]string, 0, len(dirSet))
	for d := range dirSet {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool {
		di := strings.Count(dirs[i], "/")
		dj := strings.Count(dirs[j], "/")
		if di != dj {
			return di > dj
		}
		return dirs[i] > dirs[j]
	})

	subtreeHashes := map[string]plumbing.Hash{} // dir path → encoded tree hash
	var records []treeRecord

	for _, dir := range dirs {
		var entries []object.TreeEntry

		// File entries directly inside this directory.
		for filePath, blobHash := range files {
			if dirPath(filePath) == dir {
				entries = append(entries, object.TreeEntry{
					Name: fileName(filePath),
					Mode: filemode.Regular,
					Hash: blobHash,
				})
			}
		}

		// Immediate subdirectory entries (already encoded in earlier iterations).
		for subPath, subHash := range subtreeHashes {
			if dirPath(subPath) == dir {
				entries = append(entries, object.TreeEntry{
					Name: fileName(subPath),
					Mode: filemode.Dir,
					Hash: subHash,
				})
			}
		}

		sort.Sort(object.TreeEntrySorter(entries))

		treeObj := &object.Tree{Entries: entries}
		memObj := &plumbing.MemoryObject{}
		if err := treeObj.Encode(memObj); err != nil {
			return plumbing.ZeroHash, nil, fmt.Errorf("buildNestedTrees: encode %q: %w", dir, err)
		}
		r, _ := memObj.Reader()
		raw, _ := io.ReadAll(r)
		r.Close()

		h := memObj.Hash()
		subtreeHashes[dir] = h

		entryMaps := make([]map[string]string, len(entries))
		for i, e := range entries {
			mode := "100644"
			if e.Mode == filemode.Dir {
				mode = "040000"
			}
			entryMaps[i] = map[string]string{"name": e.Name, "mode": mode, "sha": e.Hash.String()}
		}
		entriesJSON, _ := json.Marshal(entryMaps)

		records = append(records, treeRecord{
			path:    dir,
			sha:     h.String(),
			rawData: raw,
			size:    memObj.Size(),
			entries: string(entriesJSON),
		})
	}

	rootHash, ok := subtreeHashes[""]
	if !ok {
		return plumbing.ZeroHash, nil, fmt.Errorf("buildNestedTrees: root tree missing")
	}
	return rootHash, records, nil
}

func (m *gitManager) WriteFile(ctx context.Context, req WriteFileRequest) (models.Commit, error) {
	return m.commitPathChange(ctx, req, false)
}

func (m *gitManager) commitPathChange(ctx context.Context, req WriteFileRequest, remove bool) (models.Commit, error) {
	var result models.Commit
	lockErr := m.locker.WithMergeLock(ctx, func() error {
		return m.writeWithMove(ctx, func() error {
			c, err := m.writeOntoLatestHead(ctx, req, remove)
			if err != nil {
				return err
			}
			result = c
			return nil
		})
	})
	if lockErr != nil {
		return models.Commit{}, plainWriteError(lockErr)
	}
	return result, nil
}

const writeAttemptsMax = 10

type branchKeptChanging struct{ cause error }

func (branchKeptChanging) Error() string {
	return "this branch changed while your change was being saved; try again"
}

func (e branchKeptChanging) Unwrap() error { return e.cause }

func (m *gitManager) writeOntoLatestHead(ctx context.Context, req WriteFileRequest, remove bool) (models.Commit, error) {
	var err error
	for attempt := 0; attempt < writeAttemptsMax; attempt++ {
		var commit models.Commit
		commit, err = m.writeFileLocked(ctx, req, remove)
		if !errors.Is(err, ErrMergeConcurrencyConflict) {
			return commit, err
		}
	}
	return models.Commit{}, branchKeptChanging{cause: err}
}

type pathChange struct {
	branch      models.Branch
	repo        models.Repository
	path        string
	remove      bool
	blobRow     models.Blob
	blobHash    plumbing.Hash
	parentIDs   []string
	parentSHAs  []plumbing.Hash
	authorName  string
	authorEmail string
	message     string
	commitTime  time.Time
	req         WriteFileRequest
}

func (m *gitManager) writeFileLocked(ctx context.Context, req WriteFileRequest, remove bool) (models.Commit, error) {
	if err := m.checkFileSize(req); err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	branch, err := m.GetBranch(ctx, req.BranchID)
	if err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	repo, err := m.GetRepository(ctx, branch.RepositoryID)
	if err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	req.Path = strings.TrimLeft(req.Path, "/")
	encoding := req.Encoding
	if encoding == "" {
		encoding = "utf-8"
	}
	change := pathChange{
		branch: branch, repo: repo, path: req.Path, remove: remove, req: req,
		authorName: orBot(req.AuthorName, botAuthorName), authorEmail: orBot(req.AuthorEmail, botAuthorEmail),
		message: req.Message, commitTime: time.Now().UTC(),
	}
	if change.message == "" {
		change.message = "Update " + req.Path
	}
	if !remove {
		if change.blobRow, change.blobHash, err = m.createBlobRow(ctx, req, encoding, change.commitTime.Format(time.RFC3339)); err != nil {
			return models.Commit{}, err
		}
	}
	if branch.HeadCommitID != "" {
		change.parentIDs = []string{branch.HeadCommitID}
		parentRow, err := m.commitByID(ctx, branch.HeadCommitID)
		if err != nil {
			return models.Commit{}, fmt.Errorf("WriteFile: get parent commit: %w", err)
		}
		if parentRow.SHA != "" {
			change.parentSHAs = []plumbing.Hash{plumbing.NewHash(parentRow.SHA)}
		}
	}

	var commitRow models.Commit
	if m.treesAsEntries() {
		commitRow, err = m.commitFolderChange(ctx, change)
	} else {
		commitRow, err = m.commitLinkedChange(ctx, change)
	}
	if err != nil {
		return models.Commit{}, err
	}

	if _, err := m.moveBranchHeadFrom(ctx, branch.ID, commitRow.ID, branch.HeadCommitID); err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: advance branch head: %w", err)
	}
	commit := commitRow
	commit.RepositoryID = repo.ID
	commit.ParentIDs = change.parentIDs
	m.publish(ctx, TopicFileWritten, FileWrittenPayload{
		Repository:    repo.Name,
		BranchName:    branch.Name,
		Path:          req.Path,
		CommitSHA:     commitRow.SHA,
		WorkflowRunID: branch.WorkflowRunID,
	})
	return commit, nil
}

func (change pathChange) commitObject(tree plumbing.Hash) *object.Commit {
	signature := object.Signature{Name: change.authorName, Email: change.authorEmail, When: change.commitTime}
	return &object.Commit{TreeHash: tree, ParentHashes: change.parentSHAs, Author: signature, Committer: signature, Message: change.message}
}

func (change pathChange) commitRow(rootTreeID string) models.Commit {
	now := change.commitTime.Format(time.RFC3339)
	return models.Commit{
		RepositoryID:   change.repo.ID,
		Message:        change.message,
		AuthorName:     change.req.AuthorName,
		AuthorEmail:    change.req.AuthorEmail,
		AuthorAt:       now,
		CommitterName:  change.req.AuthorName,
		CommitterEmail: change.req.AuthorEmail,
		CommittedAt:    now,
		TreeID:         rootTreeID,
		CreatedAt:      now,
	}
}

func (m *gitManager) commitLinkedChange(ctx context.Context, change pathChange) (models.Commit, error) {
	now := change.commitTime.Format(time.RFC3339)
	fileMap := map[string]plumbing.Hash{}
	blobEntityByPath := map[string]string{}
	if len(change.parentIDs) > 0 {
		parentBlobs, err := m.allBlobsAtCommit(ctx, change.parentIDs[0])
		if err != nil {
			log.Printf("WriteFile: allBlobsAtCommit parent=%s: %v (continuing with empty parent)", change.parentIDs[0], err)
		}
		for _, b := range parentBlobs {
			if b.Path != "" && b.SHA != "" {
				fileMap[b.Path] = plumbing.NewHash(b.SHA)
				blobEntityByPath[b.Path] = b.ID
			}
		}
	}
	if change.remove {
		if _, present := fileMap[change.path]; !present {
			return models.Commit{}, ErrFileNotFound
		}
		delete(fileMap, change.path)
		delete(blobEntityByPath, change.path)
	} else {
		fileMap[change.path] = change.blobHash
		blobEntityByPath[change.path] = change.blobRow.ID
	}

	rootTreeHash, treeRecords, err := buildNestedTrees(fileMap)
	if err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	var rootTreeID string
	for _, tr := range treeRecords {
		treeRow := models.Tree{SHA: tr.sha, Path: tr.path, CreatedAt: now}
		treeRow.Entries = tr.entries
		treeRow.Data = base64.StdEncoding.EncodeToString(tr.rawData)
		treeRow.Size = tr.size
		ensureID(&treeRow)
		if err := m.db.WithContext(ctx).Table(m.tables.Trees).Create(&treeRow).Error; err != nil {
			return models.Commit{}, fmt.Errorf("WriteFile: create tree row path=%q: %w", tr.path, err)
		}
		if tr.sha == rootTreeHash.String() {
			rootTreeID = treeRow.ID
		}
	}

	commitMemObj := &plumbing.MemoryObject{}
	if err := change.commitObject(rootTreeHash).Encode(commitMemObj); err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: encode commit: %w", err)
	}
	commitRaw, err := rawObjectBytes(commitMemObj)
	if err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: encode commit: %w", err)
	}
	commitRow := change.commitRow(rootTreeID)
	commitRow.SHA = commitMemObj.Hash().String()
	commitRow.Data = base64.StdEncoding.EncodeToString(commitRaw)
	commitRow.Size = commitMemObj.Size()
	ensureID(&commitRow)
	if err := m.db.WithContext(ctx).Table(m.tables.Commits).Create(&commitRow).Error; err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: create commit: %w", err)
	}
	if len(change.parentIDs) > 0 {
		parentRows := commitParentsOf(commitRow.ID, change.parentIDs)
		ensureID(&parentRows)
		if err := m.db.WithContext(ctx).Table(m.tables.CommitParents).Create(&parentRows).Error; err != nil {
			return models.Commit{}, fmt.Errorf("WriteFile: link parents: %w", err)
		}
	}
	treeBlobRows := make([]models.TreeBlob, 0, len(blobEntityByPath))
	for _, blobID := range blobEntityByPath {
		treeBlobRows = append(treeBlobRows, models.TreeBlob{TreeID: rootTreeID, BlobID: blobID})
	}
	if len(treeBlobRows) > 0 {
		if err := m.db.WithContext(ctx).Table(m.tables.TreeBlobs).
			Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&treeBlobRows, 200).Error; err != nil {
			log.Printf("WriteFile: link tree_blobs: %v (non-fatal)", err)
		}
	}
	return commitRow, nil
}

func (m *gitManager) createBlobRow(ctx context.Context, req WriteFileRequest, encoding, now string) (models.Blob, plumbing.Hash, error) {
	raw := []byte(req.Content)
	blobHash := plumbing.ComputeHash(plumbing.BlobObject, raw)

	blobRow := models.Blob{
		SHA:       blobHash.String(),
		Path:      req.Path,
		Name:      fileName(req.Path),
		Extension: fileExtension(req.Path),
		Size:      int64(len(raw)),
		Encoding:  encoding,
		CreatedAt: now,
	}
	if err := m.storeBlobBytes(&blobRow, raw); err != nil {
		return models.Blob{}, plumbing.ZeroHash, fmt.Errorf("WriteFile: %w", err)
	}
	ensureID(&blobRow)
	if err := m.db.WithContext(ctx).Table(m.tables.Blobs).Create(&blobRow).Error; err != nil {
		return models.Blob{}, plumbing.ZeroHash, fmt.Errorf("WriteFile: create blob: %w", err)
	}
	return blobRow, blobHash, nil
}

func (m *gitManager) ReadFile(ctx context.Context, branchID, path string) (models.Blob, error) {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return models.Blob{}, fmt.Errorf("ReadFile: %w", err)
	}
	if branch.HeadCommitID == "" {
		return models.Blob{}, ErrFileNotFound
	}
	return m.readFileAtCommit(ctx, branch, branch.HeadCommitID, path)
}

func (m *gitManager) readFileAtCommit(ctx context.Context, branch models.Branch, commitID, path string) (models.Blob, error) {
	blob, err := m.findBlobAtCommit(ctx, commitID, path)
	if err != nil {
		return models.Blob{}, fmt.Errorf("ReadFile: %w", err)
	}

	if err := m.fillBlobContent(&blob); err != nil {
		return models.Blob{}, fmt.Errorf("ReadFile: %w", err)
	}
	if blob.Content == "" && blob.SHA != emptyBlobSHA {
		content, encoding, loadErr := m.loadBlobContentFromBareClone(ctx, branch, blob)
		if loadErr != nil {
			return models.Blob{}, ErrBlobContentUnavailable
		}
		blob.Content = content
		blob.Encoding = encoding
	}
	if err := verifyBlobContent(blob); err != nil {
		return models.Blob{}, fmt.Errorf("ReadFile: %w", err)
	}
	return blob, nil
}

func (m *gitManager) DeleteFile(ctx context.Context, req DeleteFileRequest) (models.Commit, error) {
	branch, err := m.GetBranch(ctx, req.BranchID)
	if err != nil {
		return models.Commit{}, fmt.Errorf("DeleteFile: %w", err)
	}
	if branch.HeadCommitID == "" {
		return models.Commit{}, ErrFileNotFound
	}
	path := strings.TrimLeft(req.Path, "/")
	if _, err := m.findBlobAtCommit(ctx, branch.HeadCommitID, path); err != nil {
		return models.Commit{}, fmt.Errorf("DeleteFile: %w", err)
	}

	message := req.Message
	if message == "" {
		message = "Delete " + path
	}
	commit, err := m.commitPathChange(ctx, WriteFileRequest{
		BranchID:    req.BranchID,
		Path:        path,
		AuthorName:  req.AuthorName,
		AuthorEmail: req.AuthorEmail,
		Message:     message,
	}, true)
	if err != nil {
		return models.Commit{}, err
	}
	m.deleteDocEdgesOfRemovedFile(ctx, commit, path, req.BranchID)
	return commit, nil
}

func (m *gitManager) deleteDocEdgesOfRemovedFile(ctx context.Context, deletion models.Commit, path, branchID string) {
	if len(deletion.ParentIDs) == 0 || !m.branchHasDocEdges(ctx, branchID) {
		return
	}
	removed, err := m.findBlobAtCommit(ctx, deletion.ParentIDs[0], path)
	if err != nil {
		return
	}
	m.deleteDocEdgesForBlob(ctx, removed, branchID)
}

// ListDirectory returns the immediate children (files and sub-directories)
// at the given path on the branch's HEAD commit.
// Returns [ErrBranchNotFound] if the branch does not exist.
// Returns [ErrFileNotFound] if the path does not exist on the branch.
func (m *gitManager) ListDirectory(ctx context.Context, branchID, path string) ([]FileEntry, error) {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return nil, fmt.Errorf("ListDirectory: %w", err)
	}
	if branch.HeadCommitID == "" {
		return []FileEntry{}, nil
	}

	if m.readsByWalking() {
		listed, err := m.walkedDirectory(ctx, branch.HeadCommitID, path)
		if !errors.Is(err, errTreeNotStored) {
			if err != nil {
				return nil, fmt.Errorf("ListDirectory: %w", err)
			}
			return listed, nil
		}
	}
	blobs, err := m.allBlobsAtCommit(ctx, branch.HeadCommitID)
	if err != nil {
		return nil, fmt.Errorf("ListDirectory: %w", err)
	}

	queryDir := strings.Trim(path, "/")

	seen := make(map[string]bool)
	var entries []FileEntry
	for _, b := range blobs {
		bPath := b.Path
		bDir := dirPath(bPath)
		bDirClean := strings.Trim(bDir, "/")

		if queryDir == "" {
			// Root listing — show immediate children only.
			rel := bPath
			// If the file is in a subdirectory, show the directory entry.
			parts := strings.SplitN(strings.Trim(rel, "/"), "/", 2)
			if len(parts) == 1 {
				// Direct file at root.
				if !seen[parts[0]] {
					seen[parts[0]] = true
					entries = append(entries, FileEntry{
						Name:  parts[0],
						Path:  parts[0],
						IsDir: false,
						Size:  b.Size,
					})
				}
			} else {
				// Subdirectory entry.
				if !seen[parts[0]] {
					seen[parts[0]] = true
					entries = append(entries, FileEntry{
						Name:  parts[0],
						Path:  parts[0],
						IsDir: true,
					})
				}
			}
		} else {
			// Subdirectory listing.
			if bDirClean == queryDir {
				name := fileName(bPath)
				if !seen[name] {
					seen[name] = true
					entries = append(entries, FileEntry{
						Name:  name,
						Path:  bPath,
						IsDir: false,
						Size:  b.Size,
					})
				}
			} else if strings.HasPrefix(bDirClean, queryDir+"/") {
				// Deeper subdirectory — show intermediate directory.
				rel := bDirClean[len(queryDir)+1:]
				topLevel := strings.SplitN(rel, "/", 2)[0]
				if !seen[topLevel] {
					seen[topLevel] = true
					entries = append(entries, FileEntry{
						Name:  topLevel,
						Path:  queryDir + "/" + topLevel,
						IsDir: true,
					})
				}
			}
		}
	}
	if len(blobs) > 0 && len(entries) == 0 && queryDir != "" {
		return nil, ErrFileNotFound
	}
	return entries, nil
}

// ── History ───────────────────────────────────────────────────────────────────

func (m *gitManager) Log(ctx context.Context, branchID string, filter LogFilter) ([]CommitEntry, error) {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		return nil, fmt.Errorf("Log: %w", err)
	}
	if branch.HeadCommitID == "" {
		return nil, nil
	}

	commits, err := m.logCommits(ctx, branch.HeadCommitID, filter)
	if err != nil {
		return nil, fmt.Errorf("Log: %w", err)
	}

	checkFields, err := m.commitFieldChecker(ctx, commits)
	if err != nil {
		return nil, fmt.Errorf("Log: %w", err)
	}
	out := make([]CommitEntry, 0, len(commits))
	for _, c := range commits {
		if err := verifyCommitObject(c); err != nil {
			return nil, fmt.Errorf("Log: %w", err)
		}
		if err := checkFields(c); err != nil {
			return nil, fmt.Errorf("Log: %w", err)
		}
		out = append(out, commitToEntry(c))
	}
	return out, nil
}

func (m *gitManager) Diff(ctx context.Context, fromRef, toRef string) ([]FileDiff, error) {
	fromCommitID, err := m.resolveRef(ctx, fromRef)
	if err != nil {
		return nil, fmt.Errorf("Diff: fromRef %s: %w", fromRef, ErrRefNotFound)
	}
	toCommitID, err := m.resolveRef(ctx, toRef)
	if err != nil {
		return nil, fmt.Errorf("Diff: toRef %s: %w", toRef, ErrRefNotFound)
	}

	diffs, err := m.diffCommits(ctx, fromCommitID, toCommitID)
	if err != nil {
		return nil, fmt.Errorf("Diff: %w", err)
	}
	return diffs, nil
}

// ── Internal helpers ──────────────────────────────────────────────────────────

func (m *gitManager) findBlobAtCommit(ctx context.Context, commitID, path string) (models.Blob, error) {
	if m.readsByWalking() {
		blob, err := m.walkedBlobAt(ctx, commitID, path)
		if !errors.Is(err, errTreeNotStored) {
			return blob, err
		}
	}
	blobs, err := m.allBlobsAtCommit(ctx, commitID)
	if err != nil {
		return models.Blob{}, err
	}
	for _, b := range blobs {
		if b.Path == path {
			return b, nil
		}
	}
	return models.Blob{}, ErrFileNotFound
}

func (m *gitManager) logCommits(ctx context.Context, headCommitID string, filter LogFilter) ([]models.Commit, error) {
	if filter.Path == "" {
		return m.walkCommitChain(ctx, headCommitID, filter.Limit)
	}
	ids, err := m.commitChainIDs(ctx, headCommitID, 0)
	if err != nil {
		return nil, err
	}
	reader := m.newTreeReader(ctx)
	var touching []models.Commit
	for _, chunk := range chunked(ids) {
		rows, err := m.commitRowsInOrder(ctx, chunk)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if !m.commitTouchesPathByTrees(ctx, reader, row.ID, filter.Path) {
				continue
			}
			touching = append(touching, row)
			if filter.Limit > 0 && len(touching) == filter.Limit {
				return touching, nil
			}
		}
	}
	return touching, nil
}

func (m *gitManager) walkCommitChain(ctx context.Context, startCommitID string, limit int) ([]models.Commit, error) {
	ids, err := m.commitChainIDs(ctx, startCommitID, limit)
	if err != nil {
		return nil, err
	}
	return m.commitRowsInOrder(ctx, ids)
}

func (m *gitManager) commitRowsInOrder(ctx context.Context, ids []string) ([]models.Commit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := m.commitsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]models.Commit, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	out := make([]models.Commit, 0, len(ids))
	for _, id := range ids {
		if r, ok := byID[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

type pathState struct {
	sha     string
	present bool
}

func (m *gitManager) pathStateAt(ctx context.Context, commitID, path string) (pathState, error) {
	b, err := m.findBlobAtCommit(ctx, commitID, path)
	if errors.Is(err, ErrFileNotFound) {
		return pathState{}, nil
	}
	if err != nil {
		return pathState{}, err
	}
	return pathState{sha: b.SHA, present: true}, nil
}

func (m *gitManager) commitTouchesPath(ctx context.Context, commitID, path string) bool {
	own, err := m.pathStateAt(ctx, commitID, path)
	if err != nil {
		return true
	}
	parentIDs, err := m.commitParentIDs(ctx, commitID)
	if err != nil {
		return true
	}
	if len(parentIDs) == 0 {
		return own.present
	}
	for _, parentID := range parentIDs {
		parent, err := m.pathStateAt(ctx, parentID, path)
		if err != nil {
			return true
		}
		if parent == own {
			return false
		}
	}
	return true
}

// resolveRef resolves a branchID or commitID to a commit row ID.
// It first tries GetBranch (to read HeadCommitID), then falls back to
// treating the ref as a raw commit row ID, then as a SHA.
func (m *gitManager) resolveRef(ctx context.Context, ref string) (string, error) {
	// Try as a branch ID first.
	branch, err := m.GetBranch(ctx, ref)
	if err == nil {
		if branch.HeadCommitID == "" {
			return "", fmt.Errorf("branch %s has no HEAD commit", ref)
		}
		return branch.HeadCommitID, nil
	}
	// Try as a commit row ID directly.
	if _, err := m.commitByID(ctx, ref); err == nil {
		return ref, nil
	}
	if row, err := m.commitBySHA(ctx, ref); err == nil {
		return row.ID, nil
	}
	return "", ErrRefNotFound
}

// ── Domain converters ─────────────────────────────────────────────────────────

// commitToEntry converts a Commit row to a [CommitEntry] for Log output.
func commitToEntry(r models.Commit) CommitEntry {
	ts, _ := time.Parse(time.RFC3339, r.CommittedAt)
	if ts.IsZero() {
		ts, _ = time.Parse(time.RFC3339, r.AuthorAt)
	}
	return CommitEntry{
		SHA:       r.SHA,
		Author:    r.AuthorName,
		Message:   r.Message,
		Timestamp: ts,
	}
}

func diffBlobs(fromBlobs, toBlobs []models.Blob) []FileDiff {
	fromMap := make(map[string]models.Blob, len(fromBlobs))
	for _, b := range fromBlobs {
		fromMap[b.Path] = b
	}
	toMap := make(map[string]models.Blob, len(toBlobs))
	for _, b := range toBlobs {
		toMap[b.Path] = b
	}

	var diffs []FileDiff
	for path, toBlob := range toMap {
		if fromBlob, ok := fromMap[path]; !ok {
			diffs = append(diffs, FileDiff{Path: path, Operation: "added"})
		} else if fromBlob.SHA != toBlob.SHA {
			diffs = append(diffs, FileDiff{Path: path, Operation: "modified"})
		}
	}
	for path := range fromMap {
		if _, ok := toMap[path]; !ok {
			diffs = append(diffs, FileDiff{Path: path, Operation: "deleted"})
		}
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i].Path < diffs[j].Path })
	return diffs
}

// ── Path helpers ──────────────────────────────────────────────────────────────

// dirPath returns the directory component of a file path (empty for root files).
func dirPath(p string) string {
	idx := strings.LastIndex(p, "/")
	if idx < 0 {
		return ""
	}
	return p[:idx]
}

// fileName returns the base name of a file path.
func fileName(p string) string {
	idx := strings.LastIndex(p, "/")
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

// fileExtension returns the file extension without the leading dot, e.g. "txt".
// Returns an empty string for files with no extension or dotfiles (e.g. ".gitignore").
func fileExtension(p string) string {
	name := fileName(p)
	idx := strings.LastIndex(name, ".")
	if idx <= 0 {
		return ""
	}
	return name[idx+1:]
}
