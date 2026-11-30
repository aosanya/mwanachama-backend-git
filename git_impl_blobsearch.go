package mwanachamagit

import (
	"context"
	"fmt"
)

type repositorySearcher interface {
	searchRepository(ctx context.Context, query, repositoryID string, limit int) ([]BlobSearchResult, error)
}

func (m *gitManager) SearchBlobs(ctx context.Context, req SearchBlobsRequest) ([]BlobSearchResult, error) {
	if req.Query == "" {
		return nil, ErrQueryRequired
	}
	if m.searcher == nil {
		return []BlobSearchResult{}, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultBlobSearchLimit
	}
	if req.BranchName != "" {
		return m.searchBranchHead(ctx, req, limit)
	}
	if searcher, ok := m.searcher.(repositorySearcher); ok {
		return m.searchNamedRepository(ctx, searcher, req, limit)
	}
	return m.searcher.Search(ctx, req.Query, limit)
}

func (m *gitManager) searchNamedRepository(ctx context.Context, searcher repositorySearcher, req SearchBlobsRequest, limit int) ([]BlobSearchResult, error) {
	repo, err := m.GetRepositoryByName(ctx, req.RepositoryName)
	if err != nil {
		return nil, fmt.Errorf("SearchBlobs: %w", err)
	}
	return searcher.searchRepository(ctx, req.Query, repo.ID, limit)
}
