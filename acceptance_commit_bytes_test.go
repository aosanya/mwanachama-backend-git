package mwanachamagit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const craftedPerson = "Crafted Author <crafted@example.com>"

type craftedCommit struct {
	label   string
	file    string
	extra   string
	zone    string
	message string
}

var craftedCommits = []craftedCommit{
	{label: "utc", file: "crafted/utc.txt", zone: "+0000", message: "plain utc commit\n"},
	{label: "offset", file: "crafted/deeper/in/the/tree/offset.txt", zone: "+0530", message: "authored in a +0530 zone\n"},
	{
		label:   "signed",
		file:    "crafted/signed.txt",
		zone:    "-0700",
		extra:   "gpgsig -----BEGIN PGP SIGNATURE-----\n \n iQEzBAABCAAdFiEEfakefakefakefakefakefakefakefake\n =AbCd\n -----END PGP SIGNATURE-----\n",
		message: "signed commit\n",
	},
	{label: "encoded", file: "crafted/encoded.txt", zone: "+0100", extra: "encoding ISO-8859-1\n", message: "encoded commit\n"},
}

func gitWithInput(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func writeCraftedFile(t *testing.T, dir, path string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(full, []byte("content of "+path+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func craftCommitChain(t *testing.T, work, branch string) []string {
	t.Helper()
	parent := transportGit(t, work, "rev-parse", "HEAD")
	var shas []string
	for i, c := range craftedCommits {
		writeCraftedFile(t, work, c.file)
		transportGit(t, work, "add", c.file)
		tree := transportGit(t, work, "write-tree")
		stamp := fmt.Sprintf("%d %s", 1700000000+i*3600, c.zone)
		text := fmt.Sprintf("tree %s\nparent %s\nauthor %s %s\ncommitter %s %s\n%s\n%s", tree, parent, craftedPerson, stamp, craftedPerson, stamp, c.extra, c.message)
		parent = gitWithInput(t, work, text, "hash-object", "-t", "commit", "-w", "--stdin")
		shas = append(shas, parent)
	}
	transportGit(t, work, "update-ref", "refs/heads/"+branch, parent)
	return shas
}

func catCommit(t *testing.T, dir, sha string) string {
	t.Helper()
	return transportGit(t, dir, "cat-file", "commit", sha)
}

func TestCommitBytes_SignedEncodedAndOffsetCommitsCloneBackByteIdentical(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	shas := craftCommitChain(t, work, "crafted")
	transportGit(t, work, "fsck", "--full", "--strict")
	transportGit(t, work, "push", "origin", "crafted")

	again := s.clone(t, "--branch", "crafted")
	transportGit(t, again, "fsck", "--full", "--strict")
	if got, want := transportGit(t, again, "rev-parse", "HEAD"), shas[len(shas)-1]; got != want {
		t.Fatalf("clone head = %s, want %s", got, want)
	}
	for i, sha := range shas {
		if got, want := catCommit(t, again, sha), catCommit(t, work, sha); got != want {
			t.Errorf("%s commit %s differs:\n%s\nwant\n%s", craftedCommits[i].label, sha, got, want)
		}
		if got, want := transportGit(t, again, "rev-parse", sha+"^{tree}"), transportGit(t, work, "rev-parse", sha+"^{tree}"); got != want {
			t.Errorf("%s tree of %s = %s, want %s", craftedCommits[i].label, sha, got, want)
		}
	}
	for _, c := range craftedCommits {
		if got, want := readCloned(t, again, c.file), "content of "+c.file+"\n"; got != want {
			t.Errorf("clone %s = %q, want %q", c.file, got, want)
		}
	}
	signed := catCommit(t, again, shas[2])
	if !strings.Contains(signed, "gpgsig -----BEGIN PGP SIGNATURE-----") {
		t.Errorf("the signed commit lost its gpgsig header:\n%s", signed)
	}
	if encoded := catCommit(t, again, shas[3]); !strings.Contains(encoded, "encoding ISO-8859-1") {
		t.Errorf("the encoded commit lost its encoding header:\n%s", encoded)
	}
}

func TestCommitBytes_AToolWriteOnTopOfCraftedCommitsKeepsThemIdentical(t *testing.T) {
	s := newFileGitServer(t)
	work := s.clone(t)
	shas := craftCommitChain(t, work, "crafted")
	transportGit(t, work, "push", "origin", "crafted")
	toolWriteOnto(t, s, mustBranchID(t, s, "crafted"))

	again := s.clone(t, "--branch", "crafted")
	transportGit(t, again, "fsck", "--full", "--strict")
	for i, sha := range shas {
		if got, want := catCommit(t, again, sha), catCommit(t, work, sha); got != want {
			t.Errorf("%s commit %s differs after a tool write", craftedCommits[i].label, sha)
		}
	}
	if got := readCloned(t, again, deepToolFilePath); got != "tool\n" {
		t.Errorf("clone %s = %q", deepToolFilePath, got)
	}
}

func mustBranchID(t *testing.T, s fileGitServer, name string) string {
	t.Helper()
	branch, err := s.rf.GetBranchByName(context.Background(), s.repo, name)
	if err != nil {
		t.Fatalf("GetBranchByName %s: %v", name, err)
	}
	return branch.ID
}
