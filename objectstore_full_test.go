package mwanachamagit

import (
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"testing"
)

const (
	objectstoreTestManyObjects     = 2600
	objectstoreTestManyObjectBytes = 64
	objectstoreTestBloomSample     = 20000
	objectstoreTestBloomFalseRate  = 0.03
)

func noFootprint(size int) int64 { return 0 }

func objectstoreTestShaOf(n int) []byte {
	var seed [8]byte
	binary.BigEndian.PutUint64(seed[:], uint64(n))
	sum := sha1.Sum(seed[:])
	return sum[:]
}

func TestObjectStore_SQLiteRefusingAWriteSealsTheFileAndWritesToTheNext(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestOneObjectFile), withObjectFootprint(noFootprint))
	first := newObjectstoreTestObject(1, objectstoreTestObjectBytes)
	second := newObjectstoreTestObject(2, objectstoreTestObjectBytes)
	putObjectstoreTestObject(t, store, first)
	putObjectstoreTestObject(t, store, second)

	segments := objectstoreTestSegments(t, store)
	if len(segments) != 2 || !segments[0].Sealed || segments[0].ObjectCount != 1 || segments[1].ObjectCount != 1 {
		t.Fatalf("a full answer from SQLite must seal the file and move on, got %+v", segments)
	}
	for _, object := range []objectstoreTestObject{first, second} {
		if _, err := store.Get(object.sha); err != nil {
			t.Fatalf("get %s: %v", object.sha, err)
		}
	}
}

func TestObjectStore_BloomFilterGrowsAndNeverLosesAnObject(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	shas := make([]string, 0, objectstoreTestManyObjects)
	for n := 0; n < objectstoreTestManyObjects; n++ {
		sha := hex.EncodeToString(objectstoreTestShaOf(n))
		if err := store.Put(sha, objectstoreTestBlobKind, make([]byte, objectstoreTestManyObjectBytes)); err != nil {
			t.Fatalf("put %d: %v", n, err)
		}
		shas = append(shas, sha)
	}
	reopened := openObjectstoreTestStore(t, dir)
	for n, sha := range shas {
		if _, err := reopened.Get(sha); err != nil {
			t.Fatalf("object %d lost after reopening: %v", n, err)
		}
	}
	segments := objectstoreTestSegments(t, reopened)
	if len(segments) != 1 || segments[0].ObjectCount != objectstoreTestManyObjects {
		t.Fatalf("want one file with %d objects, got %+v", objectstoreTestManyObjects, segments)
	}
}

func TestObjectBloom_AnswersMaybeForEveryAddedShaAndRarelyForOthers(t *testing.T) {
	filter := newObjectBloom(objectstoreTestBloomSample)
	for n := 0; n < objectstoreTestBloomSample; n++ {
		filter.add(objectstoreTestShaOf(n))
	}
	for n := 0; n < objectstoreTestBloomSample; n++ {
		if !filter.maybe(objectstoreTestShaOf(n)) {
			t.Fatalf("added sha %d answered no", n)
		}
	}
	falsePositives := 0
	for n := objectstoreTestBloomSample; n < 2*objectstoreTestBloomSample; n++ {
		if filter.maybe(objectstoreTestShaOf(n)) {
			falsePositives++
		}
	}
	rate := float64(falsePositives) / objectstoreTestBloomSample
	if rate > objectstoreTestBloomFalseRate {
		t.Fatal(fmt.Sprintf("false positive rate %.4f is above %.2f", rate, objectstoreTestBloomFalseRate))
	}
}

func TestObjectBloom_SizeIsAboutTenBitsAnObject(t *testing.T) {
	filter := newObjectBloom(objectstoreTestBloomSample)
	if want := objectstoreTestBloomSample * bloomBitsPerObject / 8; len(filter.bits) != want {
		t.Fatalf("want %d bytes for %d objects, got %d", want, objectstoreTestBloomSample, len(filter.bits))
	}
}
