package mwanachamagit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const queryGraphDefaultLimit = 50

const neighborhoodMaxNodes = 100

func (m *gitManager) GetNeighborhood(ctx context.Context, branchID, entityID string, depth int) (GraphResult, error) {
	branch, err := m.GetBranch(ctx, branchID)
	if err != nil {
		if errors.Is(err, ErrBranchNotFound) {
			return GraphResult{}, ErrBranchNotFound
		}
		return GraphResult{}, fmt.Errorf("GetNeighborhood: get branch %s: %w", branchID, err)
	}

	depth = clampDepth(depth)

	head, err := m.headFilesOf(ctx, branch)
	if err != nil {
		return GraphResult{}, fmt.Errorf("GetNeighborhood %s: head files: %w", entityID, err)
	}

	resolvedID, err := m.resolveEntityID(ctx, head, entityID)
	if err != nil {
		return GraphResult{}, fmt.Errorf("GetNeighborhood %s: resolve entity: %w", entityID, err)
	}

	allowed, err := m.nodesAtBranchHead(ctx, branch, &head)
	if err != nil {
		return GraphResult{}, fmt.Errorf("GetNeighborhood %s: scope: %w", entityID, err)
	}
	if !allowed[resolvedID] {
		return GraphResult{}, fmt.Errorf("GetNeighborhood %s: resolve entity: %w", entityID, ErrEntityNotFound)
	}

	order, edges, err := m.traverseNeighborhood(ctx, resolvedID, depth, allowed, head)
	if err != nil {
		return GraphResult{}, fmt.Errorf("GetNeighborhood %s: traverse: %w", entityID, err)
	}

	nodes, err := m.hydrateNodes(ctx, order)
	if err != nil {
		return GraphResult{}, fmt.Errorf("GetNeighborhood %s: hydrate: %w", entityID, err)
	}

	return buildGraphResult(nodes, edges, neighborhoodMaxNodes), nil
}

func (m *gitManager) traverseNeighborhood(ctx context.Context, startID string, depth int, allowed map[string]bool, head headFiles) ([]string, []GraphEdge, error) {
	visited := map[string]bool{startID: true}
	order := []string{startID}
	seenEdges := map[string]bool{}
	var edges []GraphEdge
	frontier := []string{startID}

	for level := 0; level < depth && len(frontier) > 0 && len(visited) < neighborhoodMaxNodes; level++ {
		rawEdges, err := m.neighborhoodEdges(ctx, frontier, head)
		if err != nil {
			return nil, nil, fmt.Errorf("traverseNeighborhood: level %d: %w", level, err)
		}
		var next []string
		for _, re := range rawEdges {
			key := re.Name + ":" + re.FromID + ":" + re.ToID
			if !seenEdges[key] {
				seenEdges[key] = true
				edges = append(edges, GraphEdge{ID: key, Name: re.Name, FromID: re.FromID, ToID: re.ToID})
			}
			for _, neighborID := range [2]string{re.FromID, re.ToID} {
				if neighborID == "" || !allowed[neighborID] || visited[neighborID] || len(visited) >= neighborhoodMaxNodes {
					continue
				}
				visited[neighborID] = true
				order = append(order, neighborID)
				next = append(next, neighborID)
			}
		}
		frontier = next
	}

	return order, edges, nil
}

func (m *gitManager) resolveEntityID(ctx context.Context, head headFiles, entityID string) (string, error) {
	if _, found, err := m.resolveNodeType(ctx, entityID); err != nil {
		return "", err
	} else if found {
		return entityID, nil
	}
	for _, b := range head.blobs {
		if b.Path == entityID {
			return b.ID, nil
		}
	}
	return "", ErrEntityNotFound
}

func clampDepth(d int) int {
	if d < 1 {
		return 1
	}
	if d > 3 {
		return 3
	}
	return d
}

func buildGraphResult(nodes []GraphNode, edges []GraphEdge, cap int) GraphResult {
	if len(nodes) > cap {
		nodes = nodes[:cap]
	}
	included := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		included[n.ID] = true
	}
	filtered := make([]GraphEdge, 0, len(edges))
	for _, e := range edges {
		if included[e.FromID] && included[e.ToID] {
			filtered = append(filtered, e)
		}
	}
	return GraphResult{Nodes: nodes, Edges: filtered}
}

func (m *gitManager) hydrateNodes(ctx context.Context, ids []string) ([]GraphNode, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	byID := make(map[string]GraphNode, len(ids))
	db := m.db.WithContext(ctx)

	var repos []models.Repository
	if err := db.Table(m.tables.Repositories).Where("id IN ? AND NOT deleted", ids).Find(&repos).Error; err != nil {
		return nil, err
	}
	for _, r := range repos {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Repository", Properties: map[string]any{
			"name": r.Name, "description": r.Description, "default_branch": r.DefaultBranch,
			"source_url": r.SourceURL, "created_at": r.CreatedAt, "updated_at": r.UpdatedAt,
		}}
	}

	var branches []models.Branch
	if err := db.Table(m.tables.Branches).Where("id IN ? AND NOT deleted", ids).Find(&branches).Error; err != nil {
		return nil, err
	}
	for _, r := range branches {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Branch", Properties: map[string]any{
			"name": r.Name, "is_default": r.IsDefault, "sha": r.SHA, "status": r.Status,
			"workflow_run_id": r.WorkflowRunID, "created_at": r.CreatedAt, "updated_at": r.UpdatedAt,
		}}
	}

	var mrs []models.MergeRequest
	if err := db.Table(m.tables.MergeRequests).Where("id IN ? AND NOT deleted", ids).Find(&mrs).Error; err != nil {
		return nil, err
	}
	for _, r := range mrs {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "MergeRequest", Properties: map[string]any{
			"title": r.Title, "status": r.Status, "merged_commit_sha": r.MergedCommitSHA,
			"created_at": r.CreatedAt, "updated_at": r.UpdatedAt,
		}}
	}

	var tags []models.Tag
	if err := db.Table(m.tables.Tags).Where("id IN ? AND NOT deleted", ids).Find(&tags).Error; err != nil {
		return nil, err
	}
	for _, r := range tags {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Tag", Properties: map[string]any{
			"name": r.Name, "sha": r.SHA, "message": r.Message, "created_at": r.CreatedAt,
		}}
	}

	commits, err := m.liveCommitsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range commits {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Commit", Properties: map[string]any{
			"sha": r.SHA, "message": r.Message, "author_name": r.AuthorName,
			"committed_at": r.CommittedAt, "created_at": r.CreatedAt,
		}}
	}

	trees, err := m.liveTreesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range trees {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Tree", Properties: map[string]any{
			"sha": r.SHA, "path": r.Path, "created_at": r.CreatedAt,
		}}
	}

	var blobs []models.Blob
	if err := db.Table(m.tables.Blobs).Where("id IN ? AND NOT deleted", ids).Find(&blobs).Error; err != nil {
		return nil, err
	}
	if err := m.fillBlobContents(blobs); err != nil {
		return nil, err
	}
	for _, r := range blobs {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Blob", Properties: blobProps(r)}
	}

	var keywords []models.Keyword
	if err := db.Table(m.tables.Keywords).Where("id IN ? AND NOT deleted", ids).Find(&keywords).Error; err != nil {
		return nil, err
	}
	for _, r := range keywords {
		byID[r.ID] = GraphNode{ID: r.ID, TypeID: "Keyword", Properties: map[string]any{
			"name": r.Name, "description": r.Description, "scope": r.Scope,
			"created_at": r.CreatedAt, "updated_at": r.UpdatedAt,
		}}
	}

	out := make([]GraphNode, 0, len(ids))
	for _, id := range ids {
		if n, ok := byID[id]; ok {
			out = append(out, n)
		}
	}
	return out, nil
}

func blobProps(r models.Blob) map[string]any {
	return map[string]any{
		"sha": r.SHA, "path": r.Path, "name": r.Name, "extension": r.Extension,
		"size": r.Size, "encoding": r.Encoding, "content": r.Content, "created_at": r.CreatedAt,
	}
}

func (m *gitManager) SearchByKeywords(ctx context.Context, req SearchByKeywordsRequest) (GraphResult, error) {
	branch, err := m.GetBranch(ctx, req.BranchID)
	if err != nil {
		if errors.Is(err, ErrBranchNotFound) {
			return GraphResult{}, ErrBranchNotFound
		}
		return GraphResult{}, fmt.Errorf("SearchByKeywords: get branch %s: %w", req.BranchID, err)
	}
	head, err := m.headFilesOf(ctx, branch)
	if err != nil {
		return GraphResult{}, fmt.Errorf("SearchByKeywords: %w", err)
	}
	onBranch := make(map[string]bool, len(head.shaByID))
	for _, id := range head.blobIDs() {
		onBranch[id] = true
	}

	if len(req.Keywords) == 0 {
		return GraphResult{Nodes: []GraphNode{}, Edges: []GraphEdge{}}, nil
	}

	mode := req.MatchMode
	if mode == "" {
		mode = KeywordMatchModeOR
	}

	taggedPerSet := make([]map[string]bool, len(req.Keywords))
	for i, kwID := range req.Keywords {
		set, err := m.taggedBlobsForKeyword(ctx, kwID, req.Cascade, head)
		if err != nil {
			return GraphResult{}, fmt.Errorf("SearchByKeywords: expand keyword %s: %w", kwID, err)
		}
		taggedPerSet[i] = intersectSets([]map[string]bool{set, onBranch})
	}

	var matchedIDs map[string]bool
	switch mode {
	case KeywordMatchModeAND:
		matchedIDs = intersectSets(taggedPerSet)
	default:
		matchedIDs = unionSets(taggedPerSet)
	}

	if len(matchedIDs) == 0 {
		return GraphResult{Nodes: []GraphNode{}, Edges: []GraphEdge{}}, nil
	}

	ids := make([]string, 0, len(matchedIDs))
	for id := range matchedIDs {
		ids = append(ids, id)
	}

	var rows []models.Blob
	if err := m.db.WithContext(ctx).Table(m.tables.Blobs).
		Where("id IN ? AND NOT deleted", ids).Find(&rows).Error; err != nil {
		return GraphResult{}, fmt.Errorf("SearchByKeywords: fetch blobs: %w", err)
	}
	if err := m.fillBlobContents(rows); err != nil {
		return GraphResult{}, fmt.Errorf("SearchByKeywords: read bytes: %w", err)
	}
	nodes := make([]GraphNode, len(rows))
	for i, r := range rows {
		nodes[i] = GraphNode{ID: r.ID, TypeID: "Blob", Properties: blobProps(r)}
	}

	edges, err := m.edgesBetweenBlobs(ctx, matchedIDs, head)
	if err != nil {
		return GraphResult{}, fmt.Errorf("SearchByKeywords: edges between results: %w", err)
	}

	return GraphResult{Nodes: nodes, Edges: edges}, nil
}

func (m *gitManager) taggedBlobsForKeyword(ctx context.Context, kwID string, cascade bool, head headFiles) (map[string]bool, error) {
	kwIDs := []string{kwID}
	if cascade {
		descendants, err := KeywordDescendantIDs(m.db.WithContext(ctx), m.tables, kwID)
		if err != nil {
			return nil, err
		}
		kwIDs = append(kwIDs, descendants...)
	}
	var blobIDs []string
	if err := m.db.WithContext(ctx).Table(m.tables.BlobKeywordTags).
		Where("keyword_id IN ?", kwIDs).Distinct().Pluck("blob_id", &blobIDs).Error; err != nil {
		return nil, err
	}
	return m.headBlobsSharingContent(ctx, head, blobIDs)
}

func (m *gitManager) edgesBetweenBlobs(ctx context.Context, ids map[string]bool, head headFiles) ([]GraphEdge, error) {
	if m.readsByWalking() {
		return m.headReferenceEdges(ctx, ids, nil, head)
	}
	idList := make([]string, 0, len(ids))
	for id := range ids {
		idList = append(idList, id)
	}
	var rows []models.BlobReference
	if err := m.db.WithContext(ctx).Table(m.tables.BlobReferences).
		Where("from_blob_id IN ? AND to_blob_id IN ?", idList, idList).Find(&rows).Error; err != nil {
		return nil, err
	}
	edges := make([]GraphEdge, len(rows))
	for i, r := range rows {
		edges[i] = GraphEdge{ID: r.Name + ":" + r.FromBlobID + ":" + r.ToBlobID, Name: r.Name, FromID: r.FromBlobID, ToID: r.ToBlobID}
	}
	return edges, nil
}

func unionSets(sets []map[string]bool) map[string]bool {
	result := make(map[string]bool)
	for _, s := range sets {
		for k := range s {
			result[k] = true
		}
	}
	return result
}

func intersectSets(sets []map[string]bool) map[string]bool {
	if len(sets) == 0 {
		return map[string]bool{}
	}
	smallest := sets[0]
	for _, s := range sets[1:] {
		if len(s) < len(smallest) {
			smallest = s
		}
	}
	result := make(map[string]bool, len(smallest))
	for k := range smallest {
		inAll := true
		for _, s := range sets {
			if !s[k] {
				inAll = false
				break
			}
		}
		if inAll {
			result[k] = true
		}
	}
	return result
}

type blobWithLayer struct {
	models.Blob
	MaxLayer int
}

func (m *gitManager) QueryGraph(ctx context.Context, req QueryGraphRequest) (GraphResult, error) {
	branch, err := m.GetBranch(ctx, req.BranchID)
	if err != nil {
		if errors.Is(err, ErrBranchNotFound) {
			return GraphResult{}, ErrBranchNotFound
		}
		return GraphResult{}, fmt.Errorf("QueryGraph: get branch: %w", err)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = queryGraphDefaultLimit
	}
	if m.headIndex != nil && branch.HeadCommitID != "" {
		result, answered, err := m.queryGraphFromHeadFiles(ctx, branch, req, limit)
		if err != nil {
			return GraphResult{}, fmt.Errorf("QueryGraph: %w", err)
		}
		if answered {
			return result, nil
		}
	}
	head, err := m.headFilesOf(ctx, branch)
	if err != nil {
		return GraphResult{}, fmt.Errorf("QueryGraph: %w", err)
	}
	reachable := head.blobIDs()
	if len(reachable) == 0 {
		return GraphResult{Nodes: []GraphNode{}, Edges: []GraphEdge{}}, nil
	}
	q := m.graphBlobQuery(ctx, req).Where("b.id IN ?", reachable)
	if condition, args := graphPathCondition("b.path", req); condition != "" {
		q = q.Where(condition, args...)
	}
	result, err := m.graphAnswer(ctx, q, req, limit, head)
	if err == nil && branch.IsDefault {
		m.ensureDefaultHeadFiles(ctx, branch.RepositoryID)
	}
	return result, err
}

func (m *gitManager) graphBlobQuery(ctx context.Context, req QueryGraphRequest) *gorm.DB {
	q := m.db.WithContext(ctx).Table(m.tables.Blobs + " AS b").
		Select(`b.*, COALESCE(MAX(CASE t.signal ` +
			`WHEN 'surface' THEN 1 WHEN 'index' THEN 2 WHEN 'structural' THEN 3 ` +
			`WHEN 'contributor' THEN 4 WHEN 'authority' THEN 5 ELSE 0 END), 0) AS max_layer`).
		Joins("LEFT JOIN " + m.tables.BlobKeywordTags + " AS t ON " + m.tagMatchesBlob("t")).
		Where("NOT b.deleted")
	if len(req.KeywordIDs) > 0 {
		q = q.Where("EXISTS (SELECT 1 FROM "+m.tables.BlobKeywordTags+" k WHERE "+m.tagMatchesBlob("k")+" AND k.keyword_id IN ?)", req.KeywordIDs)
	}
	if len(req.Signals) > 0 {
		q = q.Where("EXISTS (SELECT 1 FROM "+m.tables.BlobKeywordTags+" s WHERE "+m.tagMatchesBlob("s")+" AND s.signal IN ?)", req.Signals)
	}
	return q
}

func (m *gitManager) graphAnswer(ctx context.Context, q *gorm.DB, req QueryGraphRequest, limit int, head headFiles) (GraphResult, error) {
	var results []blobWithLayer
	if err := q.Group("b.id").Order("max_layer DESC, b.id").Limit(limit).Find(&results).Error; err != nil {
		return GraphResult{}, fmt.Errorf("QueryGraph: %w", err)
	}
	nodeIDs := make(map[string]bool, len(results))
	nodes := make([]GraphNode, len(results))
	for i := range results {
		if err := m.fillBlobContent(&results[i].Blob); err != nil {
			return GraphResult{}, fmt.Errorf("QueryGraph: read bytes: %w", err)
		}
	}
	for i, r := range results {
		nodeIDs[r.ID] = true
		nodes[i] = GraphNode{ID: r.ID, TypeID: "Blob", Properties: blobProps(r.Blob)}
		if head.shaByID != nil {
			head.shaByID[r.ID] = r.SHA
		}
	}
	edges, err := m.queryGraphEdges(ctx, nodeIDs, req.Relationships, head)
	if err != nil {
		return GraphResult{}, fmt.Errorf("QueryGraph: collect edges: %w", err)
	}
	return GraphResult{Nodes: nodes, Edges: edges}, nil
}

func (m *gitManager) queryGraphFromHeadFiles(ctx context.Context, branch models.Branch, req QueryGraphRequest, limit int) (GraphResult, bool, error) {
	files := `SELECT max(f.rowid) FROM head_file h JOIN ` + m.tables.Blobs + ` f
		ON f.sha = lower(hex(h.blob_sha)) AND f.path = h.path AND f.deleted = false
		WHERE h.branch_key = (SELECT hb.branch_key FROM head_file_branch hb
			WHERE hb.branch_id = ? AND hb.no_room = 0 AND hb.head_commit_id = ?)`
	args := []any{branch.ID, branch.HeadCommitID}
	if condition, pathArgs := graphPathCondition("h.path", req); condition != "" {
		files += " AND " + condition
		args = append(args, pathArgs...)
	}
	q := m.graphBlobQuery(ctx, req).Where("b.rowid IN ("+files+" GROUP BY h.path)", args...)
	head := headFiles{shaByID: map[string]string{}}
	result, err := m.graphAnswer(ctx, q, req, limit, head)
	if err != nil || len(result.Nodes) > 0 {
		return result, err == nil, err
	}
	_, fresh, err := m.freshHeadFilesOf(ctx, branch.ID)
	return result, fresh, err
}

func graphPathCondition(column string, req QueryGraphRequest) (string, []any) {
	var conditions []string
	var args []any
	if len(req.FileTypes) > 0 {
		var ors []string
		for _, ft := range req.FileTypes {
			ors = append(ors, column+" LIKE ? ESCAPE '\\'")
			args = append(args, "%"+escapeLike(ft))
		}
		conditions = append(conditions, "("+strings.Join(ors, " OR ")+")")
	}
	if len(req.Folders) > 0 {
		if condition, folderArgs := folderCondition(column, req.Folders); condition != "" {
			conditions = append(conditions, condition)
			args = append(args, folderArgs...)
		}
	}
	return strings.Join(conditions, " AND "), args
}

func folderCondition(column string, folders []string) (string, []any) {
	var kept []string
	for _, folder := range folders {
		folded := lowerASCII(folder)
		if folded == "" {
			return "", nil
		}
		kept = append(kept, folded)
	}
	slices.Sort(kept)
	var ors []string
	var args []any
	last := ""
	for i, prefix := range kept {
		if i > 0 && strings.HasPrefix(prefix, last) {
			continue
		}
		last = prefix
		if upper, bounded := prefixUpperBound(prefix); bounded {
			ors = append(ors, "(lower("+column+") >= ? AND lower("+column+") < ?)")
			args = append(args, prefix, upper)
			continue
		}
		ors = append(ors, "lower("+column+") >= ?")
		args = append(args, prefix)
	}
	return "(" + strings.Join(ors, " OR ") + ")", args
}

func lowerASCII(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + 'a' - 'A'
		}
	}
	return string(out)
}

func prefixUpperBound(prefix string) (string, bool) {
	bound := []byte(prefix)
	for len(bound) > 0 && bound[len(bound)-1] == 0xFF {
		bound = bound[:len(bound)-1]
	}
	if len(bound) == 0 {
		return "", false
	}
	bound[len(bound)-1]++
	return string(bound), true
}

func (m *gitManager) queryGraphEdges(ctx context.Context, nodeIDs map[string]bool, rel []string, head headFiles) ([]GraphEdge, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	if m.readsByWalking() {
		return m.headReferenceEdges(ctx, nodeIDs, rel, head)
	}
	ids := make([]string, 0, len(nodeIDs))
	for id := range nodeIDs {
		ids = append(ids, id)
	}
	q := m.db.WithContext(ctx).Table(m.tables.BlobReferences).
		Where("from_blob_id IN ? AND to_blob_id IN ?", ids, ids)
	if len(rel) > 0 {
		q = q.Where("(name IN ? OR descriptor IN ?)", rel, rel)
	}
	var rows []models.BlobReference
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	edges := make([]GraphEdge, len(rows))
	for i, r := range rows {
		edges[i] = GraphEdge{ID: r.Name + ":" + r.FromBlobID + ":" + r.ToBlobID, Name: r.Name, FromID: r.FromBlobID, ToID: r.ToBlobID}
	}
	return edges, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
