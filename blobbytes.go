package mwanachamagit

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/aosanya/mwanachama-backend-git/models"
)

const (
	blobKind       = "blob"
	encodingUTF8   = "utf-8"
	encodingBase64 = "base64"
)

type blobBytes interface {
	put(sha string, raw []byte) error
	get(sha string) ([]byte, error)
	size(sha string) (int64, error)
}

type objectBlobBytes struct{ store *ObjectStore }

func (b objectBlobBytes) put(sha string, raw []byte) error {
	return b.store.Put(sha, blobKind, raw)
}

func (b objectBlobBytes) get(sha string) ([]byte, error) {
	found, err := b.store.Get(sha)
	return found.Data, err
}

func (b objectBlobBytes) size(sha string) (int64, error) {
	return b.store.Size(sha)
}

type unconvertedBlobBytes struct{}

func (unconvertedBlobBytes) put(string, []byte) error { return ErrRepositoryMustBeConverted }

func (unconvertedBlobBytes) get(string) ([]byte, error) { return nil, ErrRepositoryMustBeConverted }

func (unconvertedBlobBytes) size(string) (int64, error) { return 0, ErrRepositoryMustBeConverted }

func withBlobBytes(store blobBytes) Option {
	return func(m *gitManager) { m.blobBytes = store }
}

func (m *gitManager) keepsBytesInObjects() bool { return m.blobBytes != nil }

func (m *gitManager) storeBlobBytes(row *models.Blob, raw []byte) error {
	if !m.keepsBytesInObjects() {
		row.Content = string(raw)
		row.Data = base64.StdEncoding.EncodeToString(raw)
		return nil
	}
	return m.putBlobBytes(row.SHA, raw)
}

func (m *gitManager) putBlobBytes(sha string, raw []byte) error {
	if err := m.blobBytes.put(sha, raw); err != nil {
		return fmt.Errorf("store bytes of %s: %w", shortSHA(sha), err)
	}
	return nil
}

func (m *gitManager) fillBlobContent(blob *models.Blob) error {
	if !m.keepsBytesInObjects() || blob.Content != "" {
		return nil
	}
	raw, err := m.blobBytes.get(blob.SHA)
	if errors.Is(err, ErrObjectNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	blob.Content, blob.Encoding = contentOfBlobBytes(raw, blob.Encoding)
	return nil
}

func (m *gitManager) fillBlobContents(blobs []models.Blob) error {
	for i := range blobs {
		if err := m.fillBlobContent(&blobs[i]); err != nil {
			return err
		}
	}
	return nil
}

func contentOfBlobBytes(raw []byte, encoding string) (content, resolved string) {
	if !isBinaryBytes(raw) {
		if encoding == encodingBase64 {
			return string(raw), encodingBase64
		}
		return string(raw), encodingUTF8
	}
	return base64.StdEncoding.EncodeToString(raw), encodingBase64
}

func isBinaryBytes(raw []byte) bool {
	return bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw)
}
