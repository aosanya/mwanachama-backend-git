package mwanachamagit

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
)

const (
	objectTextTestMebibyte       = 1 << 20
	objectTextTestMillionBytes   = 1000000
	objectTextTestFileCap        = 40000000
	objectTextTestVocabulary     = 4000
	objectTextTestFillObjects    = 40
	objectTextTestMostInFirst    = 30
	objectTextTestFullLimit      = 520 * repoFilePageBytes
	objectTextTestSmallBinary    = objectTextTestMillionBytes
	objectTextTestMatchTemplate  = "SELECT o.sha FROM %[1]s.object_fts JOIN %[1]s.object o ON o.id = object_fts.rowid WHERE object_fts MATCH ?"
	objectTextTestMarkdown       = "# Release notes\n\nThe harvest committee approved the borehole budget.\n"
	objectTextTestRareWord       = "borehole"
	objectTextTestPhrase         = `"harvest committee approved"`
	objectTextTestScatteredWords = "approved committee harvest"
)

var objectTextTestWords = buildObjectTextTestWords()

func buildObjectTextTestWords() []string {
	generator := rand.New(rand.NewSource(7))
	words := make([]string, objectTextTestVocabulary)
	for i := range words {
		letters := make([]byte, 3+generator.Intn(7))
		for j := range letters {
			letters[j] = byte('a' + generator.Intn(26))
		}
		words[i] = string(letters)
	}
	return words
}

func objectTextTestObject(seed int64, size int, marker string) objectstoreTestObject {
	generator := rand.New(rand.NewSource(seed))
	var text strings.Builder
	text.Grow(size + 64)
	text.WriteString(marker)
	text.WriteString(" ")
	for text.Len() < size-32 {
		text.WriteString(objectTextTestWords[generator.Intn(len(objectTextTestWords))])
		text.WriteString(" ")
	}
	raw := []byte(text.String())
	for len(raw) < size {
		raw = append(raw, '\n')
	}
	return objectTextTestRaw(raw[:size])
}

func objectTextTestSHA(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func objectTextTestRaw(data []byte) objectstoreTestObject {
	return objectstoreTestObject{sha: objectTextTestSHA(data), data: data}
}

func objectTextTestMatching(t *testing.T, store *ObjectStore, match string) []string {
	t.Helper()
	segments := objectstoreTestSegments(t, store)
	selects := make([]string, 0, len(segments))
	args := make([]any, 0, len(segments))
	for i := range segments {
		selects = append(selects, fmt.Sprintf(objectTextTestMatchTemplate, fmt.Sprintf("o%d", i+1)))
		args = append(args, match)
	}
	var found []string
	err := store.QueryAll(strings.Join(selects, " UNION ALL "), args, func(rows *sql.Rows) error {
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			found = append(found, hex.EncodeToString(raw))
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("search %q in the full-text tables: %v", match, err)
	}
	sort.Strings(found)
	return found
}

func objectTextTestExpectOnly(t *testing.T, got []string, want ...string) {
	t.Helper()
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("search found %v, want %v", got, want)
	}
}

func TestObjectText_AWordAndAPhraseFindAMarkdownFile(t *testing.T) {
	store := openObjectstoreTestStore(t, newObjectstoreTestDir(t))
	markdown := objectTextTestRaw([]byte(objectTextTestMarkdown))
	other := objectTextTestRaw([]byte("Unrelated notes about the school roof.\n"))
	putObjectstoreTestObject(t, store, markdown)
	putObjectstoreTestObject(t, store, other)

	objectTextTestExpectOnly(t, objectTextTestMatching(t, store, objectTextTestRareWord), markdown.sha)
	objectTextTestExpectOnly(t, objectTextTestMatching(t, store, objectTextTestPhrase), markdown.sha)
	objectTextTestExpectOnly(t, objectTextTestMatching(t, store, `"committee harvest approved"`))
	objectTextTestExpectOnly(t, objectTextTestMatching(t, store, objectTextTestScatteredWords), markdown.sha)
}

func TestObjectText_BinaryAndOverLimitTextAreStoredAndNotIndexed(t *testing.T) {
	store := openObjectstoreTestStore(t, newObjectstoreTestDir(t))
	pngLike := objectTextTestRaw(append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR "+objectTextTestRareWord+" "), make([]byte, 64)...))
	twoMebibytes := objectTextTestObject(1, 2*objectTextTestMebibyte, objectTextTestRareWord)
	justOver := objectTextTestObject(2, objectTextTestMebibyte+1, objectTextTestRareWord)
	notUTF8 := objectTextTestRaw([]byte(objectTextTestRareWord + " \xff\xfe broken"))
	exactlyAtLimit := objectTextTestObject(3, objectTextTestMebibyte, objectTextTestRareWord)
	markdown := objectTextTestRaw([]byte(objectTextTestMarkdown))
	for _, object := range []objectstoreTestObject{pngLike, twoMebibytes, justOver, notUTF8, exactlyAtLimit, markdown} {
		putObjectstoreTestObject(t, store, object)
	}

	objectTextTestExpectOnly(t, objectTextTestMatching(t, store, objectTextTestRareWord), exactlyAtLimit.sha, markdown.sha)

	for _, object := range []objectstoreTestObject{pngLike, twoMebibytes, justOver, notUTF8} {
		stored, err := store.Get(object.sha)
		if err != nil || stored.Size != int64(len(object.data)) {
			t.Fatalf("object %s must still be stored: %v", object.sha, err)
		}
	}
}

func TestObjectText_FilesFilledWithTextStayUnderTheCapAndTheNextFileStarts(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	markers := make([]string, 0, objectTextTestFillObjects)
	shaByMarker := map[string]string{}
	for seed := int64(1); seed <= objectTextTestFillObjects; seed++ {
		marker := fmt.Sprintf("marker%d", seed)
		object := objectTextTestObject(seed, objectTextTestMillionBytes, marker)
		putObjectstoreTestObject(t, store, object)
		markers = append(markers, marker)
		shaByMarker[marker] = object.sha
	}

	segments := objectstoreTestSegments(t, store)
	if len(segments) < 2 || !segments[0].Sealed {
		t.Fatalf("the first file must be sealed and a second must start, got %+v", segments)
	}
	if segments[0].ObjectCount > objectTextTestMostInFirst {
		t.Fatalf("text with its index is about 1.3 times its size, so a file holds at most %d of these, the first holds %d", objectTextTestMostInFirst, segments[0].ObjectCount)
	}
	for _, segment := range segments {
		size, err := statObjectstoreTestFile(ObjectsFilePath(dir, segment.Number))
		if err != nil || size > objectTextTestFileCap {
			t.Fatalf("objects file %d is %d bytes (%v), the cap is %d", segment.Number, size, err, objectTextTestFileCap)
		}
	}
	for _, marker := range markers {
		objectTextTestExpectOnly(t, objectTextTestMatching(t, store, marker), shaByMarker[marker])
	}
}

func TestObjectText_AFullAnswerWhileIndexingSealsTheFileAndRetriesInTheNext(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectTextTestFullLimit), withObjectFootprint(noFootprint))
	binary := newObjectstoreTestObject(1, objectTextTestSmallBinary)
	binary.data[0] = 0
	binary.sha = objectTextTestSHA(binary.data)
	text := objectTextTestObject(2, objectTextTestMillionBytes, "latecomer")
	putObjectstoreTestObject(t, store, binary)
	putObjectstoreTestObject(t, store, text)

	segments := objectstoreTestSegments(t, store)
	if len(segments) != 2 || !segments[0].Sealed || segments[0].ObjectCount != 1 || segments[1].ObjectCount != 1 {
		t.Fatalf("the text did not fit with its index, so the first file must hold only the binary and the text must sit alone in the second, got %+v", segments)
	}
	objectTextTestExpectOnly(t, objectTextTestMatching(t, store, "latecomer"), text.sha)
}
