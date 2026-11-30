package mwanachamagit

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

var errTreeNotStored = errors.New("tree is not stored")

func (m *gitManager) treesAsEntries() bool {
	_, ok := m.blobBytes.(objectBlobBytes)
	return ok
}

func (m *gitManager) readsByWalking() bool {
	return m.blobBytes != nil
}

func (m *gitManager) treeRowsBySHA(ctx context.Context, sha string) ([]models.Tree, error) {
	var rows []models.Tree
	err := m.db.WithContext(ctx).Table(m.tables.Trees).
		Where("sha = ? AND NOT deleted", sha).Order("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("tree %s: %w", shortSHA(sha), err)
	}
	return rows, nil
}

func treeRowIsStored(row models.Tree) bool {
	return row.Data != "" || row.Entries != ""
}

func (m *gitManager) storeTree(ctx context.Context, raw []byte) (string, string, error) {
	sha := treeHashOf(raw).String()
	entries, err := treeEntriesOfRaw(raw)
	if err != nil {
		return "", "", fmt.Errorf("tree %s: %w", shortSHA(sha), err)
	}
	entriesJSON, err := treeEntriesJSON(entries)
	if err != nil {
		return "", "", err
	}
	data := ""
	if !bytes.Equal(encodedTreeEntries(entries), raw) {
		data = base64.StdEncoding.EncodeToString(raw)
	}
	rows, err := m.treeRowsBySHA(ctx, sha)
	if err != nil {
		return "", "", err
	}
	for _, row := range rows {
		if treeRowIsStored(row) {
			return row.ID, sha, nil
		}
	}
	fields := map[string]any{"entries": entriesJSON, "data": data, "size": int64(len(raw))}
	if len(rows) > 0 {
		err := m.db.WithContext(ctx).Table(m.tables.Trees).Where("id = ?", rows[0].ID).Updates(fields).Error
		if err != nil {
			return "", "", fmt.Errorf("store tree %s: %w", shortSHA(sha), err)
		}
		return rows[0].ID, sha, nil
	}
	row := models.Tree{SHA: sha, Entries: entriesJSON, Data: data, Size: int64(len(raw)), CreatedAt: models.NowRFC3339()}
	ensureID(&row)
	if err := m.db.WithContext(ctx).Table(m.tables.Trees).Create(&row).Error; err != nil {
		return "", "", fmt.Errorf("store tree %s: %w", shortSHA(sha), err)
	}
	return row.ID, sha, nil
}

func (m *gitManager) storeTreeEntries(ctx context.Context, entries []object.TreeEntry) (string, string, error) {
	return m.storeTree(ctx, encodedTreeEntries(entries))
}

func (m *gitManager) loadTree(ctx context.Context, sha string) ([]object.TreeEntry, error) {
	rows, err := m.treeRowsBySHA(ctx, sha)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if treeRowIsStored(row) {
			return checkedTreeEntries(row)
		}
	}
	return nil, fmt.Errorf("tree %s: %w", shortSHA(sha), errTreeNotStored)
}

func checkedTreeEntries(row models.Tree) ([]object.TreeEntry, error) {
	tampered := fmt.Errorf("tree %s: %w", shortSHA(row.SHA), ErrContentTampered)
	if row.Data != "" {
		raw, err := base64.StdEncoding.DecodeString(row.Data)
		if err != nil || treeHashOf(raw).String() != row.SHA {
			return nil, tampered
		}
		return treeEntriesOfRaw(raw)
	}
	entries, err := parseTreeEntries(row.Entries)
	if err != nil || !treeRegenerates(row.SHA, entries) {
		return nil, tampered
	}
	return entries, nil
}

func (m *gitManager) storedTreeBytes(ctx context.Context, sha string) ([]byte, error) {
	rows, err := m.treeRowsBySHA(ctx, sha)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Data != "" {
			raw, err := base64.StdEncoding.DecodeString(row.Data)
			if err == nil && treeHashOf(raw).String() == sha {
				return raw, nil
			}
			return nil, fmt.Errorf("tree %s: %w", shortSHA(sha), ErrContentTampered)
		}
		if row.Entries != "" {
			entries, err := checkedTreeEntries(row)
			if err != nil {
				return nil, err
			}
			return encodedTreeEntries(entries), nil
		}
	}
	return nil, fmt.Errorf("tree %s: %w", shortSHA(sha), errTreeNotStored)
}
