package mwanachamagit

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

const (
	objectstoreTestObjectBytes   = 1 << 20
	objectstoreTestSmallBytes    = 100 << 10
	objectstoreTestTinyBytes     = 10 << 10
	objectstoreTestRolloverLimit = 640 * repoFilePageBytes
	objectstoreTestOneObjectFile = 300 * repoFilePageBytes
	objectstoreTestBlobKind      = "blob"
)

type objectstoreTestObject struct {
	sha  string
	data []byte
}

func newObjectstoreTestObject(seed int64, size int) objectstoreTestObject {
	data := make([]byte, size)
	rand.New(rand.NewSource(seed)).Read(data)
	sum := sha1.Sum(data)
	return objectstoreTestObject{sha: hex.EncodeToString(sum[:]), data: data}
}

func newObjectstoreTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, repoDatabaseName), nil, 0o644); err != nil {
		t.Fatalf("create repo.db: %v", err)
	}
	return dir
}

func openObjectstoreTestStore(t *testing.T, dir string, opts ...ObjectStoreOption) *ObjectStore {
	t.Helper()
	store, err := OpenObjectStore(dir, opts...)
	if err != nil {
		t.Fatalf("open object store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func putObjectstoreTestObject(t *testing.T, store *ObjectStore, object objectstoreTestObject) {
	t.Helper()
	if err := store.Put(object.sha, objectstoreTestBlobKind, object.data); err != nil {
		t.Fatalf("put %s: %v", object.sha, err)
	}
}

func objectstoreTestChecksum(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func objectstoreTestSegments(t *testing.T, store *ObjectStore) []ObjectSegment {
	t.Helper()
	segments, err := store.Segments()
	if err != nil {
		t.Fatalf("segments: %v", err)
	}
	return segments
}

func objectstoreTestFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func statObjectstoreTestFile(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
