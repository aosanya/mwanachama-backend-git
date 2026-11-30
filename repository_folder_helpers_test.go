package mwanachamagit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func storedDocumentKey(t *testing.T, entry RepositoryCatalogEntry, key string) string {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(entry.Document()), &document); err != nil {
		t.Fatalf("catalog document of %s is not JSON: %v", entry.ID, err)
	}
	value, _ := document[key].(string)
	return value
}

func folderNameOf(t *testing.T, entry RepositoryCatalogEntry) string {
	t.Helper()
	name := storedDocumentKey(t, entry, "folder_name")
	if name == "" {
		t.Fatalf("catalog entry %s names no folder: document %s", entry.ID, entry.Document())
	}
	return name
}

func storeNameOf(t *testing.T, entry RepositoryCatalogEntry) string {
	t.Helper()
	if name := storedDocumentKey(t, entry, "folder_name"); name != "" {
		return name
	}
	return storedDocumentKey(t, entry, "file_name")
}

func entryNamingFolder(t *testing.T, id, name, folderName string) RepositoryCatalogEntry {
	t.Helper()
	document, err := json.Marshal(map[string]any{"folder_name": folderName, "size_bytes": 0, "last_commit_at": ""})
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	entry, err := ParseRepositoryCatalogDocument(id, name, string(document))
	if err != nil {
		t.Fatalf("a catalog document with folder_name %q is refused: %v", folderName, err)
	}
	return entry
}

func entryMovedTo(t *testing.T, entry RepositoryCatalogEntry, storeName string) RepositoryCatalogEntry {
	t.Helper()
	key := "file_name"
	if storedDocumentKey(t, entry, "folder_name") != "" {
		key = "folder_name"
	}
	document, err := json.Marshal(map[string]any{key: storeName, "size_bytes": entry.SizeBytes, "last_commit_at": entry.LastCommitAt})
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	moved, err := ParseRepositoryCatalogDocument(entry.ID, entry.Name, string(document))
	if err != nil {
		t.Fatalf("parse moved document: %v", err)
	}
	return moved
}

func totalBytesOfFiles(t *testing.T, dir string) int64 {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	var total int64
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatalf("Info %s: %v", entry.Name(), err)
		}
		total += info.Size()
	}
	return total
}

func namesIn(t *testing.T, dir string, wantDirectories bool) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", dir, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() == wantDirectories {
			names = append(names, entry.Name())
		}
	}
	return names
}

func repositoryDatabaseIn(folder, folderName string) string {
	return filepath.Join(folder, folderName, repoDatabaseName)
}
