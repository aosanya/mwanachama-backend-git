package mwanachamagit

import "testing"

func TestObjectStore_TwoHandlesOnOneFolderSeeEachOthersObjects(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	first := openObjectstoreTestStore(t, dir)
	second := openObjectstoreTestStore(t, dir)
	fromFirst := newObjectstoreTestObject(1, objectstoreTestTinyBytes)
	fromSecond := newObjectstoreTestObject(2, objectstoreTestTinyBytes)

	putObjectstoreTestObject(t, first, fromFirst)
	putObjectstoreTestObject(t, second, fromSecond)

	for _, store := range []*ObjectStore{first, second} {
		for _, object := range []objectstoreTestObject{fromFirst, fromSecond} {
			got, err := store.Get(object.sha)
			if err != nil || string(got.Data) != string(object.data) {
				t.Errorf("a handle cannot read %s: %v", object.sha, err)
			}
		}
	}
	reopened := openObjectstoreTestStore(t, dir)
	for _, object := range []objectstoreTestObject{fromFirst, fromSecond} {
		if _, err := reopened.Get(object.sha); err != nil {
			t.Errorf("a store opened afterwards lost %s: %v", object.sha, err)
		}
	}
	if segments := objectstoreTestSegments(t, reopened); len(segments) != 1 || segments[0].ObjectCount != 2 {
		t.Errorf("segments = %+v, want one holding 2 objects", segments)
	}
}

func TestObjectStore_SizeAnswersWithoutTheBytes(t *testing.T) {
	dir := newObjectstoreTestDir(t)
	store := openObjectstoreTestStore(t, dir)
	object := newObjectstoreTestObject(3, objectstoreTestTinyBytes)
	putObjectstoreTestObject(t, store, object)

	size, err := store.Size(object.sha)
	if err != nil || size != int64(len(object.data)) {
		t.Errorf("Size = %d, %v, want %d", size, err, len(object.data))
	}
	if _, err := store.Size(newObjectstoreTestObject(4, 10).sha); err == nil {
		t.Errorf("Size of an object that is not stored answered without an error")
	}
}
