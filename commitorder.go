package mwanachamagit

import (
	"slices"
	"sort"

	"github.com/aosanya/mwanachama-backend-git/models"
)

type datedCommit struct {
	id     string
	sha    string
	second int64
}

func datedCommitOf(c models.Commit) datedCommit {
	return datedCommit{id: c.ID, sha: c.SHA, second: commitToEntry(c).Timestamp.Unix()}
}

func (c datedCommit) identity() string {
	if c.sha != "" {
		return c.sha
	}
	return c.id
}

func gitLogOrder(startID string, limit int, commits map[string]datedCommit, parentsOf map[string][]string) []string {
	var waiting []datedCommit
	queued := map[string]bool{}
	enqueue := func(id string) {
		if c, stored := commits[id]; stored && !queued[id] {
			queued[id] = true
			waiting = insertNewestFirst(waiting, c)
		}
	}
	var ids []string
	listed := map[string]bool{}
	enqueue(startID)
	for len(waiting) > 0 && (limit <= 0 || len(ids) < limit) {
		next := waiting[0]
		waiting = waiting[1:]
		if !listed[next.identity()] {
			listed[next.identity()] = true
			ids = append(ids, next.id)
		}
		for _, parent := range parentsOf[next.id] {
			enqueue(parent)
		}
	}
	return ids
}

func insertNewestFirst(waiting []datedCommit, c datedCommit) []datedCommit {
	at := sort.Search(len(waiting), func(i int) bool { return waiting[i].second < c.second })
	return slices.Insert(waiting, at, c)
}
