package mwanachamagit

import (
	"context"
	"errors"
)

func (g *RoutedGitManager) Compare(ctx context.Context, req CompareRequest) (Comparison, error) {
	compare := func(f *RepoFile) (Comparison, error) { return f.Compare(ctx, req) }
	if req.Repo != "" {
		out, err := call(g.repo(ctx, req.Repo), compare)
		if !errors.Is(err, ErrRepoNotInitialised) {
			return out, err
		}
		return call(g.named(ctx, req.Repo), compare)
	}
	var out Comparison
	err := g.locate(ctx, "", ErrRefNotFound, func(file *RepoFile) (bool, error) {
		found, err := file.Compare(ctx, req)
		if errors.Is(err, ErrRefNotFound) {
			return false, nil
		}
		out = found
		return err == nil, err
	})
	return out, err
}
