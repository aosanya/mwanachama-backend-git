//go:build integration

package mwanachamagit

import (
	"context"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
)

func TestSmartHTTPPush_PostgresListsThePushedCommitsAndFiles(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	m, _ := newPostgresGitManager(t, nil)
	srv := httptest.NewServer(m.SmartHTTPHandler())
	t.Cleanup(srv.Close)
	name := uniqueRepoName(t, "pushed")
	t.Cleanup(func() {
		if repo, err := m.GetRepositoryByName(ctx, name); err == nil && repo.BareClonePath != "" {
			_ = os.RemoveAll(repo.BareClonePath)
		}
	})

	work := newWorkingCopy(t, srv.URL+"/"+name)
	commitFile(t, work, "README.md", "# widgets\n", "add the readme")
	commitFile(t, work, "docs/guide.md", "guide\n", "add the guide")
	first := commitFile(t, work, "src/app/main.go", "package main\n", "add the app")
	mustGit(t, work, "push", "origin", "main")
	requirePushedHistoryAndFiles(t, m, name, first,
		[]string{"add the app", "add the guide", "add the readme"},
		map[string]string{"README.md": "# widgets\n", "docs/guide.md": "guide\n", "src/app/main.go": "package main\n"})

	commitFile(t, work, "docs/more/notes.md", "notes\n", "add the notes")
	second := commitFile(t, work, "src/app/main.go", "package main\n\nfunc main() {}\n", "add main")
	mustGit(t, work, "push", "origin", "main")
	requirePushedHistoryAndFiles(t, m, name, second,
		[]string{"add main", "add the notes", "add the app", "add the guide", "add the readme"},
		map[string]string{
			"README.md": "# widgets\n", "docs/guide.md": "guide\n", "docs/more/notes.md": "notes\n",
			"src/app/main.go": "package main\n\nfunc main() {}\n",
		})
}

func requirePushedHistoryAndFiles(t *testing.T, m *gitManager, repoName, tip string, messages []string, files map[string]string) {
	t.Helper()
	ctx := context.Background()
	_, branchID, sha := branchRow(t, m, repoName, "main")
	if sha != tip {
		t.Errorf("branch tip = %q, want the pushed commit %q", sha, tip)
	}
	listed := logMessages(t, m, branchID)
	slices.Sort(listed)
	wanted := slices.Sorted(slices.Values(messages))
	if !slices.Equal(listed, wanted) {
		t.Errorf("Log lists %q, want %q", listed, wanted)
	}
	var paths []string
	folders := []string{""}
	for len(folders) > 0 {
		folder := folders[0]
		folders = folders[1:]
		entries, err := m.ListDirectory(ctx, branchID, folder)
		if err != nil {
			t.Errorf("ListDirectory %q: %v", folder, err)
			continue
		}
		for _, entry := range entries {
			if entry.IsDir {
				folders = append(folders, entry.Path)
				continue
			}
			paths = append(paths, entry.Path)
		}
	}
	slices.Sort(paths)
	var wantedPaths []string
	for path := range files {
		wantedPaths = append(wantedPaths, path)
	}
	slices.Sort(wantedPaths)
	if !slices.Equal(paths, wantedPaths) {
		t.Errorf("files listed = %q, want %q", paths, wantedPaths)
	}
	for path := range files {
		if _, err := m.ReadFile(ctx, branchID, path); err != nil {
			t.Errorf("ReadFile %s: %v", path, err)
		}
	}
}
