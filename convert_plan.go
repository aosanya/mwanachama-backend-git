package mwanachamagit

import (
	"context"

	"github.com/aosanya/mwanachama-backend-shared/spec"
)

const emptyObjectsFileBytes = 28672

type objectsFilePacker struct {
	files int
	used  int64
}

func (p *objectsFilePacker) add(raw []byte) {
	footprint := objectFootprint(fitBasisBytes(raw))
	if p.files == 0 || p.used+footprint > repoFileMaxBytes {
		p.files++
		p.used = emptyObjectsFileBytes
	}
	p.used += footprint
}

func InspectRepositoryFile(ctx context.Context, oldPath string, s *spec.Spec) (RepositoryFilePlan, error) {
	old, err := openOldFile(ctx, oldPath, s)
	if err != nil {
		return RepositoryFilePlan{}, convertFailure(err)
	}
	defer func() { _ = old.close() }()
	survey, err := old.survey(ctx)
	if err != nil {
		return RepositoryFilePlan{}, convertFailure(err)
	}
	plan := RepositoryFilePlan{Commits: len(survey.commits), Trees: len(survey.treeSHAs), Blobs: len(survey.blobs), Stubs: len(survey.stubs)}
	var packer objectsFilePacker
	failures, err := old.hashFailures(ctx, survey, func(raw []byte) {
		plan.BlobBytes += int64(len(raw))
		packer.add(raw)
	})
	if err != nil {
		return RepositoryFilePlan{}, convertFailure(err)
	}
	plan.ObjectsFiles = packer.files
	for _, failure := range failures {
		plan.HashFailures = append(plan.HashFailures, failure.SHA)
	}
	return plan, nil
}
