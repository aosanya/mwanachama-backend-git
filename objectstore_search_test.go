package mwanachamagit

import (
	"fmt"
	"strings"
	"testing"
)

const (
	objectSearchTestFiles          = 12
	objectSearchTestTextBytes      = 100 << 10
	objectSearchTestOneTextFile    = 50 * repoFilePageBytes
	objectSearchTestRareWord       = "rareword"
	objectSearchTestCommonWord     = "commonword"
	objectSearchTestRareRepeats    = 5
	objectSearchTestEverything     = 100
	objectSearchTestTopFive        = 5
	objectSearchTestRareQuery      = objectSearchTestRareWord
	objectSearchTestCommonQuery    = objectSearchTestCommonWord
	objectSearchTestEitherQuery    = objectSearchTestRareWord + " OR " + objectSearchTestCommonWord
	objectSearchTestFirstRareFile  = 2
	objectSearchTestSecondRareFile = 11
)

type objectSearchFixture struct {
	store    *ObjectStore
	shaOfSeg map[int]string
}

func objectSearchTestCommonRepeats(file int) int {
	if file == objectSearchTestFirstRareFile || file == objectSearchTestSecondRareFile {
		return 1
	}
	return file
}

func objectSearchTestText(file int) objectstoreTestObject {
	var lead strings.Builder
	for i := 0; i < objectSearchTestCommonRepeats(file); i++ {
		lead.WriteString(objectSearchTestCommonWord + " ")
	}
	if file == objectSearchTestFirstRareFile || file == objectSearchTestSecondRareFile {
		lead.WriteString(strings.Repeat(objectSearchTestRareWord+" ", objectSearchTestRareRepeats))
	}
	return objectTextTestObject(int64(file), objectSearchTestTextBytes, strings.TrimSpace(lead.String()))
}

func newObjectSearchFixture(t *testing.T) objectSearchFixture {
	t.Helper()
	store := openObjectstoreTestStore(t, newObjectstoreTestDir(t), withObjectFileLimit(objectSearchTestOneTextFile))
	fixture := objectSearchFixture{store: store, shaOfSeg: map[int]string{}}
	for file := 1; file <= objectSearchTestFiles; file++ {
		object := objectSearchTestText(file)
		putObjectstoreTestObject(t, store, object)
		fixture.shaOfSeg[file] = object.sha
	}
	if segments := objectstoreTestSegments(t, store); len(segments) != objectSearchTestFiles {
		t.Fatalf("want %d objects files with one text each, got %d", objectSearchTestFiles, len(segments))
	}
	return fixture
}

func (f objectSearchFixture) search(t *testing.T, match string, limit int) []TextHit {
	t.Helper()
	hits, err := f.store.SearchText(match, limit)
	if err != nil {
		t.Fatalf("SearchText %q: %v", match, err)
	}
	return hits
}

func segmentsOfHits(hits []TextHit) []int {
	out := make([]int, 0, len(hits))
	for _, hit := range hits {
		out = append(out, hit.Segment)
	}
	return out
}

func TestObjectSearch_ARareWordInTwoFilesOfTwelveFindsBothHits(t *testing.T) {
	f := newObjectSearchFixture(t)
	hits := f.search(t, objectSearchTestRareQuery, objectSearchTestEverything)
	if got := fmt.Sprint(segmentsOfHits(hits)); got != "[2 11]" {
		t.Fatalf("the rare word is in files 2 and 11, the hits came from %s", got)
	}
	for _, hit := range hits {
		if hit.SHA != f.shaOfSeg[hit.Segment] || hit.Score <= 0 || !strings.Contains(hit.Snippet, objectSearchTestRareWord) {
			t.Fatalf("hit %+v does not carry the sha, a positive score and a snippet with the word", hit)
		}
	}
}

func TestObjectSearch_ACommonWordInEveryFileAppearsOncePerFileAcrossBothBatches(t *testing.T) {
	f := newObjectSearchFixture(t)
	hits := f.search(t, objectSearchTestCommonQuery, objectSearchTestEverything)
	seen := map[int]int{}
	for _, hit := range hits {
		seen[hit.Segment]++
	}
	if len(hits) != objectSearchTestFiles || len(seen) != objectSearchTestFiles {
		t.Fatalf("want one hit from each of %d files, got %d hits from %d files: %v", objectSearchTestFiles, len(hits), len(seen), segmentsOfHits(hits))
	}
}

func TestObjectSearch_TheBestHitsOfBothBatchesAreMergedByScoreWithTheRareFilesFirst(t *testing.T) {
	f := newObjectSearchFixture(t)
	hits := f.search(t, objectSearchTestEitherQuery, objectSearchTestTopFive)
	if got := fmt.Sprint(segmentsOfHits(hits)); got != "[2 11 12 10 9]" {
		t.Fatalf("want the two rare files, then the common word's best three from both batches (12, 10, 9), got %s", got)
	}
	for i := 1; i < len(hits); i++ {
		if hits[i].Score > hits[i-1].Score {
			t.Fatalf("hits are not in descending score order: %+v", hits)
		}
	}
}

func TestObjectSearch_ALimitOfOneReturnsTheBestHitOfAllFiles(t *testing.T) {
	f := newObjectSearchFixture(t)
	hits := f.search(t, objectSearchTestCommonQuery, 1)
	if len(hits) != 1 || hits[0].Segment != objectSearchTestFiles {
		t.Fatalf("want the file with the most repeats (12) alone, got %+v", hits)
	}
}
