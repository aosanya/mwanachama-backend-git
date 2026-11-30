package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

var errPathThroughFile = errors.New("a file is in the way of this path")

var errFolderAtPath = errors.New("this path is a folder, not a file")

type treeFile struct {
	path string
	sha  string
	mode filemode.FileMode
}

func pathSegments(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func entryNamed(entries []object.TreeEntry, name string) int {
	for i, e := range entries {
		if e.Name == name {
			return i
		}
	}
	return -1
}

func (m *gitManager) treeAt(ctx context.Context, rootSHA, dir string) ([]object.TreeEntry, error) {
	if rootSHA == "" {
		return nil, ErrFileNotFound
	}
	entries, err := m.loadTree(ctx, rootSHA)
	if err != nil {
		return nil, err
	}
	for _, name := range pathSegments(dir) {
		at := entryNamed(entries, name)
		if at < 0 || entries[at].Mode != filemode.Dir {
			return nil, ErrFileNotFound
		}
		if entries, err = m.loadTree(ctx, entries[at].Hash.String()); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func (m *gitManager) fileAt(ctx context.Context, rootSHA, path string) (object.TreeEntry, error) {
	segments := pathSegments(path)
	if len(segments) == 0 {
		return object.TreeEntry{}, ErrFileNotFound
	}
	entries, err := m.treeAt(ctx, rootSHA, strings.Join(segments[:len(segments)-1], "/"))
	if err != nil {
		return object.TreeEntry{}, err
	}
	at := entryNamed(entries, segments[len(segments)-1])
	if at < 0 || !isWalkedFile(entries[at].Mode) {
		return object.TreeEntry{}, ErrFileNotFound
	}
	return entries[at], nil
}

func isWalkedFile(mode filemode.FileMode) bool {
	return mode != filemode.Dir && mode != filemode.Submodule
}

func (m *gitManager) filesUnder(ctx context.Context, rootSHA string) ([]treeFile, error) {
	if rootSHA == "" {
		return nil, nil
	}
	var files []treeFile
	err := m.collectFiles(ctx, rootSHA, "", &files)
	return files, err
}

func (m *gitManager) collectFiles(ctx context.Context, treeSHA, prefix string, files *[]treeFile) error {
	entries, err := m.loadTree(ctx, treeSHA)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := joinTreePath(prefix, e.Name)
		switch {
		case e.Mode == filemode.Dir:
			if err := m.collectFiles(ctx, e.Hash.String(), path, files); err != nil {
				return err
			}
		case isWalkedFile(e.Mode):
			*files = append(*files, treeFile{path: path, sha: e.Hash.String(), mode: e.Mode})
		}
	}
	return nil
}

func (m *gitManager) replaceAt(ctx context.Context, rootSHA, path string, blob *plumbing.Hash) (string, string, error) {
	segments := pathSegments(path)
	if len(segments) == 0 {
		return "", "", fmt.Errorf("%q: %w", path, errFolderAtPath)
	}
	id, sha, err := m.rewriteTree(ctx, rootSHA, segments, blob)
	if err != nil {
		return "", "", fmt.Errorf("%q: %w", path, err)
	}
	if sha == "" {
		return m.storeTreeEntries(ctx, nil)
	}
	return id, sha, nil
}

func (m *gitManager) rewriteTree(ctx context.Context, treeSHA string, segments []string, blob *plumbing.Hash) (string, string, error) {
	var entries []object.TreeEntry
	if treeSHA != "" {
		loaded, err := m.loadTree(ctx, treeSHA)
		if err != nil {
			return "", "", err
		}
		entries = append(entries, loaded...)
	}
	name := segments[0]
	at := entryNamed(entries, name)
	var err error
	if len(segments) == 1 {
		entries, err = withFileReplaced(entries, at, name, blob)
	} else {
		entries, err = m.withFolderRewritten(ctx, entries, at, segments, blob)
	}
	if err != nil {
		return "", "", err
	}
	if len(entries) == 0 {
		return "", "", nil
	}
	sortInGitTreeOrder(entries)
	return m.storeTreeEntries(ctx, entries)
}

func withFileReplaced(entries []object.TreeEntry, at int, name string, blob *plumbing.Hash) ([]object.TreeEntry, error) {
	if at >= 0 && entries[at].Mode == filemode.Dir {
		if blob == nil {
			return nil, ErrFileNotFound
		}
		return nil, errFolderAtPath
	}
	if blob == nil {
		if at < 0 {
			return nil, ErrFileNotFound
		}
		return append(entries[:at], entries[at+1:]...), nil
	}
	if at >= 0 {
		entries[at].Hash = *blob
		return entries, nil
	}
	return append(entries, object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: *blob}), nil
}

func (m *gitManager) withFolderRewritten(ctx context.Context, entries []object.TreeEntry, at int, segments []string, blob *plumbing.Hash) ([]object.TreeEntry, error) {
	childSHA := ""
	if at >= 0 {
		if entries[at].Mode != filemode.Dir {
			if blob == nil {
				return nil, ErrFileNotFound
			}
			return nil, errPathThroughFile
		}
		childSHA = entries[at].Hash.String()
	} else if blob == nil {
		return nil, ErrFileNotFound
	}
	_, child, err := m.rewriteTree(ctx, childSHA, segments[1:], blob)
	if err != nil {
		return nil, err
	}
	if child == "" {
		return append(entries[:at], entries[at+1:]...), nil
	}
	folder := object.TreeEntry{Name: segments[0], Mode: filemode.Dir, Hash: plumbing.NewHash(child)}
	if at >= 0 {
		entries[at] = folder
		return entries, nil
	}
	return append(entries, folder), nil
}
