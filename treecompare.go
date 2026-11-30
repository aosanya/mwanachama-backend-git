package mwanachamagit

import (
	"context"
	"errors"
	"sort"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type treeReader struct {
	m     *gitManager
	ctx   context.Context
	trees map[string][]object.TreeEntry
	roots map[string]string
}

func (m *gitManager) newTreeReader(ctx context.Context) *treeReader {
	return &treeReader{m: m, ctx: ctx, trees: map[string][]object.TreeEntry{}, roots: map[string]string{}}
}

func (r *treeReader) entries(sha string) ([]object.TreeEntry, error) {
	if sha == "" {
		return nil, nil
	}
	if cached, ok := r.trees[sha]; ok {
		return cached, nil
	}
	loaded, err := r.m.loadTree(r.ctx, sha)
	if err != nil {
		return nil, err
	}
	r.trees[sha] = loaded
	return loaded, nil
}

func (r *treeReader) rootOf(commitID string) (string, error) {
	if cached, ok := r.roots[commitID]; ok {
		return cached, nil
	}
	root, err := r.m.rootTreeOf(r.ctx, commitID)
	if err != nil {
		return "", err
	}
	r.roots[commitID] = root
	return root, nil
}

func (r *treeReader) filesOf(entry object.TreeEntry, present bool, path string) (map[string]string, error) {
	files := map[string]string{}
	switch {
	case !present:
	case entry.Mode == filemode.Dir:
		var found []treeFile
		if err := r.collect(entry.Hash.String(), path, &found); err != nil {
			return nil, err
		}
		for _, f := range found {
			files[f.path] = f.sha
		}
	case isWalkedFile(entry.Mode):
		files[path] = entry.Hash.String()
	}
	return files, nil
}

func (r *treeReader) collect(treeSHA, prefix string, files *[]treeFile) error {
	entries, err := r.entries(treeSHA)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := joinTreePath(prefix, e.Name)
		switch {
		case e.Mode == filemode.Dir:
			if err := r.collect(e.Hash.String(), path, files); err != nil {
				return err
			}
		case isWalkedFile(e.Mode):
			*files = append(*files, treeFile{path: path, sha: e.Hash.String(), mode: e.Mode})
		}
	}
	return nil
}

func entryIndex(entries []object.TreeEntry) map[string]object.TreeEntry {
	index := make(map[string]object.TreeEntry, len(entries))
	for _, e := range entries {
		index[e.Name] = e
	}
	return index
}

type fileChangeFunc func(path, oldSHA, newSHA string)

func (r *treeReader) diffTrees(fromSHA, toSHA, prefix string, out *[]FileDiff) error {
	return r.changedFiles(fromSHA, toSHA, prefix, func(path, oldSHA, newSHA string) {
		operation := "modified"
		switch {
		case oldSHA == "":
			operation = "added"
		case newSHA == "":
			operation = "deleted"
		}
		*out = append(*out, FileDiff{Path: path, Operation: operation})
	})
}

func (r *treeReader) changedFiles(fromSHA, toSHA, prefix string, emit fileChangeFunc) error {
	if fromSHA == toSHA {
		return nil
	}
	fromEntries, err := r.entries(fromSHA)
	if err != nil {
		return err
	}
	toEntries, err := r.entries(toSHA)
	if err != nil {
		return err
	}
	from, to := entryIndex(fromEntries), entryIndex(toEntries)
	names := map[string]bool{}
	for name := range from {
		names[name] = true
	}
	for name := range to {
		names[name] = true
	}
	for name := range names {
		f, inFrom := from[name]
		t, inTo := to[name]
		path := joinTreePath(prefix, name)
		if inFrom && inTo && f.Mode == filemode.Dir && t.Mode == filemode.Dir {
			if err := r.changedFiles(f.Hash.String(), t.Hash.String(), path, emit); err != nil {
				return err
			}
			continue
		}
		if err := r.changedEntries(f, inFrom, t, inTo, path, emit); err != nil {
			return err
		}
	}
	return nil
}

func (r *treeReader) changedEntries(f object.TreeEntry, inFrom bool, t object.TreeEntry, inTo bool, path string, emit fileChangeFunc) error {
	fromFiles, err := r.filesOf(f, inFrom, path)
	if err != nil {
		return err
	}
	toFiles, err := r.filesOf(t, inTo, path)
	if err != nil {
		return err
	}
	for p, sha := range toFiles {
		if before, ok := fromFiles[p]; !ok || before != sha {
			emit(p, fromFiles[p], sha)
		}
	}
	for p, sha := range fromFiles {
		if _, ok := toFiles[p]; !ok {
			emit(p, sha, "")
		}
	}
	return nil
}

func (m *gitManager) diffCommitsByTrees(ctx context.Context, fromCommitID, toCommitID string) ([]FileDiff, error) {
	r := m.newTreeReader(ctx)
	fromRoot, err := r.rootOf(fromCommitID)
	if err != nil {
		return nil, err
	}
	toRoot, err := r.rootOf(toCommitID)
	if err != nil {
		return nil, err
	}
	var diffs []FileDiff
	if err := r.diffTrees(fromRoot, toRoot, "", &diffs); err != nil {
		return nil, err
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i].Path < diffs[j].Path })
	return diffs, nil
}

func (m *gitManager) diffCommits(ctx context.Context, fromCommitID, toCommitID string) ([]FileDiff, error) {
	if m.readsByWalking() {
		diffs, err := m.diffCommitsByTrees(ctx, fromCommitID, toCommitID)
		if !errors.Is(err, errTreeNotStored) {
			return diffs, err
		}
	}
	fromBlobs, err := m.allBlobsAtCommit(ctx, fromCommitID)
	if err != nil {
		return nil, err
	}
	toBlobs, err := m.allBlobsAtCommit(ctx, toCommitID)
	if err != nil {
		return nil, err
	}
	return diffBlobs(fromBlobs, toBlobs), nil
}

type fileState struct {
	sha     string
	present bool
}

func fileStateNamed(entries []object.TreeEntry, name string) fileState {
	at := entryNamed(entries, name)
	if at < 0 || !isWalkedFile(entries[at].Mode) {
		return fileState{}
	}
	return fileState{sha: entries[at].Hash.String(), present: true}
}

func folderSHANamed(entries []object.TreeEntry, name string) string {
	at := entryNamed(entries, name)
	if at < 0 || entries[at].Mode != filemode.Dir {
		return ""
	}
	return entries[at].Hash.String()
}

func (r *treeReader) stateAt(treeSHA string, segments []string) (fileState, error) {
	entries, err := r.entries(treeSHA)
	if err != nil {
		return fileState{}, err
	}
	if len(segments) == 1 {
		return fileStateNamed(entries, segments[0]), nil
	}
	child := folderSHANamed(entries, segments[0])
	if child == "" {
		return fileState{}, nil
	}
	return r.stateAt(child, segments[1:])
}

func (r *treeReader) pathDiffers(fromSHA, toSHA string, segments []string) (bool, error) {
	if fromSHA == toSHA {
		return false, nil
	}
	fromEntries, err := r.entries(fromSHA)
	if err != nil {
		return false, err
	}
	toEntries, err := r.entries(toSHA)
	if err != nil {
		return false, err
	}
	if len(segments) == 1 {
		return fileStateNamed(fromEntries, segments[0]) != fileStateNamed(toEntries, segments[0]), nil
	}
	return r.pathDiffers(folderSHANamed(fromEntries, segments[0]), folderSHANamed(toEntries, segments[0]), segments[1:])
}

func (r *treeReader) touchesPath(commitID string, parentIDs []string, segments []string) (bool, error) {
	if len(segments) == 0 {
		return false, nil
	}
	root, err := r.rootOf(commitID)
	if err != nil {
		return false, err
	}
	if len(parentIDs) == 0 {
		own, err := r.stateAt(root, segments)
		return own.present, err
	}
	for _, parentID := range parentIDs {
		parentRoot, err := r.rootOf(parentID)
		if err != nil {
			return false, err
		}
		differs, err := r.pathDiffers(parentRoot, root, segments)
		if err != nil {
			return false, err
		}
		if !differs {
			return false, nil
		}
	}
	return true, nil
}

func (m *gitManager) commitTouchesPathByTrees(ctx context.Context, reader *treeReader, commitID, path string) bool {
	if !m.readsByWalking() {
		return m.commitTouchesPath(ctx, commitID, path)
	}
	parentIDs, err := m.commitParentIDs(ctx, commitID)
	if err != nil {
		return true
	}
	touches, err := reader.touchesPath(commitID, parentIDs, pathSegments(path))
	if errors.Is(err, errTreeNotStored) {
		return m.commitTouchesPath(ctx, commitID, path)
	}
	if err != nil {
		return true
	}
	return touches
}
