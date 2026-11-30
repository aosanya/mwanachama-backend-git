package mwanachamagit

import (
	"bytes"
	"errors"
	"testing"
)

const objectstoreTestObjectsBeyondTwoFiles = 80

func TestObjectStore_ObjectsPastOneFileStartTheSecondFile(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	for seed := int64(0); seed < objectstoreTestObjectsBeyondTwoFiles; seed++ {
		putObjectstoreTestObject(t, store, newObjectstoreTestObject(seed, objectstoreTestObjectBytes))
	}
	segments := objectstoreTestSegments(t, store)
	if len(segments) < 3 {
		t.Fatalf("want at least 3 objects files for %d MB of objects, got %d", objectstoreTestObjectsBeyondTwoFiles, len(segments))
	}
	for _, segment := range segments {
		if !objectstoreTestFileExists(ObjectsFilePath(dir, segment.Number)) {
			t.Fatalf("segment %d has no file", segment.Number)
		}
	}
}

func TestObjectStore_EveryObjectsFileStaysWithinTheCap(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	for seed := int64(0); seed < objectstoreTestObjectsBeyondTwoFiles; seed++ {
		putObjectstoreTestObject(t, store, newObjectstoreTestObject(seed, objectstoreTestObjectBytes))
	}
	for _, segment := range objectstoreTestSegments(t, store) {
		info, err := statObjectstoreTestFile(ObjectsFilePath(dir, segment.Number))
		if err != nil {
			t.Fatalf("stat segment %d: %v", segment.Number, err)
		}
		if info > repoFileMaxBytes {
			t.Fatalf("segment %d is %d bytes, cap is %d", segment.Number, info, repoFileMaxBytes)
		}
		if segment.Bytes > repoFileMaxBytes {
			t.Fatalf("segment %d records %d bytes, cap is %d", segment.Number, segment.Bytes, repoFileMaxBytes)
		}
	}
}

func TestObjectStore_AFullFileKeepsTheSameChecksum(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	var firstFile string
	for seed := int64(0); seed < objectstoreTestObjectsBeyondTwoFiles; seed++ {
		putObjectstoreTestObject(t, store, newObjectstoreTestObject(seed, objectstoreTestObjectBytes))
		segments := objectstoreTestSegments(t, store)
		if len(segments) == 2 && firstFile == "" {
			firstFile = objectstoreTestChecksum(t, ObjectsFilePath(dir, 1))
			if !segments[0].Sealed {
				t.Fatal("first file must be sealed once the second starts")
			}
		}
	}
	if firstFile == "" {
		t.Fatal("the second file never started")
	}
	if got := objectstoreTestChecksum(t, ObjectsFilePath(dir, 1)); got != firstFile {
		t.Fatalf("sealed file changed: was %s, now %s", firstFile, got)
	}
	putObjectstoreTestObject(t, store, newObjectstoreTestObject(0, objectstoreTestObjectBytes))
	if got := objectstoreTestChecksum(t, ObjectsFilePath(dir, 1)); got != firstFile {
		t.Fatalf("sealed file changed after a repeated put: was %s, now %s", firstFile, got)
	}
}

func TestObjectStore_AnObjectThatFitsOnlyANewFileSealsTheActiveOne(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestRolloverLimit))
	first := newObjectstoreTestObject(1, objectstoreTestObjectBytes)
	second := newObjectstoreTestObject(2, objectstoreTestObjectBytes)
	small := newObjectstoreTestObject(3, objectstoreTestSmallBytes)
	putObjectstoreTestObject(t, store, first)
	putObjectstoreTestObject(t, store, second)
	putObjectstoreTestObject(t, store, small)
	segments := objectstoreTestSegments(t, store)
	if len(segments) != 1 || segments[0].ObjectCount != 3 || segments[0].Sealed {
		t.Fatalf("want one filling file holding 3 objects, got %+v", segments)
	}

	big := newObjectstoreTestObject(4, objectstoreTestObjectBytes)
	putObjectstoreTestObject(t, store, big)
	segments = objectstoreTestSegments(t, store)
	if len(segments) != 2 {
		t.Fatalf("want 2 files after the object that does not fit, got %+v", segments)
	}
	if !segments[0].Sealed || segments[0].ObjectCount != 3 {
		t.Fatalf("first file must be sealed with 3 objects, got %+v", segments[0])
	}
	if segments[1].Sealed || segments[1].ObjectCount != 1 {
		t.Fatalf("second file must be filling with 1 object, got %+v", segments[1])
	}

	tiny := newObjectstoreTestObject(5, objectstoreTestTinyBytes)
	putObjectstoreTestObject(t, store, tiny)
	segments = objectstoreTestSegments(t, store)
	if segments[0].ObjectCount != 3 || segments[1].ObjectCount != 2 {
		t.Fatalf("a sealed file is never written again even with room left, got %+v", segments)
	}
}

func TestObjectStore_PutOfAStoredShaWritesNothing(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestOneObjectFile))
	first := newObjectstoreTestObject(1, objectstoreTestObjectBytes)
	second := newObjectstoreTestObject(2, objectstoreTestObjectBytes)
	putObjectstoreTestObject(t, store, first)
	putObjectstoreTestObject(t, store, second)
	if segments := objectstoreTestSegments(t, store); len(segments) != 2 {
		t.Fatalf("want 2 files, got %+v", segments)
	}
	before := objectstoreTestChecksum(t, ObjectsFilePath(dir, 2))
	putObjectstoreTestObject(t, store, second)
	putObjectstoreTestObject(t, store, first)
	segments := objectstoreTestSegments(t, store)
	if len(segments) != 2 || segments[0].ObjectCount != 1 || segments[1].ObjectCount != 1 {
		t.Fatalf("a stored sha must not be written again, got %+v", segments)
	}
	if after := objectstoreTestChecksum(t, ObjectsFilePath(dir, 2)); after != before {
		t.Fatal("the filling file changed on a repeated put")
	}
}

func TestObjectStore_GetReturnsTheBytesAsPutFromAnyFile(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestOneObjectFile))
	objects := []objectstoreTestObject{
		newObjectstoreTestObject(1, objectstoreTestObjectBytes),
		newObjectstoreTestObject(2, objectstoreTestObjectBytes),
		newObjectstoreTestObject(3, objectstoreTestObjectBytes),
	}
	for _, object := range objects {
		putObjectstoreTestObject(t, store, object)
	}
	for _, object := range objects {
		got, err := store.Get(object.sha)
		if err != nil {
			t.Fatalf("get %s: %v", object.sha, err)
		}
		if got.Kind != objectstoreTestBlobKind || got.Size != int64(len(object.data)) || !bytes.Equal(got.Data, object.data) {
			t.Fatalf("object %s came back changed: kind %q size %d", object.sha, got.Kind, got.Size)
		}
	}
	if _, err := store.Get(newObjectstoreTestObject(99, objectstoreTestTinyBytes).sha); err == nil {
		t.Fatal("an unknown sha must be reported")
	}
}

func TestObjectStore_BytesAreStoredUncompressed(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	zeros := objectstoreTestObject{
		sha:  newObjectstoreTestObject(7, objectstoreTestTinyBytes).sha,
		data: make([]byte, objectstoreTestObjectBytes),
	}
	putObjectstoreTestObject(t, store, zeros)
	size, err := statObjectstoreTestFile(ObjectsFilePath(dir, 1))
	if err != nil {
		t.Fatal(err)
	}
	if size < int64(len(zeros.data)) {
		t.Fatalf("1 MB of zeros took only %d bytes: it was compressed", size)
	}
}

func TestObjectStore_AnObjectLargerThanAnEmptyFileIsRefused(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir, withObjectFileLimit(objectstoreTestOneObjectFile))
	tooBig := newObjectstoreTestObject(8, 2*objectstoreTestObjectBytes)
	err := store.Put(tooBig.sha, objectstoreTestBlobKind, tooBig.data)
	if !errors.Is(err, ErrObjectTooLarge) {
		t.Fatalf("want ErrObjectTooLarge, got %v", err)
	}
}
