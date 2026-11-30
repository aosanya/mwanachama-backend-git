package mwanachamagit

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func treeRowsManager(t *testing.T) *gitManager {
	t.Helper()
	rf, _, _ := newFeatureRepo(t)
	return transportManager(t, rf)
}

func sortedSample() []object.TreeEntry {
	entries := sampleEntries()
	sortInGitTreeOrder(entries)
	return entries
}

func TestTreeRows_OnlyARepositoryFolderStoresTreesAsEntries(t *testing.T) {
	if !treeRowsManager(t).treesAsEntries() {
		t.Errorf("a repository folder does not store trees as entries")
	}
	if newTestManager(t).treesAsEntries() {
		t.Errorf("the shared-database manager stores trees as entries")
	}
}

func TestTreeRows_ATreeStoredTwiceIsOneRowWithEntriesAndNoRawBytes(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	firstID, sha, err := m.storeTreeEntries(ctx, sortedSample())
	if err != nil {
		t.Fatalf("storeTreeEntries: %v", err)
	}
	secondID, again, err := m.storeTreeEntries(ctx, sortedSample())
	if err != nil || secondID != firstID || again != sha {
		t.Fatalf("second store = %s %s %v, want %s %s", secondID, again, err, firstID, sha)
	}
	rows, err := m.treeRowsBySHA(ctx, sha)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows of %s = %d, %v", sha, len(rows), err)
	}
	if rows[0].Data != "" || rows[0].Entries == "" || rows[0].Path != "" {
		t.Errorf("row = data %q entries %q path %q, want entries only", rows[0].Data, rows[0].Entries, rows[0].Path)
	}
	entries, err := m.loadTree(ctx, sha)
	if err != nil || len(entries) != 4 || entries[1].Name != "docs" || entries[1].Mode != filemode.Dir {
		t.Errorf("loadTree = %+v, %v", entries, err)
	}
}

func TestTreeRows_AnIrregularTreeKeepsItsRawBytes(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	raw := []byte("040000 docs\x00")
	raw = append(raw, sampleSubtree[:]...)
	_, sha, err := m.storeTree(ctx, raw)
	if err != nil {
		t.Fatalf("storeTree: %v", err)
	}
	rows, _ := m.treeRowsBySHA(ctx, sha)
	if len(rows) != 1 || rows[0].Data != base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("irregular tree row = %+v", rows)
	}
	stored, err := m.storedTreeBytes(ctx, sha)
	if err != nil || string(stored) != string(raw) {
		t.Errorf("storedTreeBytes = %q, %v", stored, err)
	}
}

func TestTreeRows_AChangedEntryOrChangedRawBytesAreRefused(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	_, sha, err := m.storeTreeEntries(ctx, sortedSample())
	if err != nil {
		t.Fatalf("storeTreeEntries: %v", err)
	}
	forged := sortedSample()
	forged[0].Hash = sampleSubtree
	forgedJSON, _ := treeEntriesJSON(forged)
	if err := m.db.Table(m.tables.Trees).Where("sha = ?", sha).Update("entries", forgedJSON).Error; err != nil {
		t.Fatalf("forge: %v", err)
	}
	if _, err := m.loadTree(ctx, sha); !errors.Is(err, ErrContentTampered) {
		t.Errorf("loadTree of forged entries = %v, want ErrContentTampered", err)
	}
	if _, err := m.storedTreeBytes(ctx, sha); !errors.Is(err, ErrContentTampered) {
		t.Errorf("storedTreeBytes of forged entries = %v, want ErrContentTampered", err)
	}
	if err := m.db.Table(m.tables.Trees).Where("sha = ?", sha).Update("data", base64.StdEncoding.EncodeToString([]byte("forged"))).Error; err != nil {
		t.Fatalf("forge data: %v", err)
	}
	if _, err := m.loadTree(ctx, sha); !errors.Is(err, ErrContentTampered) {
		t.Errorf("loadTree of forged data = %v, want ErrContentTampered", err)
	}
}

func TestTreeRows_AG136RowWithRawBytesAndAPathLoadsAndAStubIsFilledIn(t *testing.T) {
	m := treeRowsManager(t)
	ctx := context.Background()
	raw := encodedTreeEntries(sortedSample())
	sha := treeHashOf(raw).String()
	old := models.Tree{SHA: sha, Path: "lib", Entries: `[{"name":"x","mode":"0100644","sha":"` + sampleBlob.String() + `"}]`, Data: base64.StdEncoding.EncodeToString(raw), CreatedAt: models.NowRFC3339()}
	ensureID(&old)
	if err := m.db.Table(m.tables.Trees).Create(&old).Error; err != nil {
		t.Fatalf("create old row: %v", err)
	}
	entries, err := m.loadTree(ctx, sha)
	if err != nil || len(entries) != 4 {
		t.Fatalf("loadTree of a G136 row = %d entries, %v", len(entries), err)
	}
	id, _, err := m.storeTree(ctx, raw)
	if err != nil || id != old.ID {
		t.Errorf("storing a tree a G136 row holds = %s, %v, want the old row %s", id, err, old.ID)
	}

	stubEntries := []object.TreeEntry{{Name: "only.txt", Mode: filemode.Regular, Hash: sampleBlob}}
	stubSHA := treeHashOf(encodedTreeEntries(stubEntries)).String()
	stub := models.Tree{SHA: stubSHA, Path: "fetched", CreatedAt: models.NowRFC3339()}
	ensureID(&stub)
	if err := m.db.Table(m.tables.Trees).Create(&stub).Error; err != nil {
		t.Fatalf("create stub: %v", err)
	}
	if _, err := m.loadTree(ctx, stubSHA); !errors.Is(err, errTreeNotStored) {
		t.Errorf("loadTree of a stub = %v, want errTreeNotStored", err)
	}
	if id, _, err := m.storeTreeEntries(ctx, stubEntries); err != nil || id != stub.ID {
		t.Errorf("storing over a stub = %s, %v, want the stub row %s filled in", id, err, stub.ID)
	}
	if loaded, err := m.loadTree(ctx, stubSHA); err != nil || len(loaded) != 1 {
		t.Errorf("loadTree after filling the stub = %+v, %v", loaded, err)
	}
}
