package mwanachamagit

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

const pushNotRecorded = "the hub could not record this push; push again"

const pushBranchChanged = "this branch was changed since you last fetched it and your push would overwrite that change; push your work to a new branch and merge it"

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

func (m *gitManager) commandsOnMovedBranches(ctx context.Context, repoName string, req *packp.ReferenceUpdateRequest) map[plumbing.ReferenceName]bool {
	moved := map[plumbing.ReferenceName]bool{}
	repoRow, err := m.GetRepositoryByName(ctx, repoName)
	if err != nil {
		return moved
	}
	for _, cmd := range req.Commands {
		if cmd == nil || cmd.New.IsZero() || !strings.HasPrefix(cmd.Name.String(), branchRefPrefix) {
			continue
		}
		if err := m.requireBranchAt(ctx, repoRow.ID, cmd.Name.String(), cmd.Old.String()); errors.Is(err, errStalePush) {
			moved[cmd.Name] = true
		}
	}
	return moved
}

func splitRefused(req *packp.ReferenceUpdateRequest, refused map[plumbing.ReferenceName]bool) []*packp.CommandStatus {
	var kept []*packp.Command
	var statuses []*packp.CommandStatus
	for _, cmd := range req.Commands {
		if cmd != nil && refused[cmd.Name] {
			statuses = append(statuses, &packp.CommandStatus{ReferenceName: cmd.Name, Status: pushBranchChanged})
			continue
		}
		kept = append(kept, cmd)
	}
	req.Commands = kept
	return statuses
}

func refusalReport(statuses []*packp.CommandStatus) *packp.ReportStatus {
	report := packp.NewReportStatus()
	report.UnpackStatus = "ok"
	report.CommandStatuses = statuses
	return report
}

func discardPackfile(req *packp.ReferenceUpdateRequest) {
	if req.Packfile != nil {
		_, _ = io.Copy(io.Discard, req.Packfile)
	}
}

func (h *smartHTTPHandler) recordPushedRefs(repoName string, refs storer.ReferenceStorer, req *packp.ReferenceUpdateRequest, previous refTargets) map[plumbing.ReferenceName]string {
	failed := map[plumbing.ReferenceName]string{}
	for _, cmd := range req.Commands {
		if cmd == nil || cmd.New.IsZero() {
			continue
		}
		err := h.m.IndexPushedBranch(context.Background(), repoName, cmd.Name.String(), cmd.Old.String(), cmd.New.String())
		if err == nil {
			continue
		}
		log.Printf("[receive-pack] repo=%q ref=%s: not recorded: %v", repoName, cmd.Name, err)
		failed[cmd.Name] = pushNotRecorded
		if errors.Is(err, errStalePush) {
			failed[cmd.Name] = pushBranchChanged
		}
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

func rejectUnrecorded(status *packp.ReportStatus, failed map[plumbing.ReferenceName]string) {
	if len(failed) == 0 {
		return
	}
	for _, command := range status.CommandStatuses {
		if message, ok := failed[command.ReferenceName]; ok {
			command.Status = message
		}
	}
}
