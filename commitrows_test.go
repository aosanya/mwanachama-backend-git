package mwanachamagit

import (
	"context"
	"testing"

	"github.com/aosanya/mwanachama-backend-git/models"
)

func TestCommitRows_ACommitListedTwiceAcrossBatchesKeepsItsParentsOnce(t *testing.T) {
	rf, _, main := newFeatureRepo(t)
	m := transportManager(t, rf)
	commits := writeFeatureFiles(t, rf, main.ID, []featureFile{{Path: "a.txt", Content: "a\n"}, {Path: "b.txt", Content: "b\n"}})
	second := commits[1]
	listed := []models.Commit{second}
	for len(listed) <= rowsPerLookup {
		listed = append(listed, commits[0])
	}
	listed = append(listed, second)
	links, err := m.commitLinksOf(context.Background(), listed)
	if err != nil {
		t.Fatalf("commitLinksOf: %v", err)
	}
	if got := links[second.ID].parentSHAs; len(got) != 1 || got[0] != commits[0].SHA {
		t.Errorf("parents of a commit listed in two batches = %v, want [%s]", got, commits[0].SHA)
	}
}
