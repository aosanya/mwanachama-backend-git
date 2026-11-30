package mwanachamagit

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/filemode"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type blobKey struct {
	sha  string
	path string
}

func (m *gitManager) rootTreeOf(ctx context.Context, commitID string) (string, error) {
	var commit models.Commit
	if err := m.db.WithContext(ctx).Table(m.tables.Commits).Where("id = ?", commitID).Limit(1).Find(&commit).Error; err != nil {
		return "", fmt.Errorf("commit %s: %w", commitID, err)
	}
	if commit.ID == "" || commit.TreeID == "" {
		return "", nil
	}
	var tree models.Tree
	if err := m.db.WithContext(ctx).Table(m.tables.Trees).Where("id = ?", commit.TreeID).Limit(1).Find(&tree).Error; err != nil {
		return "", fmt.Errorf("tree of commit %s: %w", commitID, err)
	}
	if tree.ID == "" {
		return "", fmt.Errorf("tree of commit %s: %w", commitID, errTreeNotStored)
	}
	return tree.SHA, nil
}

func (m *gitManager) blobsForFiles(ctx context.Context, files []treeFile) ([]models.Blob, error) {
	wanted := make(map[string]bool, len(files))
	var shas []string
	for _, f := range files {
		if !wanted[f.sha] {
			wanted[f.sha] = true
			shas = append(shas, f.sha)
		}
	}
	rows := map[blobKey]models.Blob{}
	for _, chunk := range chunked(shas) {
		var found []models.Blob
		err := m.db.WithContext(ctx).Table(m.tables.Blobs).
			Where("sha IN ? AND NOT deleted", chunk).Order("created_at").Order("id").Find(&found).Error
		if err != nil {
			return nil, fmt.Errorf("files by hash: %w", err)
		}
		for _, b := range found {
			rows[blobKey{sha: b.SHA, path: b.Path}] = b
		}
	}
	blobs := make([]models.Blob, 0, len(files))
	for _, f := range files {
		if row, ok := rows[blobKey{sha: f.sha, path: f.path}]; ok {
			blobs = append(blobs, row)
			continue
		}
		blobs = append(blobs, m.blobOfEntry(f))
	}
	return blobs, nil
}

func (m *gitManager) blobOfEntry(f treeFile) models.Blob {
	size, _ := m.blobBytes.size(f.sha)
	return models.Blob{SHA: f.sha, Path: f.path, Name: fileName(f.path), Extension: fileExtension(f.path), Size: size}
}

func (m *gitManager) walkedBlobsAtCommit(ctx context.Context, commitID string) ([]models.Blob, error) {
	root, err := m.rootTreeOf(ctx, commitID)
	if err != nil {
		return nil, err
	}
	files, err := m.filesUnder(ctx, root)
	if err != nil {
		return nil, err
	}
	return m.blobsForFiles(ctx, files)
}

func (m *gitManager) walkedBlobAt(ctx context.Context, commitID, path string) (models.Blob, error) {
	root, err := m.rootTreeOf(ctx, commitID)
	if err != nil {
		return models.Blob{}, err
	}
	entry, err := m.fileAt(ctx, root, path)
	if err != nil {
		return models.Blob{}, err
	}
	blobs, err := m.blobsForFiles(ctx, []treeFile{{path: strings.Trim(path, "/"), sha: entry.Hash.String(), mode: entry.Mode}})
	if err != nil {
		return models.Blob{}, err
	}
	return blobs[0], nil
}

func (m *gitManager) walkedDirectory(ctx context.Context, commitID, dir string) ([]FileEntry, error) {
	root, err := m.rootTreeOf(ctx, commitID)
	if err != nil || root == "" {
		return nil, err
	}
	rootEntries, err := m.loadTree(ctx, root)
	if err != nil || len(rootEntries) == 0 {
		return nil, err
	}
	folder := strings.Trim(dir, "/")
	entries, err := m.treeAt(ctx, root, folder)
	if err != nil {
		return nil, err
	}
	var files []treeFile
	for _, e := range entries {
		if isWalkedFile(e.Mode) {
			files = append(files, treeFile{path: joinTreePath(folder, e.Name), sha: e.Hash.String(), mode: e.Mode})
		}
	}
	blobs, err := m.blobsForFiles(ctx, files)
	if err != nil {
		return nil, err
	}
	sizes := make(map[string]int64, len(blobs))
	for _, b := range blobs {
		sizes[b.Path] = b.Size
	}
	var listed []FileEntry
	for _, e := range entries {
		path := joinTreePath(folder, e.Name)
		switch {
		case e.Mode == filemode.Dir:
			listed = append(listed, FileEntry{Name: e.Name, Path: path, IsDir: true})
		case isWalkedFile(e.Mode):
			listed = append(listed, FileEntry{Name: e.Name, Path: path, Size: sizes[path]})
		}
	}
	return listed, nil
}
