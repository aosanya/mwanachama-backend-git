package mwanachamagit

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	largeOldFileObjects     = 100
	largeOldFileObjectBytes = 1 << 20
)

func largeObjectBytes(index int) []byte {
	raw := make([]byte, largeOldFileObjectBytes)
	rand.New(rand.NewSource(int64(1139 + index))).Read(raw)
	return raw
}

func buildLargeOldRepositoryFile(t *testing.T) oldRepositoryFile {
	t.Helper()
	ctx := context.Background()
	folder := t.TempDir()
	path := filepath.Join(folder, "5d0b7a42-large.db")
	m, db := openOldFileManager(t, path)
	repo, err := m.InitRepo(ctx, CreateRepoRequest{Name: "large"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	main, err := m.defaultBranch(ctx, repo.ID)
	if err != nil {
		t.Fatalf("default branch: %v", err)
	}
	w := oldFileWriter{t: t, m: m, db: db, repo: repo}
	for i := 0; i < largeOldFileObjects; i++ {
		w.writeBinary(main.ID, fmt.Sprintf("assets/%03d.bin", i), largeObjectBytes(i))
	}
	head, err := m.GetBranch(ctx, main.ID)
	if err != nil {
		t.Fatalf("GetBranch: %v", err)
	}
	closeOldFileManager(t, db)
	catalog := NewMemoryRepositoryCatalog()
	if err := catalog.Register(ctx, RepositoryCatalogEntry{ID: repo.ID, Name: repo.Name, FileName: filepath.Base(path), SizeBytes: oldFileSize(t, path)}); err != nil {
		t.Fatalf("register old file: %v", err)
	}
	return oldRepositoryFile{folder: folder, path: path, repo: repo, catalog: catalog, branches: map[string]string{head.Name: head.SHA}}
}

func TestConvertRepositoryFile_AHundredMegabytesOfFilesSplitIntoObjectsFilesUnderTheLimitAndASmallRepositoryDatabaseAndEveryByteReadsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("writes about 100 MB of file bytes")
	}
	f := buildLargeOldRepositoryFile(t)

	if _, err := convertOldFile(t, f); err != nil {
		t.Fatalf("ConvertRepositoryFile: %v", err)
	}
	entry := requireFolderEntry(t, f)
	listed, err := os.ReadDir(filepath.Join(f.folder, entry.FolderName))
	if err != nil {
		t.Fatalf("read the folder: %v", err)
	}
	objectsFiles, objectsBytes := 0, int64(0)
	for _, e := range listed {
		info, err := e.Info()
		if err != nil {
			t.Fatalf("stat %s: %v", e.Name(), err)
		}
		if info.Size() > repoFileMaxBytes {
			t.Errorf("%s is %d bytes, over %d", e.Name(), info.Size(), int64(repoFileMaxBytes))
		}
		switch {
		case e.Name() == repoDatabaseName:
			if info.Size() > 4<<20 {
				t.Errorf("%s is %d bytes, want it small", e.Name(), info.Size())
			}
		case strings.HasPrefix(e.Name(), "objects-"):
			objectsFiles++
			objectsBytes += info.Size()
		}
	}
	if objectsFiles < 3 {
		t.Errorf("objects files = %d, want at least 3 for %d objects of %d bytes", objectsFiles, largeOldFileObjects, largeOldFileObjectBytes)
	}
	if objectsBytes < int64(largeOldFileObjects)*largeOldFileObjectBytes {
		t.Errorf("objects files hold %d bytes, want at least %d", objectsBytes, int64(largeOldFileObjects)*largeOldFileObjectBytes)
	}

	ctx := context.Background()
	rf := openConvertedFolder(t, f, requireFolderEntry(t, f))
	branches, err := rf.ListBranches(ctx, f.repo.ID)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	mainID := branchIDOf(t, branches, "main")
	for i := 0; i < largeOldFileObjects; i++ {
		path := fmt.Sprintf("assets/%03d.bin", i)
		read, err := rf.ReadFile(ctx, mainID, path)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", path, err)
		}
		want := largeObjectBytes(i)
		if read.Size != storedBase64Size(want) || !bytes.Equal(rawContentOf(t, read), want) {
			t.Errorf("ReadFile %s = %d bytes, want %d bytes of base64 text of %d identical bytes", path, read.Size, storedBase64Size(want), largeOldFileObjectBytes)
		}
	}
}

func rawContentOf(t *testing.T, blob models.Blob) []byte {
	t.Helper()
	if blob.Encoding != encodingBase64 {
		return []byte(blob.Content)
	}
	raw, err := base64.StdEncoding.DecodeString(blob.Content)
	if err != nil {
		t.Fatalf("decode %s: %v", blob.Path, err)
	}
	return raw
}

func storedBase64Size(raw []byte) int64 {
	return int64(base64.StdEncoding.EncodedLen(len(raw)))
}
