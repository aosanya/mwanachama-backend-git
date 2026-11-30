package mwanachamagit

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"github.com/glebarez/sqlite"
	gogit "github.com/go-git/go-git/v5"
	gogitplumbing "github.com/go-git/go-git/v5/plumbing"
	"gorm.io/gorm"

	"github.com/aosanya/mwanachama-backend-git/models"
	"github.com/aosanya/mwanachama-backend-shared/spec"
)

type oldFile struct {
	manager *gitManager
	db      *gorm.DB
	storage *oldFileStorage
	repo    *gogit.Repository
}

var emptyBlobSHA = gogitplumbing.ComputeHash(gogitplumbing.BlobObject, nil).String()

type oldFileBytes struct {
	db        *gorm.DB
	table     string
	lastSHA   string
	lastBytes []byte
}

type oldBlobMeta struct {
	ID       string
	Size     int64
	HasBytes bool
}

type oldBlobRow struct {
	Content string
	Data    string
}

func openOldFile(ctx context.Context, path string, s *spec.Spec) (*oldFile, error) {
	db, err := gorm.Open(sqlite.Open(objectstoreURI(path, objectstoreModeReadOnly)), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	handle, err := db.DB()
	if err != nil {
		return nil, err
	}
	handle.SetMaxOpenConns(1)
	manager, err := NewGitManager(db, s, nil, nil, nil, withSingleRepository())
	if err != nil {
		_ = handle.Close()
		return nil, err
	}
	m := manager.(*gitManager)
	bytes := &oldFileBytes{db: db, table: m.tables.Blobs}
	m.blobBytes = bytes
	file := &oldFile{manager: m, db: db}
	file.storage = &oldFileStorage{lazyStorage: newLazyStorage(ctx, m), bytes: bytes}
	if err := file.pointHead(ctx); err != nil {
		_ = handle.Close()
		return nil, err
	}
	if file.repo, err = gogit.Open(file.storage, nil); err != nil {
		_ = handle.Close()
		return nil, err
	}
	return file, nil
}

func (f *oldFile) pointHead(ctx context.Context) error {
	repo, err := f.manager.defaultRepositoryRow(ctx)
	if err != nil {
		return err
	}
	branch := repo.DefaultBranch
	if branch == "" {
		branch = "main"
	}
	return f.storage.SetReference(gogitplumbing.NewSymbolicReference(gogitplumbing.HEAD, gogitplumbing.NewBranchReferenceName(branch)))
}

func (f *oldFile) close() error {
	handle, err := f.db.DB()
	if err != nil {
		return err
	}
	return handle.Close()
}

func (b *oldFileBytes) metaOf(sha string) ([]oldBlobMeta, error) {
	var rows []oldBlobMeta
	err := b.db.Table(b.table).
		Select("id", "size", "(data <> '' OR content <> '') AS has_bytes").
		Where("sha = ?", sha).Order("id").Find(&rows).Error
	return rows, err
}

func (b *oldFileBytes) rowOf(id string) (oldBlobRow, error) {
	var row oldBlobRow
	err := b.db.Table(b.table).Select("content", "data").Where("id = ?", id).Take(&row).Error
	return row, err
}

func (r oldBlobRow) candidates() [][]byte {
	var out [][]byte
	if r.Data != "" {
		if raw, err := base64.StdEncoding.DecodeString(r.Data); err == nil {
			out = append(out, raw)
		}
	}
	if r.Content != "" {
		out = append(out, []byte(r.Content))
		if raw, err := base64.StdEncoding.DecodeString(r.Content); err == nil {
			out = append(out, raw)
		}
	}
	return out
}

func (b *oldFileBytes) get(sha string) ([]byte, error) {
	if b.lastSHA == sha {
		return b.lastBytes, nil
	}
	metas, err := b.metaOf(sha)
	if err != nil {
		return nil, err
	}
	present := false
	for _, meta := range metas {
		if !meta.HasBytes {
			continue
		}
		present = true
		row, err := b.rowOf(meta.ID)
		if err != nil {
			return nil, err
		}
		for _, raw := range row.candidates() {
			if gogitplumbing.ComputeHash(gogitplumbing.BlobObject, raw).String() == sha {
				b.lastSHA, b.lastBytes = sha, raw
				return raw, nil
			}
		}
	}
	if present {
		return nil, fmt.Errorf("object %s: %w", sha, ErrContentTampered)
	}
	return nil, ErrObjectNotFound
}

func (b *oldFileBytes) size(sha string) (int64, error) {
	raw, err := b.get(sha)
	return int64(len(raw)), err
}

func (b *oldFileBytes) put(string, []byte) error { return ErrRepositoryMustBeConverted }

func (b *oldFileBytes) stubSize(sha string) (int64, bool) {
	metas, err := b.metaOf(sha)
	if err != nil || len(metas) == 0 {
		return 0, false
	}
	var size int64
	for _, meta := range metas {
		if meta.HasBytes {
			return 0, false
		}
		size = max(size, meta.Size)
	}
	return size, sha != emptyBlobSHA
}

type oldFileStorage struct {
	*lazyStorage
	bytes *oldFileBytes
}

func (s *oldFileStorage) EncodedObject(kind gogitplumbing.ObjectType, hash gogitplumbing.Hash) (gogitplumbing.EncodedObject, error) {
	obj, err := s.lazyStorage.EncodedObject(kind, hash)
	if !errors.Is(err, gogitplumbing.ErrObjectNotFound) || (kind != gogitplumbing.BlobObject && kind != gogitplumbing.AnyObject) {
		return obj, err
	}
	if size, stub := s.bytes.stubSize(hash.String()); stub {
		return stubBlob{hash: hash, size: size}, nil
	}
	return nil, err
}

func (s *oldFileStorage) HasEncodedObject(hash gogitplumbing.Hash) error {
	err := s.lazyStorage.HasEncodedObject(hash)
	if _, stub := s.bytes.stubSize(hash.String()); err != nil && stub {
		return nil
	}
	return err
}

type stubBlob struct {
	hash gogitplumbing.Hash
	size int64
}

func (b stubBlob) Hash() gogitplumbing.Hash         { return b.hash }
func (b stubBlob) Type() gogitplumbing.ObjectType   { return gogitplumbing.BlobObject }
func (b stubBlob) SetType(gogitplumbing.ObjectType) {}
func (b stubBlob) Size() int64                      { return b.size }
func (b stubBlob) SetSize(int64)                    {}
func (b stubBlob) Writer() (io.WriteCloser, error)  { return nil, errors.New("stub blob is read only") }
func (b stubBlob) Reader() (io.ReadCloser, error)   { return io.NopCloser(bytes.NewReader(nil)), nil }

type oldFileSurvey struct {
	commits  []models.Commit
	treeSHAs []string
	blobs    []string
	stubs    []string
}

func (f *oldFile) survey(ctx context.Context) (oldFileSurvey, error) {
	var out oldFileSurvey
	m := f.manager
	var commits []models.Commit
	if err := f.db.WithContext(ctx).Table(m.tables.Commits).Where("NOT deleted").Order("committed_at DESC, id").Find(&commits).Error; err != nil {
		return out, err
	}
	seen := map[string]bool{}
	for _, c := range commits {
		if !seen[c.SHA] {
			seen[c.SHA] = true
			out.commits = append(out.commits, c)
		}
	}
	if err := f.db.WithContext(ctx).Table(m.tables.Trees).Where("NOT deleted").Distinct().Pluck("sha", &out.treeSHAs).Error; err != nil {
		return out, err
	}
	var blobs []string
	if err := f.db.WithContext(ctx).Table(m.tables.Blobs).Where("NOT deleted").Distinct().Order("sha").Pluck("sha", &blobs).Error; err != nil {
		return out, err
	}
	for _, sha := range blobs {
		if sha == emptyBlobSHA {
			continue
		}
		if _, stub := f.storage.bytes.stubSize(sha); stub {
			out.stubs = append(out.stubs, sha)
		} else {
			out.blobs = append(out.blobs, sha)
		}
	}
	return out, nil
}

func (f *oldFile) checkCommit(ctx context.Context, c models.Commit) error {
	_, ok, err := f.manager.storedCommitBytes(ctx, c.SHA)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if c.Data != "" {
		return fmt.Errorf("object %s: %w", c.SHA, ErrContentTampered)
	}
	return fmt.Errorf("object %s: %w", c.SHA, ErrObjectNotFound)
}

func (f *oldFile) checkTree(ctx context.Context, sha string) error {
	_, err := f.manager.storedTreeBytes(ctx, sha)
	switch {
	case errors.Is(err, ErrContentTampered):
		return fmt.Errorf("object %s: %w", sha, ErrContentTampered)
	case errors.Is(err, errTreeNotStored):
		return fmt.Errorf("object %s: %w", sha, ErrObjectNotFound)
	}
	return err
}

type oldFileFailure struct {
	SHA string
	Err error
}

func (f *oldFile) hashFailures(ctx context.Context, sv oldFileSurvey, sawBlob func(raw []byte)) ([]oldFileFailure, error) {
	var failed []oldFileFailure
	collect := func(sha string, err error) error {
		if errors.Is(err, ErrContentTampered) || errors.Is(err, ErrObjectNotFound) {
			failed = append(failed, oldFileFailure{SHA: sha, Err: err})
			return nil
		}
		return err
	}
	for _, c := range sv.commits {
		if err := collect(c.SHA, f.checkCommit(ctx, c)); err != nil {
			return nil, err
		}
	}
	for _, sha := range sv.treeSHAs {
		if err := collect(sha, f.checkTree(ctx, sha)); err != nil {
			return nil, err
		}
	}
	for _, sha := range sv.blobs {
		raw, err := f.storage.bytes.get(sha)
		if err == nil && sawBlob != nil {
			sawBlob(raw)
		}
		if err := collect(sha, err); err != nil {
			return nil, err
		}
	}
	return failed, nil
}

func (f *oldFile) defaultRepository(ctx context.Context) (models.Repository, error) {
	return f.manager.defaultRepositoryRow(ctx)
}
