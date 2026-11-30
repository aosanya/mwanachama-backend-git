package mwanachamagit

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	folderSearchTestGuidePath   = "docs/water/borehole-guide.md"
	folderSearchTestGuideText   = "# Borehole guide\n\nThe harvest committee approved the borehole budget in March.\n"
	folderSearchTestNotesPath   = "notes/roof.txt"
	folderSearchTestNotesText   = "The school roof needs new iron sheets before the rains.\n"
	folderSearchTestBinaryPath  = "assets/logo.png"
	folderSearchTestCommitWords = "zebracrossing"
)

var folderSearchTestHiddenWords = []string{"repo.db", "objects", "segment", "object_fts", "convert", "40 mb", "40,000,000", "attach"}

type folderSearchRepo struct {
	rf       *RepoFile
	dir      string
	searcher *RepositoryFolderSearcher
	main     models.Branch
}

func newFolderSearchRepo(t *testing.T) folderSearchRepo {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, repoDatabaseName)
	s, err := LoadSpec(filepath.Join("spec", "examples", "engineering.git.json"))
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	searcher, err := NewRepositoryFolderSearcher(dir, s)
	if err != nil {
		t.Fatalf("NewRepositoryFolderSearcher: %v", err)
	}
	rf, err := OpenRepoFile(path, s, nil, nil, searcher)
	if err != nil {
		t.Fatalf("OpenRepoFile: %v", err)
	}
	t.Cleanup(func() { _ = rf.Close() })
	ctx := context.Background()
	repo, err := rf.InitRepo(ctx, CreateRepoRequest{Name: featureRepoName})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	branches, err := rf.ListBranches(ctx, repo.ID)
	if err != nil || len(branches) == 0 {
		t.Fatalf("ListBranches: %v", err)
	}
	return folderSearchRepo{rf: rf, dir: dir, searcher: searcher, main: branches[0]}
}

func (f folderSearchRepo) write(t *testing.T, path, content, message string) {
	t.Helper()
	_, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.main.ID, Path: path, Content: content, Message: message})
	if err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func (f folderSearchRepo) search(t *testing.T, query string, limit int) []BlobSearchResult {
	t.Helper()
	got, err := f.rf.SearchBlobs(context.Background(), SearchBlobsRequest{Query: query, RepositoryName: featureRepoName, Limit: limit})
	if err != nil {
		t.Fatalf("SearchBlobs %q: %v", query, err)
	}
	return got
}

func pathsOfResults(results []BlobSearchResult) string {
	paths := make([]string, 0, len(results))
	for _, result := range results {
		paths = append(paths, result.Path)
	}
	return strings.Join(paths, ",")
}

func TestRepositoryFolderSearch_AWordFindsTheFileWithItsPathNameExtensionAndSnippet(t *testing.T) {
	f := newFolderSearchRepo(t)
	f.write(t, folderSearchTestGuidePath, folderSearchTestGuideText, "add the guide")
	f.write(t, folderSearchTestNotesPath, folderSearchTestNotesText, "add notes")

	got := f.search(t, "budget", 0)
	if len(got) != 1 {
		t.Fatalf("want the guide alone, got %+v", got)
	}
	hit := got[0]
	if hit.Path != folderSearchTestGuidePath || hit.Name != "borehole-guide.md" || hit.Extension != "md" || hit.ID == "" {
		t.Fatalf("hit %+v does not carry the guide's row", hit)
	}
	if hit.Score <= 0 || !strings.Contains(hit.Snippet, "budget") {
		t.Fatalf("hit %+v needs a positive score and a snippet with the word", hit)
	}
	blob, err := f.rf.ReadFile(context.Background(), f.main.ID, folderSearchTestGuidePath)
	if err != nil || blob.ID != hit.ID {
		t.Fatalf("the hit's id %s must be the blob row read at its path (%s, %v)", hit.ID, blob.ID, err)
	}
}

func TestRepositoryFolderSearch_APhraseInQuotesMatchesOnlyTheWordsInThatOrder(t *testing.T) {
	f := newFolderSearchRepo(t)
	f.write(t, folderSearchTestGuidePath, folderSearchTestGuideText, "add the guide")
	if got := pathsOfResults(f.search(t, `"harvest committee approved"`, 0)); got != folderSearchTestGuidePath {
		t.Fatalf("the phrase must find the guide, got %q", got)
	}
	if got := f.search(t, `"committee harvest approved"`, 0); len(got) != 0 {
		t.Fatalf("the words out of order are not the phrase, got %+v", got)
	}
}

func TestRepositoryFolderSearch_EveryPlainWordMustBePresentAndPunctuationIsNotAnError(t *testing.T) {
	f := newFolderSearchRepo(t)
	f.write(t, folderSearchTestGuidePath, folderSearchTestGuideText, "add the guide")
	f.write(t, folderSearchTestNotesPath, folderSearchTestNotesText, "add notes")
	if got := pathsOfResults(f.search(t, "roof rains", 0)); got != folderSearchTestNotesPath {
		t.Fatalf("both words are in the notes only, got %q", got)
	}
	if got := f.search(t, "roof budget", 0); len(got) != 0 {
		t.Fatalf("no file holds both words, got %+v", got)
	}
	for _, query := range []string{"borehole-guide.md", `budget" OR`, "NEAR(", "* - ^", `"unclosed phrase`} {
		if _, err := f.rf.SearchBlobs(context.Background(), SearchBlobsRequest{Query: query, RepositoryName: featureRepoName}); err != nil {
			t.Fatalf("a plain query %q must not fail: %v", query, err)
		}
	}
}

func TestRepositoryFolderSearch_BinaryFilesAndCommitMessagesAreNotHits(t *testing.T) {
	f := newFolderSearchRepo(t)
	binary := base64.StdEncoding.EncodeToString(append([]byte("\x89PNG\r\n\x1a\n\x00 borehole "), make([]byte, 32)...))
	_, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.main.ID, Path: folderSearchTestBinaryPath, Content: binary, Encoding: encodingBase64, Message: folderSearchTestCommitWords})
	if err != nil {
		t.Fatalf("WriteFile binary: %v", err)
	}
	f.write(t, folderSearchTestGuidePath, folderSearchTestGuideText, folderSearchTestCommitWords)
	if got := pathsOfResults(f.search(t, "borehole", 0)); got != folderSearchTestGuidePath {
		t.Fatalf("only the text file is a hit, got %q", got)
	}
	if got := f.search(t, folderSearchTestCommitWords, 0); len(got) != 0 {
		t.Fatalf("a commit message is not a file, got %+v", got)
	}
}

func TestRepositoryFolderSearch_TheSameTextAtTwoPathsIsAHitAtEachAndTheLimitHolds(t *testing.T) {
	f := newFolderSearchRepo(t)
	f.write(t, "a/copy.md", folderSearchTestGuideText, "first copy")
	f.write(t, "b/copy.md", folderSearchTestGuideText, "second copy")
	f.write(t, folderSearchTestNotesPath, folderSearchTestNotesText+" borehole", "notes")
	if got := pathsOfResults(f.search(t, "harvest", 0)); got != "a/copy.md,b/copy.md" {
		t.Fatalf("want both paths of the shared text, got %q", got)
	}
	if got := f.search(t, "borehole", 2); len(got) != 2 {
		t.Fatalf("a limit of 2 must give 2 hits, got %+v", got)
	}
}

func TestRepositoryFolderSearch_AFailureNamesNothingOfHowTheRepositoryIsStored(t *testing.T) {
	f := newFolderSearchRepo(t)
	f.write(t, folderSearchTestGuidePath, folderSearchTestGuideText, "add the guide")
	if err := os.Remove(ObjectsFilePath(f.dir, firstObjectsFileNumber)); err != nil {
		t.Fatal(err)
	}
	_, err := f.rf.SearchBlobs(context.Background(), SearchBlobsRequest{Query: "budget", RepositoryName: featureRepoName})
	if err == nil {
		t.Fatal("a search over a repository missing its stored text must fail")
	}
	if !errors.Is(err, ErrObjectsFileMissing) {
		t.Fatalf("the cause must stay reachable for the code, got %v", err)
	}
	message := strings.ToLower(err.Error())
	for _, word := range folderSearchTestHiddenWords {
		if strings.Contains(message, word) {
			t.Fatalf("the message %q names %q (hub decision D-35)", err.Error(), word)
		}
	}
}
