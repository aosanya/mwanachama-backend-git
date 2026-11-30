//go:build g142red

package mwanachamagit

import (
	"context"
	"testing"
)

var changedOnlyFiles = []featureFile{
	{Path: "top.txt", Content: "top\n"},
	{Path: "one/x.txt", Content: "one x\n"},
	{Path: "two/x.txt", Content: "two x\n"},
	{Path: "a/h.txt", Content: "a h\n"},
	{Path: "a/b/g.txt", Content: "a b g\n"},
	{Path: "a/b/c/f.txt", Content: "a b c f\n"},
}

func TestTreesChangedOnly_AWriteAddsTheTreesOnItsPathAndNoOthers(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, main.ID, changedOnlyFiles)

	steps := []struct {
		file featureFile
		want int64
	}{
		{featureFile{Path: "a/b/c/new.txt", Content: "new\n"}, 4},
		{featureFile{Path: "a/b/c/new.txt", Content: "new again\n"}, 4},
		{featureFile{Path: "a/b/c/d/e/deep.txt", Content: "deep\n"}, 6},
		{featureFile{Path: "root.txt", Content: "root\n"}, 1},
		{featureFile{Path: "one/y.txt", Content: "one y\n"}, 2},
	}
	for _, step := range steps {
		before := countRows(t, m, m.tables.Trees)
		writeFeatureFiles(t, rf, main.ID, []featureFile{step.file})
		if added := countRows(t, m, m.tables.Trees) - before; added != step.want {
			t.Errorf("writing %s added %d tree rows, want %d", step.file.Path, added, step.want)
		}
	}
}

func TestTreesChangedOnly_ADeleteAddsTheTreesOnItsPathAndNoOthers(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	writeFeatureFiles(t, rf, main.ID, changedOnlyFiles)

	before := countRows(t, m, m.tables.Trees)
	if _, err := rf.DeleteFile(context.Background(), DeleteFileRequest{BranchID: main.ID, Path: "a/b/c/f.txt"}); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if added := countRows(t, m, m.tables.Trees) - before; added != 3 {
		t.Errorf("deleting the only file of a/b/c added %d tree rows, want 3 (a/b, a, root)", added)
	}
}
