package mwanachamagit

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type mergeFile struct {
	hash    plumbing.Hash
	mode    filemode.FileMode
	present bool
}

func mergeFileOf(entry object.TreeEntry, found bool) mergeFile {
	if !found || !isWalkedFile(entry.Mode) {
		return mergeFile{}
	}
	return mergeFile{hash: entry.Hash, mode: entry.Mode, present: true}
}

func folderHashOf(entry object.TreeEntry, found bool) string {
	if !found || entry.Mode != filemode.Dir {
		return ""
	}
	return entry.Hash.String()
}

func sameMergeFile(a, b mergeFile) bool {
	if a.present != b.present {
		return false
	}
	return !a.present || a.hash == b.hash
}

type mergeNode struct {
	reuse    string
	entries  []object.TreeEntry
	folders  map[string]*mergeNode
	overlaps int
}

func (n *mergeNode) isEmpty() bool {
	return n.reuse == "" && len(n.entries) == 0 && len(n.folders) == 0 && n.overlaps == 0
}

type mergeOverlap struct {
	path   string
	name   string
	node   *mergeNode
	base   mergeFile
	ours   mergeFile
	theirs mergeFile
}

type mergePlan struct {
	root     *mergeNode
	overlaps []mergeOverlap
}

func (p *mergePlan) overlapPaths() []string {
	paths := make([]string, len(p.overlaps))
	for i, o := range p.overlaps {
		paths[i] = o.path
	}
	sort.Strings(paths)
	return paths
}

func (r *treeReader) planMerge(baseSHA, oursSHA, theirsSHA, prefix string, plan *mergePlan) (*mergeNode, error) {
	switch {
	case oursSHA == theirsSHA, theirsSHA == baseSHA:
		return &mergeNode{reuse: oursSHA}, nil
	case oursSHA == baseSHA:
		return &mergeNode{reuse: theirsSHA}, nil
	}
	baseEntries, err := r.entries(baseSHA)
	if err != nil {
		return nil, err
	}
	oursEntries, err := r.entries(oursSHA)
	if err != nil {
		return nil, err
	}
	theirsEntries, err := r.entries(theirsSHA)
	if err != nil {
		return nil, err
	}
	base, ours, theirs := entryIndex(baseEntries), entryIndex(oursEntries), entryIndex(theirsEntries)
	node := &mergeNode{folders: map[string]*mergeNode{}}
	for _, name := range mergeNames(base, ours, theirs) {
		path := joinTreePath(prefix, name)
		b, inBase := base[name]
		o, inOurs := ours[name]
		t, inTheirs := theirs[name]
		planFileOf(node, plan, name, path, mergeFileOf(b, inBase), mergeFileOf(o, inOurs), mergeFileOf(t, inTheirs))
		child, err := r.planMerge(folderHashOf(b, inBase), folderHashOf(o, inOurs), folderHashOf(t, inTheirs), path, plan)
		if err != nil {
			return nil, err
		}
		if !child.isEmpty() {
			node.folders[name] = child
		}
	}
	return node, nil
}

func mergeNames(sides ...map[string]object.TreeEntry) []string {
	seen := map[string]bool{}
	var names []string
	for _, side := range sides {
		for name := range side {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

func planFileOf(node *mergeNode, plan *mergePlan, name, path string, base, ours, theirs mergeFile) {
	if !base.present && !ours.present && !theirs.present {
		return
	}
	chosen := ours
	switch {
	case sameMergeFile(ours, base):
		chosen = theirs
	case sameMergeFile(theirs, base):
		chosen = ours
	case sameMergeFile(ours, theirs):
		chosen = ours
	default:
		node.overlaps++
		plan.overlaps = append(plan.overlaps, mergeOverlap{path: path, name: name, node: node, base: base, ours: ours, theirs: theirs})
		return
	}
	if chosen.present {
		node.entries = append(node.entries, object.TreeEntry{Name: name, Mode: chosen.mode, Hash: chosen.hash})
	}
}

func (m *gitManager) mergeSideOfFile(ctx context.Context, path string, file mergeFile) (mergeSide, error) {
	if !file.present {
		return mergeSide{}, nil
	}
	blobs, err := m.blobsForFiles(ctx, []treeFile{{path: path, sha: file.hash.String(), mode: file.mode}})
	if err != nil {
		return mergeSide{}, fmt.Errorf("merge content: read blob of %q: %w", path, err)
	}
	return m.mergeSideOfBlob(blobs[0])
}

func (m *gitManager) resolveOverlapsByTrees(ctx context.Context, plan *mergePlan) (resolved map[int]string, conflicts []string, err error) {
	resolved = map[int]string{}
	for i, overlap := range plan.overlaps {
		var sides [3]mergeSide
		for at, file := range []mergeFile{overlap.base, overlap.ours, overlap.theirs} {
			side, loadErr := m.mergeSideOfFile(ctx, overlap.path, file)
			if loadErr != nil {
				return nil, nil, loadErr
			}
			sides[at] = side
		}
		text, clean := mergeSideText(sides[0], sides[1], sides[2])
		if !clean {
			conflicts = append(conflicts, overlap.path)
			continue
		}
		if int64(len(text)) > m.fileLimit() {
			return nil, nil, fileTooLargeError(overlap.path, m.fileLimit())
		}
		resolved[i] = text
	}
	sort.Strings(conflicts)
	return resolved, conflicts, nil
}

func (m *gitManager) placeResolvedFiles(ctx context.Context, plan *mergePlan, resolved map[int]string) error {
	for i, text := range resolved {
		overlap := plan.overlaps[i]
		stored, err := m.storeMergedBlob(ctx, overlap.path, text)
		if err != nil {
			return err
		}
		overlap.node.entries = append(overlap.node.entries, object.TreeEntry{
			Name: overlap.name,
			Mode: overlap.ours.mode,
			Hash: plumbing.NewHash(stored.SHA),
		})
	}
	return nil
}

type plannedTree struct {
	sha     string
	entries []object.TreeEntry
}

type treeBuilder struct {
	reader *treeReader
	fresh  []plannedTree
}

func (b *treeBuilder) build(node *mergeNode) string {
	if node.reuse != "" {
		return node.reuse
	}
	entries := append([]object.TreeEntry(nil), node.entries...)
	names := make([]string, 0, len(node.folders))
	for name := range node.folders {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if sha := b.build(node.folders[name]); sha != "" {
			entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: plumbing.NewHash(sha)})
		}
	}
	if len(entries) == 0 {
		return ""
	}
	return b.keep(entries)
}

func (b *treeBuilder) keep(entries []object.TreeEntry) string {
	sortInGitTreeOrder(entries)
	sha := treeHashOf(encodedTreeEntries(entries)).String()
	if _, seen := b.reader.trees[sha]; !seen {
		b.reader.trees[sha] = entries
		b.fresh = append(b.fresh, plannedTree{sha: sha, entries: entries})
	}
	return sha
}

func (b *treeBuilder) buildRoot(node *mergeNode) string {
	if sha := b.build(node); sha != "" {
		return sha
	}
	return b.keep(nil)
}

func (m *gitManager) storePlannedTrees(ctx context.Context, trees []plannedTree) (map[string]string, error) {
	ids := make(map[string]string, len(trees))
	for _, tree := range trees {
		id, _, err := m.storeTreeEntries(ctx, tree.entries)
		if err != nil {
			return nil, err
		}
		ids[tree.sha] = id
	}
	return ids, nil
}

func (m *gitManager) storedTreeID(ctx context.Context, sha string) (string, error) {
	rows, err := m.treeRowsBySHA(ctx, sha)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if treeRowIsStored(row) {
			return row.ID, nil
		}
	}
	return "", fmt.Errorf("tree %s: %w", shortSHA(sha), errTreeNotStored)
}

func (m *gitManager) rootIDOf(ctx context.Context, ids map[string]string, rootSHA string) (string, error) {
	if id, ok := ids[rootSHA]; ok {
		return id, nil
	}
	return m.storedTreeID(ctx, rootSHA)
}

func (m *gitManager) planMergeOfCommits(reader *treeReader, baseID, oursID, theirsID string) (*mergePlan, error) {
	roots := make([]string, 3)
	for i, id := range []string{baseID, oursID, theirsID} {
		root, err := reader.rootOf(id)
		if err != nil {
			return nil, err
		}
		roots[i] = root
	}
	plan := &mergePlan{}
	root, err := reader.planMerge(roots[0], roots[1], roots[2], "", plan)
	if err != nil {
		return nil, err
	}
	plan.root = root
	return plan, nil
}

func (m *gitManager) mergeIntoDefaultByTrees(ctx context.Context, plan *mergePlan, reader *treeReader, source, expectedDefault models.Branch) (models.Branch, error) {
	resolved, conflicts, err := m.resolveOverlapsByTrees(ctx, plan)
	if err != nil {
		return models.Branch{}, err
	}
	if len(conflicts) > 0 {
		return models.Branch{}, &ErrMergeConflict{TaskID: source.Name, ConflictingFiles: conflicts}
	}
	if err := m.placeResolvedFiles(ctx, plan, resolved); err != nil {
		return models.Branch{}, err
	}
	builder := &treeBuilder{reader: reader}
	rootSHA := builder.buildRoot(plan.root)
	ids, err := m.storePlannedTrees(ctx, builder.fresh)
	if err != nil {
		return models.Branch{}, err
	}
	rootID, err := m.rootIDOf(ctx, ids, rootSHA)
	if err != nil {
		return models.Branch{}, err
	}
	message := fmt.Sprintf("Merge branch '%s' into %s", source.Name, expectedDefault.Name)
	mergeCommit, err := m.writeMergeCommitOnTree(ctx, source.RepositoryID, rootID, rootSHA,
		[]string{expectedDefault.HeadCommitID, source.HeadCommitID}, message)
	if err != nil {
		return models.Branch{}, err
	}
	return m.advanceBranchHead(ctx, expectedDefault.ID, mergeCommit.ID, expectedDefault.HeadCommitID)
}

func (m *gitManager) parentHashesOf(ctx context.Context, parentIDs []string) ([]plumbing.Hash, error) {
	hashes := make([]plumbing.Hash, 0, len(parentIDs))
	for _, parentID := range parentIDs {
		parentRow, err := m.commitByID(ctx, parentID)
		if err != nil {
			return nil, fmt.Errorf("get parent commit %s: %w", parentID, err)
		}
		hashes = append(hashes, plumbing.NewHash(parentRow.SHA))
	}
	return hashes, nil
}

func (m *gitManager) writeMergeCommitOnTree(ctx context.Context, repositoryID, rootID, rootSHA string, parentIDs []string, message string) (models.Commit, error) {
	commitTime := time.Now().UTC()
	parentHashes, err := m.parentHashesOf(ctx, parentIDs)
	if err != nil {
		return models.Commit{}, fmt.Errorf("merge commit: %w", err)
	}
	signature := object.Signature{Name: mergeAuthorName, Email: mergeAuthorEmail, When: commitTime}
	commit := &object.Commit{
		TreeHash:     plumbing.NewHash(rootSHA),
		ParentHashes: parentHashes,
		Author:       signature,
		Committer:    signature,
		Message:      message,
	}
	row := mergeCommitRow(repositoryID, message, commitTime.Format(time.RFC3339))
	row.TreeID = rootID
	stored, err := m.storeCommit(ctx, commit, row, parentIDs)
	if err != nil {
		return models.Commit{}, fmt.Errorf("merge commit: %w", err)
	}
	stored.ParentIDs = parentIDs
	return stored, nil
}

func (m *gitManager) replayByTrees(ctx context.Context, branch, target models.Branch, own []models.Commit) ([]replayedCommit, error) {
	reader := m.newTreeReader(ctx)
	tip, err := reader.rootOf(target.HeadCommitID)
	if err != nil {
		return nil, err
	}
	replay := make([]replayedCommit, 0, len(own))
	for _, commit := range own {
		parentRoot, err := reader.rootOf(commit.ParentIDs[0])
		if err != nil {
			return nil, err
		}
		commitRoot, err := reader.rootOf(commit.ID)
		if err != nil {
			return nil, err
		}
		plan := &mergePlan{}
		node, err := reader.planMerge(parentRoot, tip, commitRoot, "", plan)
		if err != nil {
			return nil, err
		}
		if len(plan.overlaps) > 0 {
			return nil, &ErrMergeConflict{TaskID: branch.Name, ConflictingFiles: plan.overlapPaths()}
		}
		builder := &treeBuilder{reader: reader}
		tip = builder.buildRoot(node)
		replay = append(replay, replayedCommit{original: commit, rootSHA: tip, fresh: builder.fresh})
	}
	return replay, nil
}

func (m *gitManager) writeReplayedOnTree(ctx context.Context, repositoryID string, step replayedCommit, parentID string) (models.Commit, error) {
	commitTime := time.Now().UTC()
	parentHashes, err := m.parentHashesOf(ctx, []string{parentID})
	if err != nil {
		return models.Commit{}, err
	}
	ids, err := m.storePlannedTrees(ctx, step.fresh)
	if err != nil {
		return models.Commit{}, err
	}
	rootID, err := m.rootIDOf(ctx, ids, step.rootSHA)
	if err != nil {
		return models.Commit{}, err
	}
	commit := replayedCommitObject(step, parentHashes[0], commitTime)
	commit.TreeHash = plumbing.NewHash(step.rootSHA)
	row := replayedCommitRow(repositoryID, step, commitTime.Format(time.RFC3339))
	row.TreeID = rootID
	stored, err := m.storeCommit(ctx, commit, row, []string{parentID})
	if err != nil {
		return models.Commit{}, err
	}
	stored.ParentIDs = []string{parentID}
	return stored, nil
}
