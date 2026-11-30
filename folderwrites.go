package mwanachamagit

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"

	"gorm.io/gorm/clause"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type fileFolder struct {
	files   map[string]plumbing.Hash
	folders map[string]*fileFolder
}

func newFileFolder() *fileFolder {
	return &fileFolder{files: map[string]plumbing.Hash{}, folders: map[string]*fileFolder{}}
}

func (f *fileFolder) add(path string, blob plumbing.Hash) {
	segments := pathSegments(path)
	if len(segments) == 0 {
		return
	}
	at := f
	for _, name := range segments[:len(segments)-1] {
		next, ok := at.folders[name]
		if !ok {
			next = newFileFolder()
			at.folders[name] = next
		}
		at = next
	}
	at.files[segments[len(segments)-1]] = blob
}

func (m *gitManager) storeFolder(ctx context.Context, f *fileFolder) (string, string, error) {
	entries := make([]object.TreeEntry, 0, len(f.files)+len(f.folders))
	for name, blob := range f.files {
		entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Regular, Hash: blob})
	}
	for name, sub := range f.folders {
		_, sha, err := m.storeFolder(ctx, sub)
		if err != nil {
			return "", "", err
		}
		entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: plumbing.NewHash(sha)})
	}
	sortInGitTreeOrder(entries)
	return m.storeTreeEntries(ctx, entries)
}

func (m *gitManager) storeTreesOfFiles(ctx context.Context, files map[string]plumbing.Hash) (string, string, error) {
	root := newFileFolder()
	for path, blob := range files {
		root.add(path, blob)
	}
	return m.storeFolder(ctx, root)
}

func (m *gitManager) walkableRootOf(ctx context.Context, commitID string) (string, error) {
	if commitID == "" {
		return "", nil
	}
	root, err := m.rootTreeOf(ctx, commitID)
	if err == nil && root != "" {
		_, err = m.loadTree(ctx, root)
	}
	if !errors.Is(err, errTreeNotStored) {
		return root, err
	}
	blobs, err := BlobsAtCommit(m.db.WithContext(ctx), m.tables, commitID)
	if err != nil {
		return "", fmt.Errorf("files of commit %s: %w", commitID, err)
	}
	files := make(map[string]plumbing.Hash, len(blobs))
	for _, b := range blobs {
		if b.Path != "" && b.SHA != "" {
			files[b.Path] = plumbing.NewHash(b.SHA)
		}
	}
	_, sha, err := m.storeTreesOfFiles(ctx, files)
	return sha, err
}

func (m *gitManager) storeCommit(ctx context.Context, commit *object.Commit, row models.Commit, parentIDs []string) (models.Commit, error) {
	encoded := &plumbing.MemoryObject{}
	if err := commit.Encode(encoded); err != nil {
		return models.Commit{}, fmt.Errorf("encode commit: %w", err)
	}
	raw, err := rawObjectBytes(encoded)
	if err != nil {
		return models.Commit{}, fmt.Errorf("encode commit: %w", err)
	}
	row.SHA = encoded.Hash().String()
	row.Size = encoded.Size()
	parentSHAs := make([]string, len(commit.ParentHashes))
	for i, p := range commit.ParentHashes {
		parentSHAs[i] = p.String()
	}
	if !commitRegenerates(row, commit.TreeHash.String(), parentSHAs) {
		row.Data = base64.StdEncoding.EncodeToString(raw)
	}
	ensureID(&row)
	if err := m.db.WithContext(ctx).Table(m.tables.Commits).Create(&row).Error; err != nil {
		return models.Commit{}, fmt.Errorf("create commit: %w", err)
	}
	if len(parentIDs) > 0 {
		parentRows := commitParentsOf(row.ID, parentIDs)
		ensureID(&parentRows)
		if err := m.db.WithContext(ctx).Table(m.tables.CommitParents).Create(&parentRows).Error; err != nil {
			return models.Commit{}, fmt.Errorf("link parents: %w", err)
		}
	}
	return row, nil
}

func (m *gitManager) commitFolderChange(ctx context.Context, change pathChange) (models.Commit, error) {
	parent := ""
	if len(change.parentIDs) > 0 {
		parent = change.parentIDs[0]
	}
	root, err := m.walkableRootOf(ctx, parent)
	if err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	var blob *plumbing.Hash
	if !change.remove {
		blob = &change.blobHash
	}
	rootID, rootSHA, err := m.replaceAt(ctx, root, change.path, blob)
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			return models.Commit{}, ErrFileNotFound
		}
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	row, err := m.storeCommit(ctx, change.commitObject(plumbing.NewHash(rootSHA)), change.commitRow(rootID), change.parentIDs)
	if err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	if err := m.linkRootToEveryFile(ctx, rootID, rootSHA); err != nil {
		return models.Commit{}, fmt.Errorf("WriteFile: %w", err)
	}
	return row, nil
}

func (m *gitManager) linkRootToEveryFile(ctx context.Context, rootID, rootSHA string) error {
	files, err := m.filesUnder(ctx, rootSHA)
	if err != nil {
		return err
	}
	blobs, err := m.blobsForFiles(ctx, files)
	if err != nil {
		return err
	}
	m.linkRootToBlobs(ctx, rootID, blobs)
	return nil
}

func (m *gitManager) linkRootToBlobs(ctx context.Context, rootID string, blobs []models.Blob) {
	links := make([]models.TreeBlob, 0, len(blobs))
	for _, b := range blobs {
		if b.ID != "" {
			links = append(links, models.TreeBlob{TreeID: rootID, BlobID: b.ID})
		}
	}
	if len(links) == 0 {
		return
	}
	if err := m.db.WithContext(ctx).Table(m.tables.TreeBlobs).
		Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&links, 200).Error; err != nil {
		log.Printf("link tree_blobs of tree %s: %v (non-fatal)", rootID, err)
	}
}

func (m *gitManager) storeFolderCommit(ctx context.Context, files map[string]plumbing.Hash, commit *object.Commit, row models.Commit, parentIDs, blobIDs []string) (models.Commit, error) {
	rootID, rootSHA, err := m.storeTreesOfFiles(ctx, files)
	if err != nil {
		return models.Commit{}, err
	}
	commit.TreeHash = plumbing.NewHash(rootSHA)
	row.TreeID = rootID
	stored, err := m.storeCommit(ctx, commit, row, parentIDs)
	if err != nil {
		return models.Commit{}, err
	}
	blobs := make([]models.Blob, len(blobIDs))
	for i, id := range blobIDs {
		blobs[i].ID = id
	}
	m.linkRootToBlobs(ctx, rootID, blobs)
	return stored, nil
}
