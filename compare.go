package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (m *gitManager) Compare(ctx context.Context, req CompareRequest) (Comparison, error) {
	mode, base, err := compareChoices(req)
	if err != nil {
		return Comparison{}, err
	}
	repoID, err := m.compareRepository(ctx, req.Repo)
	if err != nil {
		return Comparison{}, err
	}
	fromID, err := m.resolveNamedRef(ctx, repoID, req.From)
	if err != nil {
		return Comparison{}, fmt.Errorf("Compare: from %q: %w", req.From, err)
	}
	toID, err := m.resolveNamedRef(ctx, repoID, req.To)
	if err != nil {
		return Comparison{}, fmt.Errorf("Compare: to %q: %w", req.To, err)
	}
	startID := fromID
	out := Comparison{From: m.shaOfCommit(ctx, fromID), To: m.shaOfCommit(ctx, toID), Items: []ChangedFile{}}
	if base == CompareBaseMerge {
		mergeBaseID, err := m.mergeBase(ctx, fromID, toID)
		if err != nil {
			return Comparison{}, fmt.Errorf("Compare: merge base: %w", err)
		}
		if mergeBaseID != "" {
			startID = mergeBaseID
			out.Base = m.shaOfCommit(ctx, mergeBaseID)
		}
	}
	diffs, err := m.diffCommits(ctx, startID, toID)
	if err != nil {
		return Comparison{}, fmt.Errorf("Compare: %w", err)
	}
	diffs = diffsUnder(diffs, req.Path)
	out.Total = len(diffs)
	for _, d := range pageOfDiffs(diffs, req.Limit, req.Offset) {
		file, err := m.changedFile(ctx, startID, toID, d, mode == CompareModePatch)
		if err != nil {
			return Comparison{}, fmt.Errorf("Compare: %s: %w", d.Path, err)
		}
		out.Items = append(out.Items, file)
	}
	return out, nil
}

func compareChoices(req CompareRequest) (string, string, error) {
	mode := req.Mode
	if mode == "" {
		mode = CompareModeFiles
	}
	base := req.Base
	if base == "" {
		base = CompareBaseMerge
	}
	if mode != CompareModeFiles && mode != CompareModePatch {
		return "", "", ErrCompareChoice
	}
	if base != CompareBaseMerge && base != CompareBaseTips {
		return "", "", ErrCompareChoice
	}
	return mode, base, nil
}

func (m *gitManager) compareRepository(ctx context.Context, repo string) (string, error) {
	if repo == "" {
		return "", nil
	}
	if row, err := m.GetRepository(ctx, repo); err == nil {
		return row.ID, nil
	}
	row, err := m.GetRepositoryByName(ctx, repo)
	if err != nil {
		return "", ErrRepoNotInitialised
	}
	return row.ID, nil
}

func (m *gitManager) resolveNamedRef(ctx context.Context, repoID, ref string) (string, error) {
	if ref == "" {
		return "", ErrRefNotFound
	}
	if commitID, err := m.resolveRef(ctx, ref); err == nil {
		return commitID, nil
	}
	if repoID == "" {
		return "", ErrRefNotFound
	}
	branch, err := m.GetBranchByName(ctx, repoID, ref)
	if err != nil || branch.HeadCommitID == "" {
		return "", ErrRefNotFound
	}
	return branch.HeadCommitID, nil
}

func (m *gitManager) shaOfCommit(ctx context.Context, commitID string) string {
	row, err := m.commitByID(ctx, commitID)
	if err != nil {
		return commitID
	}
	return row.SHA
}

func diffsUnder(diffs []FileDiff, path string) []FileDiff {
	path = strings.Trim(path, "/")
	if path == "" {
		return diffs
	}
	var out []FileDiff
	for _, d := range diffs {
		if d.Path == path || strings.HasPrefix(d.Path, path+"/") {
			out = append(out, d)
		}
	}
	return out
}

func pageOfDiffs(diffs []FileDiff, limit, offset int) []FileDiff {
	if limit <= 0 {
		limit = compareLimitNormal
	}
	limit = min(limit, compareLimitMost)
	if offset >= len(diffs) {
		return nil
	}
	return diffs[offset:min(len(diffs), offset+limit)]
}

func (m *gitManager) changedFile(ctx context.Context, fromID, toID string, d FileDiff, withPatch bool) (ChangedFile, error) {
	file := ChangedFile{Path: d.Path, Operation: d.Operation}
	before, err := m.textAtCommit(ctx, fromID, d.Path)
	if err != nil {
		return ChangedFile{}, err
	}
	after, err := m.textAtCommit(ctx, toID, d.Path)
	if err != nil {
		return ChangedFile{}, err
	}
	if before.binary || after.binary {
		file.Binary = true
		return file, nil
	}
	ops := lineOpsOf(before.text, after.text)
	file.Added, file.Removed = countLineOps(ops)
	if withPatch {
		file.Patch = unifiedPatch(d.Path, before.present, after.present, ops)
	}
	return file, nil
}

type commitText struct {
	present bool
	binary  bool
	text    string
}

func (m *gitManager) textAtCommit(ctx context.Context, commitID, path string) (commitText, error) {
	blob, err := m.findBlobAtCommit(ctx, commitID, path)
	if errors.Is(err, ErrFileNotFound) {
		return commitText{}, nil
	}
	if err != nil {
		return commitText{}, err
	}
	side, err := m.mergeSideOfBlob(blob)
	if err != nil {
		return commitText{}, err
	}
	if !side.usable || strings.ContainsRune(side.text, 0) {
		return commitText{present: true, binary: true}, nil
	}
	return commitText{present: true, text: side.text}, nil
}
