package mwanachamagit

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing/filemode"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type headFiles struct {
	treeID     string
	blobs      []models.Blob
	idsBySHA   map[string][]string
	shaByID    map[string]string
	folderSHAs map[string]string
	holderByID map[string]string
}

func (h headFiles) holderOf(blobID string) string {
	if holder, ok := h.holderByID[blobID]; ok {
		return holder
	}
	return h.treeID
}

func (h headFiles) blobIDs() []string {
	ids := make([]string, 0, len(h.blobs))
	for _, b := range h.blobs {
		if b.ID != "" {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

func (m *gitManager) headFilesOf(ctx context.Context, branch models.Branch) (headFiles, error) {
	head := headFiles{idsBySHA: map[string][]string{}, shaByID: map[string]string{}}
	if branch.HeadCommitID == "" {
		return head, nil
	}
	blobs, folders, err := m.blobsAndFoldersAtCommit(ctx, branch.HeadCommitID)
	if err != nil {
		return headFiles{}, fmt.Errorf("blobs on branch %s: %w", branch.ID, err)
	}
	head.blobs, head.folderSHAs = blobs, folders
	for _, b := range blobs {
		if b.ID == "" {
			continue
		}
		head.shaByID[b.ID] = b.SHA
		head.idsBySHA[b.SHA] = append(head.idsBySHA[b.SHA], b.ID)
	}
	commits, err := m.commitsByID(ctx, []string{branch.HeadCommitID})
	if err != nil {
		return headFiles{}, fmt.Errorf("head commit of branch %s: %w", branch.ID, err)
	}
	if len(commits) > 0 {
		head.treeID = commits[0].TreeID
	}
	return head, nil
}

func (m *gitManager) blobsAndFoldersAtCommit(ctx context.Context, commitID string) ([]models.Blob, map[string]string, error) {
	if m.readsByWalking() {
		blobs, folders, err := m.walkedHead(ctx, commitID)
		if !errors.Is(err, errTreeNotStored) {
			return blobs, folders, err
		}
	}
	blobs, err := m.allBlobsAtCommit(ctx, commitID)
	return blobs, nil, err
}

func (m *gitManager) walkedHead(ctx context.Context, commitID string) ([]models.Blob, map[string]string, error) {
	reader := m.newTreeReader(ctx)
	root, err := reader.rootOf(commitID)
	if err != nil || root == "" {
		return nil, nil, err
	}
	var files []treeFile
	folders := map[string]string{}
	if err := reader.collectWithFolders(root, "", &files, folders); err != nil {
		return nil, nil, err
	}
	blobs, err := m.blobsForFiles(ctx, files)
	return blobs, folders, err
}

func (r *treeReader) collectWithFolders(treeSHA, prefix string, files *[]treeFile, folders map[string]string) error {
	entries, err := r.entries(treeSHA)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := joinTreePath(prefix, e.Name)
		switch {
		case e.Mode == filemode.Dir:
			folders[path] = e.Hash.String()
			if err := r.collectWithFolders(e.Hash.String(), path, files, folders); err != nil {
				return err
			}
		case isWalkedFile(e.Mode):
			*files = append(*files, treeFile{path: path, sha: e.Hash.String(), mode: e.Mode})
		}
	}
	return nil
}

func (m *gitManager) assignHolders(ctx context.Context, head *headFiles, linked map[string]bool) error {
	shas := distinctValues(head.folderSHAs)
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Trees, keyCol: "sha", selectCols: []string{"id", "sha"}}, shas, treeSHAKey)
	if err != nil {
		return fmt.Errorf("folder trees of the head: %w", err)
	}
	linkedBySHA := map[string]string{}
	for _, row := range rows {
		if linked[row.ID] {
			linkedBySHA[row.SHA] = row.ID
		}
	}
	head.holderByID = map[string]string{}
	for _, b := range head.blobs {
		for dir := dirPath(b.Path); dir != ""; dir = dirPath(dir) {
			if id, ok := linkedBySHA[head.folderSHAs[dir]]; ok {
				head.holderByID[b.ID] = id
				break
			}
		}
	}
	return nil
}

type blobIDAndSHA struct {
	ID  string
	SHA string
}

func (m *gitManager) blobSHAsByID(ctx context.Context, ids []string) (map[string]string, error) {
	found := make(map[string]string, len(ids))
	for _, chunk := range chunked(ids) {
		var rows []blobIDAndSHA
		if err := m.db.WithContext(ctx).Table(m.tables.Blobs).Select("id", "sha").
			Where("id IN ?", chunk).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("blob hashes by id: %w", err)
		}
		for _, r := range rows {
			found[r.ID] = r.SHA
		}
	}
	return found, nil
}

func (m *gitManager) blobRowsOfContent(ctx context.Context, shas []string) (map[string]string, error) {
	found := map[string]string{}
	for _, chunk := range chunked(shas) {
		var rows []blobIDAndSHA
		if err := m.db.WithContext(ctx).Table(m.tables.Blobs).Select("id", "sha").
			Where("sha IN ? AND NOT deleted", chunk).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("blob rows by hash: %w", err)
		}
		for _, r := range rows {
			found[r.ID] = r.SHA
		}
	}
	return found, nil
}

func distinctValues(values map[string]string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func keysOf(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for k := range values {
		out = append(out, k)
	}
	return out
}

func (m *gitManager) contentRowIDsOf(ctx context.Context, ids []string) ([]string, error) {
	if !m.readsByWalking() || len(ids) == 0 {
		return ids, nil
	}
	shas, err := m.blobSHAsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	rows, err := m.blobRowsOfContent(ctx, distinctValues(shas))
	if err != nil {
		return nil, err
	}
	return union(ids, keysOf(rows)), nil
}

func (m *gitManager) contentRowIDsAtCommit(ctx context.Context, commitID string) ([]string, error) {
	if m.readsByWalking() {
		ids, err := m.streamedContentRowIDs(ctx, commitID)
		if !errors.Is(err, errTreeNotStored) {
			return ids, err
		}
	}
	blobs, err := m.allBlobsAtCommit(ctx, commitID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(blobs))
	for i, b := range blobs {
		ids[i] = b.ID
	}
	return m.contentRowIDsOf(ctx, ids)
}

func (m *gitManager) streamedContentRowIDs(ctx context.Context, commitID string) ([]string, error) {
	root, err := m.rootTreeOf(ctx, commitID)
	if err != nil {
		return nil, err
	}
	files, err := m.filesUnder(ctx, root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var shas []string
	for _, f := range files {
		if !seen[f.sha] {
			seen[f.sha] = true
			shas = append(shas, f.sha)
		}
	}
	rows, err := m.blobRowsOfContent(ctx, shas)
	return keysOf(rows), err
}

func (m *gitManager) tagMatchesBlob(alias string) string {
	if !m.readsByWalking() {
		return alias + ".blob_id = b.id"
	}
	return alias + ".blob_id IN (SELECT sib.id FROM " + m.tables.Blobs + " sib WHERE sib.sha = b.sha AND NOT sib.deleted)"
}

func (m *gitManager) headBlobsSharingContent(ctx context.Context, head headFiles, taggedIDs []string) (map[string]bool, error) {
	set := make(map[string]bool, len(taggedIDs))
	if !m.readsByWalking() {
		for _, id := range taggedIDs {
			set[id] = true
		}
		return set, nil
	}
	shas, err := m.blobSHAsByID(ctx, taggedIDs)
	if err != nil {
		return nil, err
	}
	for _, sha := range shas {
		for _, id := range head.idsBySHA[sha] {
			set[id] = true
		}
	}
	return set, nil
}

func (m *gitManager) headBlobEdges(ctx context.Context, frontier []string, head headFiles) ([]RawEdge, error) {
	inFrontier := make(map[string]bool, len(frontier))
	for _, id := range frontier {
		inFrontier[id] = true
	}
	var edges []RawEdge
	frontierSHAs := map[string]string{}
	for _, id := range head.blobIDs() {
		if holder := head.holderOf(id); holder != "" && (inFrontier[holder] || inFrontier[id]) {
			edges = append(edges, RawEdge{Name: "has_blob", FromID: holder, ToID: id})
		}
		if inFrontier[id] {
			frontierSHAs[id] = head.shaByID[id]
		}
	}
	siblings, err := m.blobRowsOfContent(ctx, distinctValues(frontierSHAs))
	if err != nil {
		return nil, err
	}
	around := union(frontier, keysOf(siblings))

	tags, err := m.tagRowsAround(ctx, around, frontier)
	if err != nil {
		return nil, err
	}
	refs, err := m.referenceRowsAround(ctx, around)
	if err != nil {
		return nil, err
	}

	var endpoints []string
	for _, t := range tags {
		endpoints = append(endpoints, t.BlobID)
	}
	for _, r := range refs {
		endpoints = append(endpoints, r.FromBlobID, r.ToBlobID)
	}
	shaOf, err := m.blobSHAsByID(ctx, union(endpoints, nil))
	if err != nil {
		return nil, err
	}
	atHead := func(id string) []string {
		if sha, isBlob := shaOf[id]; isBlob {
			return head.idsBySHA[sha]
		}
		return []string{id}
	}

	seen := map[string]bool{}
	add := func(name, from, to string) {
		key := name + ":" + from + ":" + to
		if seen[key] || !(inFrontier[from] || inFrontier[to]) {
			return
		}
		seen[key] = true
		edges = append(edges, RawEdge{Name: name, FromID: from, ToID: to})
	}
	for _, t := range tags {
		for _, from := range atHead(t.BlobID) {
			add("tagged_with", from, t.KeywordID)
		}
	}
	for _, r := range refs {
		for _, from := range atHead(r.FromBlobID) {
			for _, to := range atHead(r.ToBlobID) {
				add(r.Name, from, to)
			}
		}
	}
	return edges, nil
}

func union(first, second []string) []string {
	seen := make(map[string]bool, len(first)+len(second))
	out := make([]string, 0, len(first)+len(second))
	for _, list := range [][]string{first, second} {
		for _, v := range list {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}

func (m *gitManager) tagRowsAround(ctx context.Context, blobIDs, keywordIDs []string) ([]models.BlobKeywordTag, error) {
	var rows []models.BlobKeywordTag
	read := func(column string, values []string) error {
		for _, chunk := range chunked(values) {
			var found []models.BlobKeywordTag
			if err := m.db.WithContext(ctx).Table(m.tables.BlobKeywordTags).Where(column+" IN ?", chunk).Find(&found).Error; err != nil {
				return fmt.Errorf("tag rows: %w", err)
			}
			rows = append(rows, found...)
		}
		return nil
	}
	if err := read("blob_id", blobIDs); err != nil {
		return nil, err
	}
	if err := read("keyword_id", keywordIDs); err != nil {
		return nil, err
	}
	return rows, nil
}

func (m *gitManager) referenceRowsAround(ctx context.Context, blobIDs []string) ([]models.BlobReference, error) {
	var rows []models.BlobReference
	for _, column := range []string{"from_blob_id", "to_blob_id"} {
		for _, chunk := range chunked(blobIDs) {
			var found []models.BlobReference
			if err := m.db.WithContext(ctx).Table(m.tables.BlobReferences).Where(column+" IN ?", chunk).Find(&found).Error; err != nil {
				return nil, fmt.Errorf("reference rows: %w", err)
			}
			rows = append(rows, found...)
		}
	}
	return rows, nil
}

func (m *gitManager) headReferenceEdges(ctx context.Context, nodeIDs map[string]bool, relationships []string, head headFiles) ([]GraphEdge, error) {
	nodesBySHA := map[string][]string{}
	for id := range nodeIDs {
		if sha, ok := head.shaByID[id]; ok {
			nodesBySHA[sha] = append(nodesBySHA[sha], id)
		}
	}
	shas := make([]string, 0, len(nodesBySHA))
	for sha := range nodesBySHA {
		shas = append(shas, sha)
	}
	siblings, err := m.blobRowsOfContent(ctx, shas)
	if err != nil {
		return nil, err
	}
	rows, err := m.referenceRowsAround(ctx, keysOf(siblings))
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, r := range relationships {
		wanted[r] = true
	}
	seen := map[string]bool{}
	edges := []GraphEdge{}
	for _, r := range rows {
		if len(wanted) > 0 && !wanted[r.Name] && !wanted[r.Descriptor] {
			continue
		}
		for _, from := range nodesBySHA[siblings[r.FromBlobID]] {
			for _, to := range nodesBySHA[siblings[r.ToBlobID]] {
				id := r.Name + ":" + from + ":" + to
				if seen[id] {
					continue
				}
				seen[id] = true
				edges = append(edges, GraphEdge{ID: id, Name: r.Name, FromID: from, ToID: to})
			}
		}
	}
	return edges, nil
}
