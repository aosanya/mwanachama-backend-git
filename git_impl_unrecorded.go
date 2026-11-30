package mwanachamagit

import (
	"container/list"
	"context"
	"sync"
)

const unrecordedClosuresMax = 1000

type unrecordedClosure struct {
	jobID   string
	status  string
	message string
}

type unrecordedClosureNotes struct {
	mu     sync.Mutex
	order  *list.List
	places map[string]*list.Element
}

var unrecordedClosures = unrecordedClosureNotes{order: list.New(), places: map[string]*list.Element{}}

func (n *unrecordedClosureNotes) put(closure unrecordedClosure) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.removeLocked(closure.jobID)
	n.places[closure.jobID] = n.order.PushBack(closure)
	for n.order.Len() > unrecordedClosuresMax {
		n.removeLocked(n.order.Front().Value.(unrecordedClosure).jobID)
	}
}

func (n *unrecordedClosureNotes) get(jobID string) (unrecordedClosure, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	element, ok := n.places[jobID]
	if !ok {
		return unrecordedClosure{}, false
	}
	return element.Value.(unrecordedClosure), true
}

func (n *unrecordedClosureNotes) remove(jobID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.removeLocked(jobID)
}

func (n *unrecordedClosureNotes) removeLocked(jobID string) {
	if element, ok := n.places[jobID]; ok {
		n.order.Remove(element)
		delete(n.places, jobID)
	}
}

func rememberUnrecordedClosure(jobID, status, message string) {
	unrecordedClosures.put(unrecordedClosure{jobID: jobID, status: status, message: message})
}

func applyUnrecordedClosure(jobID string, status, message *string) {
	if *status != fetchJobStatusPending && *status != fetchJobStatusRunning {
		unrecordedClosures.remove(jobID)
		return
	}
	if closure, ok := unrecordedClosures.get(jobID); ok {
		*status = closure.status
		*message = closure.message
	}
}

func (m *gitManager) forgetUnrecordedClosuresOf(ctx context.Context, repoID string) error {
	var jobIDs []string
	if err := m.db.WithContext(ctx).Table(m.tables.FetchBranchJobs).Where("repo_id = ?", repoID).Pluck("id", &jobIDs).Error; err != nil {
		return err
	}
	for _, jobID := range jobIDs {
		unrecordedClosures.remove(jobID)
	}
	return nil
}
