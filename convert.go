package mwanachamagit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	gogitplumbing "github.com/go-git/go-git/v5/plumbing"

	"github.com/aosanya/mwanachama-backend-git/models"
	"github.com/aosanya/mwanachama-backend-shared/spec"
)

const (
	incomingFolderPrefix = "."
	incomingFolderSuffix = ".incoming"
)

type convertRefusal struct{ error }

func (r convertRefusal) Unwrap() error { return r.error }

type ConvertOption func(*converter)

type converter struct {
	afterObjects func() error
}

type convertRun struct {
	ctx    context.Context
	old    *oldFile
	target *RepoFile
	nm     *gitManager
	repo   models.Repository
	survey oldFileSurvey
}

func convertFailure(err error) error {
	var refusal convertRefusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal):
		return refusal.error
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case repositoryIsBusy(err):
		return hiddenStorageFailure(ErrRepositoryBusy, err)
	}
	return hiddenStorageFailure(ErrRepositoryCopyFailed, err)
}

func ConvertRepositoryFile(ctx context.Context, oldPath, folder string, catalog RepositoryCatalog, s *spec.Spec, opts ...ConvertOption) (ConvertedRepository, error) {
	c := &converter{}
	for _, opt := range opts {
		opt(c)
	}
	result, err := c.convert(ctx, oldPath, folder, catalog, s)
	return result, convertFailure(err)
}

func (c *converter) convert(ctx context.Context, oldPath, folder string, catalog RepositoryCatalog, s *spec.Spec) (ConvertedRepository, error) {
	old, err := openOldFile(ctx, oldPath, s)
	if err != nil {
		return ConvertedRepository{}, err
	}
	defer func() { _ = old.close() }()
	repo, err := old.defaultRepository(ctx)
	if err != nil {
		return ConvertedRepository{}, err
	}
	previous, err := c.checkCatalog(ctx, catalog, repo, oldPath, folder)
	if err != nil {
		return ConvertedRepository{}, err
	}
	survey, err := old.survey(ctx)
	if err != nil {
		return ConvertedRepository{}, err
	}
	failures, err := old.hashFailures(ctx, survey, nil)
	if err != nil {
		return ConvertedRepository{}, err
	}
	if len(failures) > 0 {
		return ConvertedRepository{}, convertRefusal{failures[0].Err}
	}
	name := convertedFolderName(oldPath)
	working := filepath.Join(folder, incomingFolderPrefix+name+incomingFolderSuffix)
	if err := os.RemoveAll(working); err != nil {
		return ConvertedRepository{}, err
	}
	if err := os.MkdirAll(working, 0o755); err != nil {
		return ConvertedRepository{}, err
	}
	run := &convertRun{ctx: ctx, old: old, repo: repo, survey: survey}
	if err := c.write(run, working, s); err != nil {
		_ = os.RemoveAll(working)
		return ConvertedRepository{}, err
	}
	return c.publish(ctx, run, catalog, previous, working, filepath.Join(folder, name))
}

func (c *converter) checkCatalog(ctx context.Context, catalog RepositoryCatalog, repo models.Repository, oldPath, folder string) (*RepositoryCatalogEntry, error) {
	listed, err := catalog.List(ctx)
	if err != nil {
		return nil, err
	}
	name := convertedFolderName(oldPath)
	var previous *RepositoryCatalogEntry
	for i, entry := range listed {
		if entry.ID == repo.ID {
			if entry.FolderName != "" {
				return nil, convertRefusal{ErrRepositoryUpToDate}
			}
			previous = &listed[i]
			continue
		}
		if entry.StoreName() == name {
			return nil, errors.New("the folder name is taken by another repository")
		}
	}
	return previous, nil
}

func convertedFolderName(oldPath string) string {
	name := strings.TrimSuffix(filepath.Base(oldPath), repositoryFileSuffix)
	if isPlainRepositoryFolderName(name) {
		return name
	}
	return newID()
}

func (c *converter) write(run *convertRun, working string, s *spec.Spec) error {
	target, err := OpenRepoFile(filepath.Join(working, repoDatabaseName), s, nil, nil, nil)
	if err != nil {
		return err
	}
	run.target = target
	run.nm = target.GitManager.(*gitManager)
	if err := c.fill(run); err != nil {
		_ = target.Close()
		return err
	}
	return target.Close()
}

func (c *converter) fill(run *convertRun) error {
	if err := run.putBlobBytes(); err != nil {
		return err
	}
	if c.afterObjects != nil {
		if err := c.afterObjects(); err != nil {
			return err
		}
	}
	if err := run.copyWorkState(); err != nil {
		return err
	}
	if err := run.writeRefs(); err != nil {
		return err
	}
	if err := run.linkRows(); err != nil {
		return err
	}
	_, err := run.target.sql.Exec("VACUUM")
	return err
}

func (r *convertRun) putBlobBytes() error {
	for _, sha := range r.survey.blobs {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		raw, err := r.old.storage.bytes.get(sha)
		if err != nil {
			return err
		}
		if err := r.nm.putBlobBytes(sha, raw); err != nil {
			return err
		}
	}
	return nil
}

func (c *converter) publish(ctx context.Context, run *convertRun, catalog RepositoryCatalog, previous *RepositoryCatalogEntry, working, final string) (ConvertedRepository, error) {
	if err := os.RemoveAll(final); err != nil {
		_ = os.RemoveAll(working)
		return ConvertedRepository{}, err
	}
	if err := os.Rename(working, final); err != nil {
		_ = os.RemoveAll(working)
		return ConvertedRepository{}, err
	}
	size, err := repositoryFolderBytes(final)
	if err != nil {
		_ = os.RemoveAll(final)
		return ConvertedRepository{}, err
	}
	entry := RepositoryCatalogEntry{ID: run.repo.ID, Name: run.repo.Name, FolderName: filepath.Base(final), SizeBytes: size}
	if previous != nil {
		entry.LastCommitAt = previous.LastCommitAt
	}
	if err := swapCatalogEntry(ctx, catalog, previous, entry); err != nil {
		_ = os.RemoveAll(final)
		return ConvertedRepository{}, err
	}
	files, err := convertedFiles(final)
	if err != nil {
		return ConvertedRepository{}, err
	}
	return ConvertedRepository{
		ID: entry.ID, Name: entry.Name, FolderName: entry.FolderName, Files: files,
		Blobs: len(run.survey.blobs), Stubs: len(run.survey.stubs),
	}, nil
}

func swapCatalogEntry(ctx context.Context, catalog RepositoryCatalog, previous *RepositoryCatalogEntry, entry RepositoryCatalogEntry) error {
	if previous != nil {
		if err := catalog.Remove(ctx, previous.ID); err != nil && !errors.Is(err, ErrRepositoryNotCatalogued) {
			return err
		}
	}
	err := catalog.Register(ctx, entry)
	if err != nil && previous != nil {
		return errors.Join(err, catalog.Register(ctx, *previous))
	}
	return err
}

func convertedFiles(folder string) ([]ConvertedFile, error) {
	listed, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	var files []ConvertedFile
	for _, entry := range listed {
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		files = append(files, ConvertedFile{Name: entry.Name(), Bytes: info.Size()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files, nil
}

var zeroSHA = gogitplumbing.ZeroHash.String()

var ErrRepositoryUpToDate = errors.New("the repository is already up to date; nothing was changed")

var ErrRepositoryCopyFailed = errors.New("the repository could not be copied; the original is unchanged")

type ConvertedFile struct {
	Name  string
	Bytes int64
}

type ConvertedRepository struct {
	ID         string
	Name       string
	FolderName string
	Files      []ConvertedFile
	Blobs      int
	Stubs      int
}

type RepositoryFilePlan struct {
	Commits      int
	Trees        int
	Blobs        int
	Stubs        int
	BlobBytes    int64
	ObjectsFiles int
	HashFailures []string
}
