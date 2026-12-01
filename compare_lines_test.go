package mwanachamagit

import (
	"fmt"
	"strings"
	"testing"
)

func numberedLines(n int, change map[int]string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		line := fmt.Sprintf("line %d", i)
		if text, ok := change[i]; ok {
			line = text
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func TestUnifiedPatch_ChangesFarApartAreTwoHunksWithThreeLinesAround(t *testing.T) {
	before := numberedLines(20, nil)
	after := numberedLines(20, map[int]string{2: "two", 18: "eighteen"})
	got := unifiedPatch("f.txt", true, true, lineOpsOf(before, after))
	want := "--- a/f.txt\n+++ b/f.txt\n" +
		"@@ -1,5 +1,5 @@\n line 1\n-line 2\n+two\n line 3\n line 4\n line 5\n" +
		"@@ -15,6 +15,6 @@\n line 15\n line 16\n line 17\n-line 18\n+eighteen\n line 19\n line 20\n"
	if got != want {
		t.Fatalf("patch =\n%s\nwant\n%s", got, want)
	}
}

func TestUnifiedPatch_ChangesSixLinesApartShareOneHunk(t *testing.T) {
	before := numberedLines(12, nil)
	after := numberedLines(12, map[int]string{3: "three", 10: "ten"})
	got := unifiedPatch("f.txt", true, true, lineOpsOf(before, after))
	if strings.Count(got, "@@ -") != 1 || !strings.Contains(got, "@@ -1,12 +1,12 @@\n") {
		t.Fatalf("patch =\n%s\nwant one hunk over all twelve lines", got)
	}
}

func TestUnifiedPatch_ChangesSevenLinesApartAreTwoHunks(t *testing.T) {
	before := numberedLines(14, nil)
	after := numberedLines(14, map[int]string{3: "three", 11: "eleven"})
	if got := unifiedPatch("f.txt", true, true, lineOpsOf(before, after)); strings.Count(got, "@@ -") != 2 {
		t.Fatalf("patch =\n%s\nwant two hunks", got)
	}
}

func TestUnifiedPatch_AMissingNewlineAtTheEndIsMarked(t *testing.T) {
	got := unifiedPatch("f.txt", true, true, lineOpsOf("a\nb\n", "a\nb"))
	want := "--- a/f.txt\n+++ b/f.txt\n@@ -1,2 +1,2 @@\n a\n-b\n+b\n\\ No newline at end of file\n"
	if got != want {
		t.Fatalf("patch =\n%s\nwant\n%s", got, want)
	}
}

func TestUnifiedPatch_ADeletedFileGoesToNothing(t *testing.T) {
	got := unifiedPatch("gone.txt", true, false, lineOpsOf("only\n", ""))
	want := "--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-only\n"
	if got != want {
		t.Fatalf("patch =\n%s\nwant\n%s", got, want)
	}
}

func TestUnifiedPatch_TheSameTextHasNoPatch(t *testing.T) {
	if got := unifiedPatch("f.txt", true, true, lineOpsOf("a\n", "a\n")); got != "" {
		t.Fatalf("patch of unchanged text = %q, want none", got)
	}
}

func TestLineOps_CountsEveryAddedAndRemovedLine(t *testing.T) {
	added, removed := countLineOps(lineOpsOf("a\nb\nc\n", "a\nx\ny\nc\n"))
	if added != 2 || removed != 1 {
		t.Fatalf("added %d removed %d, want 2 and 1", added, removed)
	}
}

func TestLineOps_TooLargeAMiddleIsShownAsAllRemovedThenAllAdded(t *testing.T) {
	before := numberedLines(2001, map[int]string{1: "first"})
	after := numberedLines(2001, map[int]string{1: "FIRST", 2001: "LAST"})
	added, removed := countLineOps(lineOpsOf(before, after))
	if added != 2001 || removed != 2001 {
		t.Fatalf("added %d removed %d, want the whole middle replaced (2001 each)", added, removed)
	}
}
