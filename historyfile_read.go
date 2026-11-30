package mwanachamagit

import (
	"context"
	"sort"

	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type rowLookup struct {
	table      string
	keyCol     string
	extra      string
	selectCols []string
}

func (m *gitManager) historyDBs(ctx context.Context) ([]*gorm.DB, error) {
	if m.history == nil {
		return nil, nil
	}
	return m.history.databases(ctx, m.db)
}

func lookupRows[T any](ctx context.Context, m *gitManager, q rowLookup, keys []string, keyOf func(T) string) ([]T, error) {
	var found []T
	have := map[string]bool{}
	read := func(db *gorm.DB, wanted []string) error {
		for _, chunk := range chunked(wanted) {
			var rows []T
			tx := db.Table(q.table)
			if len(q.selectCols) > 0 {
				tx = tx.Select(q.selectCols)
			}
			where := q.keyCol + " IN ?"
			if q.extra != "" {
				where += " AND " + q.extra
			}
			if err := tx.Where(where, chunk).Find(&rows).Error; err != nil {
				return err
			}
			for _, r := range rows {
				found = append(found, r)
				have[keyOf(r)] = true
			}
		}
		return nil
	}
	if err := read(m.db.WithContext(ctx), keys); err != nil {
		return nil, err
	}
	missing := missingKeys(keys, have)
	if len(missing) == 0 || m.history == nil {
		return found, nil
	}
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return nil, err
	}
	for _, db := range dbs {
		if err := read(db, missing); err != nil {
			return nil, err
		}
		if missing = missingKeys(missing, have); len(missing) == 0 {
			break
		}
	}
	return found, nil
}

func missingKeys(keys []string, have map[string]bool) []string {
	var missing []string
	for _, k := range keys {
		if !have[k] {
			missing = append(missing, k)
		}
	}
	return missing
}

func commitKey(c models.Commit) string { return c.ID }
func commitSHA(c models.Commit) string { return c.SHA }
func treeKey(t models.Tree) string     { return t.ID }
func treeSHAKey(t models.Tree) string  { return t.SHA }

func (m *gitManager) commitsByID(ctx context.Context, ids []string) ([]models.Commit, error) {
	return lookupRows(ctx, m, rowLookup{table: m.tables.Commits, keyCol: "id"}, ids, commitKey)
}

func (m *gitManager) commitByID(ctx context.Context, id string) (models.Commit, error) {
	rows, err := m.commitsByID(ctx, []string{id})
	if err != nil {
		return models.Commit{}, err
	}
	if len(rows) == 0 {
		return models.Commit{}, gorm.ErrRecordNotFound
	}
	return rows[0], nil
}

func (m *gitManager) commitsBySHA(ctx context.Context, sha string) ([]models.Commit, error) {
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Commits, keyCol: "sha"}, []string{sha}, commitSHA)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, err
}

func (m *gitManager) commitBySHA(ctx context.Context, sha string) (models.Commit, error) {
	rows, err := m.commitsBySHA(ctx, sha)
	if err != nil {
		return models.Commit{}, err
	}
	if len(rows) == 0 {
		return models.Commit{}, gorm.ErrRecordNotFound
	}
	return rows[0], nil
}

func (m *gitManager) liveCommitsByID(ctx context.Context, ids []string) ([]models.Commit, error) {
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Commits, keyCol: "id", extra: "NOT deleted"}, ids, commitKey)
	return rows, err
}

func (m *gitManager) treesByID(ctx context.Context, ids []string) ([]models.Tree, error) {
	return lookupRows(ctx, m, rowLookup{table: m.tables.Trees, keyCol: "id"}, ids, treeKey)
}

func (m *gitManager) liveTreesByID(ctx context.Context, ids []string) ([]models.Tree, error) {
	return lookupRows(ctx, m, rowLookup{table: m.tables.Trees, keyCol: "id", extra: "NOT deleted"}, ids, treeKey)
}

func (m *gitManager) treesBySHA(ctx context.Context, sha string) ([]models.Tree, error) {
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Trees, keyCol: "sha", extra: "NOT deleted"}, []string{sha}, treeSHAKey)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, err
}

func (m *gitManager) treeIDsAndSHAs(ctx context.Context, ids []string) (map[string]string, error) {
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Trees, keyCol: "id", selectCols: []string{"id", "sha"}}, ids, treeKey)
	if err != nil {
		return nil, err
	}
	shas := make(map[string]string, len(rows))
	for _, r := range rows {
		shas[r.ID] = r.SHA
	}
	return shas, nil
}

func (m *gitManager) commitSHAsByID(ctx context.Context, ids []string) (map[string]string, error) {
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Commits, keyCol: "id", selectCols: []string{"id", "sha"}}, ids, commitKey)
	if err != nil {
		return nil, err
	}
	shas := make(map[string]string, len(rows))
	for _, r := range rows {
		shas[r.ID] = r.SHA
	}
	return shas, nil
}

func (m *gitManager) parentLinksOf(ctx context.Context, commitIDs []string) ([]models.CommitParent, error) {
	rows, err := lookupLinks(ctx, m, m.tables.CommitParents, "commit_id", commitIDs, func(r models.CommitParent) string { return r.CommitID })
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].CommitID != rows[j].CommitID {
			return rows[i].CommitID < rows[j].CommitID
		}
		return rows[i].ParentIndex < rows[j].ParentIndex
	})
	return rows, err
}

func (m *gitManager) subtreeLinksOf(ctx context.Context, treeIDs []string) ([]models.TreeSubtree, error) {
	return lookupLinks(ctx, m, m.tables.TreeSubtrees, "tree_id", treeIDs, func(r models.TreeSubtree) string { return r.TreeID })
}

func (m *gitManager) blobLinksOf(ctx context.Context, treeIDs []string) ([]models.TreeBlob, error) {
	return lookupLinks(ctx, m, m.tables.TreeBlobs, "tree_id", treeIDs, func(r models.TreeBlob) string { return r.TreeID })
}

func lookupLinks[T any](ctx context.Context, m *gitManager, table, keyCol string, keys []string, keyOf func(T) string) ([]T, error) {
	return lookupRows(ctx, m, rowLookup{table: table, keyCol: keyCol}, keys, keyOf)
}

func (m *gitManager) commitParentIDs(ctx context.Context, commitID string) ([]string, error) {
	links, err := m.parentLinksOf(ctx, []string{commitID})
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(links))
	for i, l := range links {
		ids[i] = l.ParentID
	}
	return ids, nil
}

func (m *gitManager) commitChainIDs(ctx context.Context, startCommitID string, limit int) ([]string, error) {
	history, err := m.ancestryOf(ctx, startCommitID)
	if err != nil {
		return nil, err
	}
	commits, err := m.datedCommitsByID(ctx, history.ids)
	if err != nil {
		return nil, err
	}
	return gitLogOrder(startCommitID, limit, commits, history.parentsOf), nil
}

func (m *gitManager) ancestorIDsByDepth(ctx context.Context, startCommitID string) ([]string, error) {
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return nil, err
	}
	if len(dbs) == 0 {
		return CommitChainIDs(m.db.WithContext(ctx), m.tables, startCommitID, 0)
	}
	history, err := m.walkedAncestry(ctx, startCommitID)
	return history.ids, err
}

type ancestry struct {
	ids       []string
	parentsOf map[string][]string
}

func (m *gitManager) ancestryOf(ctx context.Context, startCommitID string) (ancestry, error) {
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return ancestry{}, err
	}
	if len(dbs) > 0 {
		return m.walkedAncestry(ctx, startCommitID)
	}
	links, err := ancestorParentLinks(m.db.WithContext(ctx), m.tables, startCommitID)
	if err != nil {
		return ancestry{}, err
	}
	found := ancestry{ids: []string{startCommitID}, parentsOf: map[string][]string{}}
	seen := map[string]bool{startCommitID: true}
	for _, l := range links {
		found.parentsOf[l.CommitID] = append(found.parentsOf[l.CommitID], l.ParentID)
		if !seen[l.ParentID] {
			seen[l.ParentID] = true
			found.ids = append(found.ids, l.ParentID)
		}
	}
	return found, nil
}

func (m *gitManager) walkedAncestry(ctx context.Context, startCommitID string) (ancestry, error) {
	found := ancestry{parentsOf: map[string][]string{}}
	seen := map[string]bool{startCommitID: true}
	level := []string{startCommitID}
	for len(level) > 0 {
		found.ids = append(found.ids, level...)
		links, err := m.parentLinksOf(ctx, level)
		if err != nil {
			return ancestry{}, err
		}
		for _, l := range links {
			found.parentsOf[l.CommitID] = append(found.parentsOf[l.CommitID], l.ParentID)
		}
		var next []string
		for _, id := range level {
			for _, parent := range found.parentsOf[id] {
				if !seen[parent] {
					seen[parent] = true
					next = append(next, parent)
				}
			}
		}
		level = next
	}
	return found, nil
}

func (m *gitManager) datedCommitsByID(ctx context.Context, ids []string) (map[string]datedCommit, error) {
	columns := []string{"id", "sha", "committed_at", "author_at"}
	rows, err := lookupRows(ctx, m, rowLookup{table: m.tables.Commits, keyCol: "id", selectCols: columns}, ids, commitKey)
	if err != nil {
		return nil, err
	}
	commits := make(map[string]datedCommit, len(rows))
	for _, r := range rows {
		commits[r.ID] = datedCommitOf(r)
	}
	return commits, nil
}

func (m *gitManager) blobsAtCommit(ctx context.Context, commitID string) ([]models.Blob, error) {
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return nil, err
	}
	if len(dbs) == 0 {
		return BlobsAtCommit(m.db.WithContext(ctx), m.tables, commitID)
	}
	commit, err := m.commitByID(ctx, commitID)
	if err == gorm.ErrRecordNotFound || commit.TreeID == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	trees := map[string]bool{commit.TreeID: true}
	frontier := []string{commit.TreeID}
	var blobIDs []string
	seenBlob := map[string]bool{}
	for len(frontier) > 0 {
		blobLinks, err := m.blobLinksOf(ctx, frontier)
		if err != nil {
			return nil, err
		}
		for _, l := range blobLinks {
			if !seenBlob[l.BlobID] {
				seenBlob[l.BlobID] = true
				blobIDs = append(blobIDs, l.BlobID)
			}
		}
		subLinks, err := m.subtreeLinksOf(ctx, frontier)
		if err != nil {
			return nil, err
		}
		var next []string
		for _, l := range subLinks {
			if !trees[l.SubtreeID] {
				trees[l.SubtreeID] = true
				next = append(next, l.SubtreeID)
			}
		}
		frontier = next
	}
	var blobs []models.Blob
	for _, chunk := range chunked(blobIDs) {
		var rows []models.Blob
		if err := m.db.WithContext(ctx).Table(m.tables.Blobs).Where("id IN ? AND NOT deleted", chunk).Find(&rows).Error; err != nil {
			return nil, err
		}
		blobs = append(blobs, rows...)
	}
	return blobs, nil
}

func (m *gitManager) commitIDsOfRepository(ctx context.Context, repositoryID string) ([]string, error) {
	var ids []string
	if err := m.db.WithContext(ctx).Table(m.tables.Commits).Where("repository_id = ?", repositoryID).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return nil, err
	}
	for _, db := range dbs {
		var more []string
		if err := db.Table(m.tables.Commits).Where("repository_id = ?", repositoryID).Pluck("id", &more).Error; err != nil {
			return nil, err
		}
		ids = append(ids, more...)
	}
	return ids, nil
}

func (m *gitManager) subtreeIDsOf(ctx context.Context, treeIDs []string) ([]string, error) {
	links, err := m.subtreeLinksOf(ctx, treeIDs)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(links))
	for i, l := range links {
		ids[i] = l.SubtreeID
	}
	return ids, nil
}

func (m *gitManager) resolveNodeType(ctx context.Context, id string) (string, bool, error) {
	typeID, found, err := ResolveNodeType(m.db.WithContext(ctx), m.tables, id)
	if err != nil || found {
		return typeID, found, err
	}
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return "", false, err
	}
	for _, db := range dbs {
		for _, c := range []struct{ typeID, table string }{{"Commit", m.tables.Commits}, {"Tree", m.tables.Trees}} {
			var count int64
			if err := db.Table(c.table).Where("id = ? AND NOT deleted", id).Count(&count).Error; err != nil {
				return "", false, err
			}
			if count > 0 {
				return c.typeID, true, nil
			}
		}
	}
	return "", false, nil
}

func (m *gitManager) neighborhoodEdges(ctx context.Context, frontier []string, head headFiles) ([]RawEdge, error) {
	main, history := NeighborhoodEdges, historyNeighborhoodEdges
	if m.readsByWalking() {
		main, history = folderNeighborhoodEdges, folderHistoryNeighborhoodEdges
	}
	edges, err := main(m.db.WithContext(ctx), m.tables, frontier)
	if err != nil {
		return nil, err
	}
	dbs, err := m.historyDBs(ctx)
	if err != nil {
		return nil, err
	}
	for _, db := range dbs {
		more, err := history(db, m.tables, frontier)
		if err != nil {
			return nil, err
		}
		edges = append(edges, more...)
	}
	if !m.readsByWalking() {
		return edges, nil
	}
	contentEdges, err := m.headBlobEdges(ctx, frontier, head)
	if err != nil {
		return nil, err
	}
	return append(edges, contentEdges...), nil
}
