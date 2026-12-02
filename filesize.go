package mwanachamagit

import (
	"encoding/base64"
	"fmt"
)

const (
	defaultMaxFileBytes = 32 << 20
	defaultMaxPushBytes = 32 << 20
	bytesPerMiB         = 1 << 20
)

type Option func(*gitManager)

func WithMaxFileSize(bytes int64) Option {
	return func(m *gitManager) { m.maxFile = bytes }
}

func WithMaxPushSize(bytes int64) Option {
	return func(m *gitManager) { m.maxPush = bytes }
}

func WithDirectPushRepositories(names ...string) Option {
	return func(m *gitManager) { m.directPush = append([]string(nil), names...) }
}

func (m *gitManager) fileLimit() int64 {
	if m.maxFile > 0 {
		return m.maxFile
	}
	return defaultMaxFileBytes
}

func (m *gitManager) pushLimit() int64 {
	if m.maxPush > 0 {
		return m.maxPush
	}
	return defaultMaxPushBytes
}

func sizeLabel(limit int64) string {
	if limit%bytesPerMiB == 0 {
		return fmt.Sprintf("%d MiB", limit/bytesPerMiB)
	}
	return fmt.Sprintf("%d byte", limit)
}

func pushTooLargeMessage(limit int64) string {
	return fmt.Sprintf("this push is over the %s limit; push fewer files at a time", sizeLabel(limit))
}

func fileTooLargeError(path string, limit int64) error {
	return fmt.Errorf("%w: %s is over the %s limit", ErrFileTooLarge, path, sizeLabel(limit))
}

func fileInPushTooLargeMessage(limit int64) string {
	return fmt.Sprintf("a file in this push is over the %s limit; push smaller files", sizeLabel(limit))
}

func (m *gitManager) checkFileSize(req WriteFileRequest) error {
	if contentSize(req) > m.fileLimit() {
		return fileTooLargeError(req.Path, m.fileLimit())
	}
	return nil
}

func contentSize(req WriteFileRequest) int64 {
	if req.Encoding == "base64" {
		if raw, err := base64.StdEncoding.DecodeString(req.Content); err == nil {
			return int64(len(raw))
		}
	}
	return int64(len(req.Content))
}
