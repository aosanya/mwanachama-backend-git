package mwanachamagit

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

const folderEntryDocument = `{"folder_name":"3f2a","size_bytes":4096,"last_commit_at":"2026-11-30T09:30:00Z"}`

func parsedFolderEntry(t *testing.T) RepositoryCatalogEntry {
	t.Helper()
	entry, err := ParseRepositoryCatalogDocument("repo-1", "alpha", folderEntryDocument)
	if err != nil {
		t.Fatalf("a document naming a folder is refused: %v", err)
	}
	return entry
}

func TestRepositoryCatalogDocument_AFolderEntryCarriesFolderNameSizeAndLastCommitAndNoFileName(t *testing.T) {
	entry := parsedFolderEntry(t)

	var decoded map[string]any
	if err := json.Unmarshal([]byte(entry.Document()), &decoded); err != nil {
		t.Fatalf("document is not JSON: %v", err)
	}
	keys := make([]string, 0, len(decoded))
	for key := range decoded {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	want := []string{"folder_name", "last_commit_at", "size_bytes"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if folderNameOf(t, entry) != "3f2a" || entry.SizeBytes != 4096 || entry.LastCommitAt != "2026-11-30T09:30:00Z" {
		t.Fatalf("entry = %+v, want folder 3f2a, 4096 bytes and the last commit time", entry)
	}
}

func TestRepositoryCatalogDocument_AFolderEntryRoundTripsThroughParse(t *testing.T) {
	entry := parsedFolderEntry(t)

	again, err := ParseRepositoryCatalogDocument(entry.ID, entry.Name, entry.Document())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if again != entry {
		t.Fatalf("parsed = %+v, want %+v", again, entry)
	}
}

func TestRepositoryCatalogDocument_AnEntryNamingBothAFileAndAFolderIsRefused(t *testing.T) {
	both := `{"file_name":"a.db","folder_name":"3f2a","size_bytes":1,"last_commit_at":""}`
	if _, err := ParseRepositoryCatalogDocument("repo-1", "alpha", both); err == nil {
		t.Fatal("a document with file_name and folder_name was accepted")
	}
}

func TestRepositoryCatalogDocument_AFolderEntryStillRefusesAnExtraKey(t *testing.T) {
	extra := `{"folder_name":"3f2a","size_bytes":1,"last_commit_at":"","owner":"someone"}`
	if _, err := ParseRepositoryCatalogDocument("repo-1", "alpha", extra); err == nil {
		t.Fatal("an extra key was accepted")
	}
}

func TestMemoryRepositoryCatalog_UpdateKeepsTheFolderOfAFolderEntry(t *testing.T) {
	ctx := context.Background()
	catalog := NewMemoryRepositoryCatalog()
	entry := parsedFolderEntry(t)
	if err := catalog.Register(ctx, entry); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := catalog.Update(ctx, entry.ID, 9000, "2026-12-01T00:00:00Z"); err != nil {
		t.Fatalf("update: %v", err)
	}
	found, err := catalog.Lookup(ctx, entry.ID)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if folderNameOf(t, found) != "3f2a" || found.SizeBytes != 9000 || found.LastCommitAt != "2026-12-01T00:00:00Z" {
		t.Fatalf("found = %+v, want folder 3f2a with the new size and time", found)
	}
}

func TestRepositoryFileInFolder_AFolderEntryReportsTheTotalOfEveryFileInItsFolder(t *testing.T) {
	ctx := context.Background()
	f := newRepositoryFolderFixture(t)
	repo := f.create(t, f.repositoryFolder(), "widgets")
	entry, err := f.catalog.Lookup(ctx, repo.ID)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	folderPath := filepath.Join(f.folder, folderNameOf(t, entry))
	repoOnly := totalBytesOfFiles(t, folderPath)
	store, err := OpenObjectStore(folderPath, withObjectFileLimit(objectstoreTestOneObjectFile))
	if err != nil {
		t.Fatalf("OpenObjectStore: %v", err)
	}
	for seed := int64(1); seed <= 2; seed++ {
		putObjectstoreTestObject(t, store, newObjectstoreTestObject(seed, objectstoreTestObjectBytes))
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	name, size, err := RepositoryFileInFolder(f.folder, f.catalog)(repo.ID)

	if err != nil {
		t.Fatalf("RepositoryFileInFolder: %v", err)
	}
	if name != folderNameOf(t, entry) {
		t.Fatalf("name = %q, want the folder %q", name, folderNameOf(t, entry))
	}
	want := totalBytesOfFiles(t, folderPath)
	if size != want || want <= repoOnly+2*objectstoreTestObjectBytes {
		t.Fatalf("size = %d, want the total of repo.db and the objects files %d (repo.db alone is %d)", size, want, repoOnly)
	}
}

func seedFolderRepository(t *testing.T, folder, name string) {
	t.Helper()
	f := newRepositoryFolderFixture(t)
	f.folder = folder
	f.makeFolderRepository(t, name)
	store, err := OpenObjectStore(filepath.Join(folder, name), withObjectFileLimit(objectstoreTestOneObjectFile))
	if err != nil {
		t.Fatalf("OpenObjectStore %s: %v", name, err)
	}
	defer store.Close()
	for seed := int64(1); seed <= 3; seed++ {
		putObjectstoreTestObject(t, store, newObjectstoreTestObject(seed+int64(name[0]), objectstoreTestObjectBytes))
	}
	if objects := len(namesIn(t, filepath.Join(folder, name), false)); objects != 4 {
		t.Fatalf("files in %s = %d, want repo.db and three objects files", name, objects)
	}
}

func TestRepoFiles_EightFolderRepositoriesOfSeveralFilesThroughAMaximumOfThreeNeverHoldMoreThanThreeOpen(t *testing.T) {
	ctx := context.Background()
	const max = 3
	folder := t.TempDir()
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	for _, name := range names {
		seedFolderRepository(t, folder, name)
	}
	h := newRepoFilesHarnessIn(t, folder, max, names...)

	check := func(name string) {
		t.Helper()
		err := h.files.With(ctx, name, func(rf *RepoFile) error {
			repos, err := rf.ListRepositories(ctx)
			if err != nil {
				return err
			}
			if len(repos) != 1 || repos[0].Name != name {
				t.Fatalf("%s listed %+v, want exactly the repository %q", name, repos, name)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("With %s: %v", name, err)
		}
		h.assertWithinMaximum(max)
	}
	reversed := make([]string, len(names))
	for i, name := range names {
		reversed[len(names)-1-i] = name
	}
	shuffled := append([]string(nil), names...)
	rand.New(rand.NewSource(11)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

	for _, order := range [][]string{names, reversed, shuffled} {
		for _, name := range order {
			check(name)
		}
	}
	if h.openedCount() <= len(names) {
		t.Fatalf("expected evicted repositories to be reopened, only %d opens for %d repositories", h.openedCount(), len(names))
	}
}

func TestRepoFiles_EvictingAFolderRepositoryClosesItsHandleAndAFolderNotRegisteredIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newRepositoryFolderFixture(t)
	f.makeFolderRepository(t, "widgets")
	h := newRepoFilesHarnessIn(t, f.folder, 3, "widgets")
	if err := h.files.With(ctx, "widgets", func(*RepoFile) error { return nil }); err != nil {
		t.Fatalf("With widgets: %v", err)
	}
	if h.files.Open() != 1 {
		t.Fatalf("Open() = %d, want 1", h.files.Open())
	}

	if err := h.files.Evict("widgets"); err != nil {
		t.Fatalf("Evict: %v", err)
	}

	if h.files.Open() != 0 || h.usableHandles() != 0 {
		t.Fatalf("after Evict Open() = %d and %d handles usable, want none", h.files.Open(), h.usableHandles())
	}
	if err := h.files.With(ctx, "stranger", func(*RepoFile) error { return nil }); !errors.Is(err, ErrRepositoryNotRegistered) {
		t.Fatalf("an unregistered folder = %v, want ErrRepositoryNotRegistered", err)
	}
}
