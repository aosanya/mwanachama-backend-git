package mwanachamagit

import (
	"context"
	"errors"
	"fmt"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func (m *gitManager) allBlobsAtCommit(ctx context.Context, commitID string) ([]models.Blob, error) {
	if m.treesAsEntries() {
		blobs, err := m.walkedBlobsAtCommit(ctx, commitID)
		if !errors.Is(err, errTreeNotStored) {
			if err != nil {
				return nil, fmt.Errorf("allBlobsAtCommit %s: %w", commitID, err)
			}
			return blobs, nil
		}
	}
	blobs, err := BlobsAtCommit(m.db.WithContext(ctx), m.tables, commitID)
	if err != nil {
		return nil, fmt.Errorf("allBlobsAtCommit %s: %w", commitID, err)
	}
	return blobs, nil
}
