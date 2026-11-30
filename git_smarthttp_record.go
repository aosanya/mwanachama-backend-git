package mwanachamagit

import (
	"context"
	"log"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

const pushNotRecorded = "the hub could not record this push; push again"

type refTargets map[plumbing.ReferenceName]*plumbing.Reference

func refsBeforePush(refs storer.ReferenceStorer, req *packp.ReferenceUpdateRequest) refTargets {
	before := refTargets{}
	for _, cmd := range req.Commands {
		if cmd == nil {
			continue
		}
		if ref, err := refs.Reference(cmd.Name); err == nil {
			before[cmd.Name] = ref
		}
	}
	return before
}

func (h *smartHTTPHandler) recordPushedRefs(repoName string, refs storer.ReferenceStorer, req *packp.ReferenceUpdateRequest, previous refTargets) map[plumbing.ReferenceName]bool {
	failed := map[plumbing.ReferenceName]bool{}
	for _, cmd := range req.Commands {
		if cmd == nil || cmd.New.IsZero() {
			continue
		}
		err := h.m.IndexPushedBranch(context.Background(), repoName, cmd.Name.String(), cmd.Old.String(), cmd.New.String())
		if err == nil {
			continue
		}
		log.Printf("[receive-pack] repo=%q ref=%s: not recorded: %v", repoName, cmd.Name, err)
		failed[cmd.Name] = true
		if err := restoreRef(refs, cmd, previous[cmd.Name]); err != nil {
			log.Printf("[receive-pack] repo=%q ref=%s: restore: %v", repoName, cmd.Name, err)
		}
	}
	return failed
}

func restoreRef(refs storer.ReferenceStorer, cmd *packp.Command, previous *plumbing.Reference) error {
	if previous != nil {
		return refs.CheckAndSetReference(previous, plumbing.NewHashReference(cmd.Name, cmd.New))
	}
	current, err := refs.Reference(cmd.Name)
	if err != nil || current.Hash() != cmd.New {
		return err
	}
	return refs.RemoveReference(cmd.Name)
}

func rejectUnrecorded(status *packp.ReportStatus, failed map[plumbing.ReferenceName]bool) {
	if len(failed) == 0 {
		return
	}
	for _, command := range status.CommandStatuses {
		if failed[command.ReferenceName] {
			command.Status = pushNotRecorded
		}
	}
}
