package mwanachamagit

import (
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/aosanya/mwanachama-backend-git/models"
)

var commitFieldsTree = plumbing.NewHash("4b825dc642cb6eb9a060e54bf8d69288fbee4904")

func encodedCommit(t *testing.T, commit *object.Commit) string {
	t.Helper()
	obj := &plumbing.MemoryObject{}
	if err := commit.Encode(obj); err != nil {
		t.Fatalf("encode commit: %v", err)
	}
	return obj.Hash().String()
}

func rowAsStored(sha string, commit *object.Commit, author, email string) models.Commit {
	return models.Commit{
		SHA:            sha,
		Message:        commit.Message,
		AuthorName:     author,
		AuthorEmail:    email,
		AuthorAt:       commit.Author.When.UTC().Format(time.RFC3339),
		CommitterName:  author,
		CommitterEmail: email,
		CommittedAt:    commit.Committer.When.UTC().Format(time.RFC3339),
	}
}

func baseCommit(when time.Time, parents ...plumbing.Hash) *object.Commit {
	person := object.Signature{Name: "Cy", Email: "cy@example.com", When: when}
	return &object.Commit{TreeHash: commitFieldsTree, ParentHashes: parents, Author: person, Committer: person, Message: "change\n"}
}

func parentStrings(parents []plumbing.Hash) []string {
	out := make([]string, len(parents))
	for i, p := range parents {
		out[i] = p.String()
	}
	return out
}

func TestCommitFields_AUTCCommitAndAMergeCommitRegenerate(t *testing.T) {
	when := time.Unix(1700000000, 0).UTC()
	for _, commit := range []*object.Commit{
		baseCommit(when),
		baseCommit(when, sampleBlob),
		baseCommit(when, sampleBlob, sampleSubtree),
	} {
		sha := encodedCommit(t, commit)
		row := rowAsStored(sha, commit, "Cy", "cy@example.com")
		if !commitRegenerates(row, commitFieldsTree.String(), parentStrings(commit.ParentHashes)) {
			t.Errorf("a commit with %d parents does not regenerate", len(commit.ParentHashes))
		}
		if commitRegenerates(row, commitFieldsTree.String(), nil) && len(commit.ParentHashes) > 0 {
			t.Errorf("a commit regenerated without its parents")
		}
	}
}

func TestCommitFields_AToolWriteWithNoAuthorRegeneratesWithTheBotIdentity(t *testing.T) {
	when := time.Unix(1700000000, 0).UTC()
	commit := baseCommit(when)
	commit.Author = object.Signature{Name: botAuthorName, Email: botAuthorEmail, When: when}
	commit.Committer = commit.Author
	sha := encodedCommit(t, commit)
	if !commitRegenerates(rowAsStored(sha, commit, "", ""), commitFieldsTree.String(), nil) {
		t.Errorf("a tool write with no author does not regenerate")
	}
}

func TestCommitFields_ExtraHeadersAndOtherTimeZonesDoNotRegenerate(t *testing.T) {
	when := time.Unix(1700000000, 0).In(time.FixedZone("", 5*3600+1800))
	signed := baseCommit(when.UTC())
	signed.PGPSignature = "-----BEGIN PGP SIGNATURE-----\n\nfake\n-----END PGP SIGNATURE-----\n"
	encoded := baseCommit(when.UTC())
	encoded.Encoding = "ISO-8859-1"
	tagged := baseCommit(when.UTC())
	tagged.MergeTag = "object " + sampleBlob.String() + "\ntype commit\ntag v1\n"
	cases := map[string]*object.Commit{"gpgsig": signed, "encoding": encoded, "mergetag": tagged, "+0530": baseCommit(when)}
	for label, commit := range cases {
		sha := encodedCommit(t, commit)
		if commitRegenerates(rowAsStored(sha, commit, "Cy", "cy@example.com"), commitFieldsTree.String(), nil) {
			t.Errorf("a %s commit regenerated from its fields", label)
		}
	}
}

func TestCommitFields_AnAlteredFieldOrABrokenTimeDoesNotRegenerate(t *testing.T) {
	commit := baseCommit(time.Unix(1700000000, 0).UTC())
	sha := encodedCommit(t, commit)
	row := rowAsStored(sha, commit, "Cy", "cy@example.com")
	altered := row
	altered.AuthorEmail = "forger@example.com"
	broken := row
	broken.CommittedAt = "yesterday"
	for label, r := range map[string]models.Commit{"altered email": altered, "broken time": broken} {
		if commitRegenerates(r, commitFieldsTree.String(), nil) {
			t.Errorf("a row with %s regenerated", label)
		}
	}
}
