package mwanachamagit

import (
	"context"
	"fmt"
	"slices"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type headFileSearcher interface {
	searchFiles(ctx context.Context, query string, files []models.Blob, limit int) ([]BlobSearchResult, error)
}

func (m *gitManager) searchBranchHead(ctx context.Context, req SearchBlobsRequest, limit int) ([]BlobSearchResult, error) {
	files, err := m.filesAtNamedBranchHead(ctx, req.RepositoryName, req.BranchName)
	if err != nil {
		return nil, fmt.Errorf("SearchBlobs: %w", err)
	}
	if len(files) == 0 {
		return []BlobSearchResult{}, nil
	}
	if searcher, ok := m.searcher.(headFileSearcher); ok {
		return searcher.searchFiles(ctx, req.Query, files, limit)
	}
	return m.searchEveryRowAndKeep(ctx, req.Query, files, limit)
}

func (m *gitManager) filesAtNamedBranchHead(ctx context.Context, repositoryName, branchName string) ([]models.Blob, error) {
	repo, err := m.GetRepositoryByName(ctx, repositoryName)
	if err != nil {
		return nil, err
	}
	branch, err := m.GetBranchByName(ctx, repo.ID, branchName)
	if err != nil || branch.HeadCommitID == "" {
		return nil, err
	}
	files, err := m.allBlobsAtCommit(ctx, branch.HeadCommitID)
	if err != nil {
		return nil, fileSearchError{cause: err}
	}
	return files, nil
}

func (m *gitManager) searchEveryRowAndKeep(ctx context.Context, query string, files []models.Blob, limit int) ([]BlobSearchResult, error) {
	var rows int64
	if err := m.db.WithContext(ctx).Table(m.tables.Blobs).Where("NOT deleted").Count(&rows).Error; err != nil {
		return nil, fileSearchError{cause: err}
	}
	if rows == 0 {
		return []BlobSearchResult{}, nil
	}
	found, err := m.searcher.Search(ctx, query, int(rows))
	if err != nil {
		return nil, err
	}
	kept, err := m.resultsAmongFiles(ctx, found, files)
	if err != nil {
		return nil, fileSearchError{cause: err}
	}
	return firstResultPerPath(kept, limit), nil
}

func (m *gitManager) resultsAmongFiles(ctx context.Context, found []BlobSearchResult, files []models.Blob) ([]BlobSearchResult, error) {
	ids := make([]string, len(found))
	for i, result := range found {
		ids[i] = result.ID
	}
	contentOf, err := m.blobSHAsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	atHead := make(map[blobKey]models.Blob, len(files))
	for _, f := range slices.Backward(files) {
		atHead[blobKey{sha: f.SHA, path: f.Path}] = f
	}
	var kept []BlobSearchResult
	for _, result := range found {
		if f, ok := atHead[blobKey{sha: contentOf[result.ID], path: result.Path}]; ok {
			result.ID = f.ID
			kept = append(kept, result)
		}
	}
	return kept, nil
}

func pathsByContent(files []models.Blob) (map[string][]blobAtPath, []string) {
	paths := map[string][]blobAtPath{}
	contents := []string{}
	for _, f := range files {
		if _, known := paths[f.SHA]; !known {
			contents = append(contents, f.SHA)
		}
		paths[f.SHA] = append(paths[f.SHA], blobAtPath{id: f.ID, path: f.Path, name: f.Name, extension: f.Extension})
	}
	return paths, contents
}

func firstResultPerPath(results []BlobSearchResult, limit int) []BlobSearchResult {
	kept := []BlobSearchResult{}
	listed := map[string]bool{}
	for _, result := range results {
		if len(kept) < limit && !listed[result.Path] {
			listed[result.Path] = true
			kept = append(kept, result)
		}
	}
	return kept
}
