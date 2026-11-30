package mwanachamagit

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func fileRowsFixture(t *testing.T) (*RepoFile, *gitManager) {
	t.Helper()
	rf, _, _ := newFeatureRepo(t)
	m := transportManager(t, rf)
	if m.fileRows == nil {
		t.Fatalf("a repository folder opened with no numbered files for file rows")
	}
	return rf, m
}

func insertFileRowsForTest(t *testing.T, m *gitManager, count int) []models.Blob {
	t.Helper()
	rows := make([]models.Blob, 0, count)
	for i := 0; i < count; i++ {
		row := models.Blob{SHA: fmt.Sprintf("%040x", i+1), Path: fmt.Sprintf("rows/f%d.txt", i), Name: fmt.Sprintf("f%d.txt", i), Extension: "txt", Size: 3, CreatedAt: "2026-11-30T00:00:00Z"}
		ensureID(&row)
		if err := m.fileRows.insert(context.Background(), m.db, m.tables.Blobs, &row); err != nil {
			t.Fatalf("insert file row %d: %v", i, err)
		}
		rows = append(rows, row)
	}
	return rows
}

func fileRowsSegmentsOf(t *testing.T, m *gitManager) []fileRowsSegment {
	t.Helper()
	segments, err := m.fileRows.segments(context.Background(), m.db)
	if err != nil {
		t.Fatalf("read the segments of the file rows: %v", err)
	}
	return segments
}

func fileRowsIn(t *testing.T, m *gitManager, number int) []string {
	t.Helper()
	db := historyOpenRaw(t, fileRowsFilePath(m.fileRows.dir, number), objectstoreModeReadOnly)
	defer db.Close()
	rows, err := db.Query(fmt.Sprintf("SELECT path FROM %s ORDER BY path", m.tables.Blobs))
	if err != nil {
		t.Fatalf("read file rows of file %d: %v", number, err)
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatalf("scan: %v", err)
		}
		paths = append(paths, p)
	}
	return paths
}

func TestFileRows_ARepositoryFolderOpensWithNoNumberedFileAndAnEmptySegmentTable(t *testing.T) {
	rf, m := fileRowsFixture(t)

	if segments := fileRowsSegmentsOf(t, m); len(segments) != 0 {
		t.Errorf("segments of a new repository = %+v, want none", segments)
	}
	if names, _ := filepath.Glob(filepath.Join(filepath.Dir(rf.Path()), "files-*.db")); len(names) != 0 {
		t.Errorf("numbered files of a new repository = %v, want none", names)
	}
}

func TestFileRows_RowsGoToTheFirstNumberedFileUntilItReachesTheSealMark(t *testing.T) {
	_, m := fileRowsFixture(t)

	insertFileRowsForTest(t, m, 3)

	segments := fileRowsSegmentsOf(t, m)
	if len(segments) != 1 || segments[0].Number != 1 || segments[0].RowCount != 3 || segments[0].Sealed || segments[0].Bytes <= 0 {
		t.Fatalf("segments after three rows = %+v, want one open segment numbered 1 holding 3 rows", segments)
	}
	if got := fileRowsIn(t, m, 1); len(got) != 3 {
		t.Errorf("rows in the first numbered file = %v, want 3", got)
	}
	var inMain int64
	if err := m.db.Table(m.tables.Blobs).Where("path LIKE 'rows/%'").Count(&inMain).Error; err != nil || inMain != 0 {
		t.Errorf("rows in the main file = %d, %v; want 0", inMain, err)
	}
}

func TestFileRows_AFileThatReachesTheSealMarkIsSealedAndTheNextRowStartsANewFile(t *testing.T) {
	_, m := fileRowsFixture(t)
	m.fileRows.sealAtBytes = 1

	insertFileRowsForTest(t, m, 3)

	segments := fileRowsSegmentsOf(t, m)
	if len(segments) != 3 {
		t.Fatalf("segments with a seal mark of one byte = %+v, want one per row", segments)
	}
	for i, s := range segments {
		if s.Number != i+1 || s.RowCount != 1 || !s.Sealed {
			t.Errorf("segment %d = %+v, want number %d, 1 row, sealed", i, s, i+1)
		}
		if got := fileRowsIn(t, m, i+1); len(got) != 1 || got[0] != fmt.Sprintf("rows/f%d.txt", i) {
			t.Errorf("rows in file %d = %v", i+1, got)
		}
	}
}

func TestFileRows_ARowThatDoesNotFitSealsTheFileAndGoesToTheNext(t *testing.T) {
	_, m := fileRowsFixture(t)
	insertFileRowsForTest(t, m, 1)
	file := historyOpenRaw(t, fileRowsFilePath(m.fileRows.dir, 1), objectstoreModeReadOnly)
	var pages int64
	if err := file.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatalf("page count: %v", err)
	}
	_ = file.Close()
	handle, err := m.fileRows.open[1].DB()
	if err != nil {
		t.Fatalf("handle of the first file: %v", err)
	}
	if _, err := handle.Exec(fmt.Sprintf("PRAGMA max_page_count = %d", pages)); err != nil {
		t.Fatalf("cap the first file: %v", err)
	}

	big := models.Blob{SHA: fmt.Sprintf("%040x", 99), Path: "rows/" + strings.Repeat("x", 40000), Name: "big", CreatedAt: "2026-11-30T00:00:00Z"}
	ensureID(&big)
	if err := m.fileRows.insert(context.Background(), m.db, m.tables.Blobs, &big); err != nil {
		t.Fatalf("a row that does not fit in the first file answered %v, want it written to the second", err)
	}

	segments := fileRowsSegmentsOf(t, m)
	if len(segments) != 2 || !segments[0].Sealed || segments[0].RowCount != 1 || segments[1].RowCount != 1 {
		t.Errorf("segments = %+v, want the first sealed with 1 row and the second holding the big row", segments)
	}
}

func TestFileRows_EveryNumberedFileIsCappedLikeTheMainFile(t *testing.T) {
	_, m := fileRowsFixture(t)
	insertFileRowsForTest(t, m, 1)

	var maxPages int64
	if err := m.fileRows.open[1].Raw("PRAGMA max_page_count").Scan(&maxPages).Error; err != nil {
		t.Fatalf("max page count: %v", err)
	}

	if maxPages != repoFileMaxPages {
		t.Errorf("max page count of a numbered file = %d, want %d", maxPages, repoFileMaxPages)
	}
}
