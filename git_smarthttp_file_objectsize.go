package mwanachamagit

import (
	"bytes"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
)

const deltaHeaderBytes = 20

type objectSizeProbe struct {
	limit    int64
	written  int64
	head     []byte
	exceeded bool
}

func (p *objectSizeProbe) Write(data []byte) (int, error) {
	if room := deltaHeaderBytes - len(p.head); room > 0 {
		p.head = append(p.head, data[:min(room, len(data))]...)
	}
	p.written += int64(len(data))
	if p.written > p.limit {
		p.exceeded = true
		return 0, errObjectTooLarge
	}
	return len(data), nil
}

func deltaResultSize(head []byte) (int64, bool) {
	_, afterSource, ok := readSizeVarint(head)
	if !ok {
		return 0, false
	}
	size, _, ok := readSizeVarint(head[afterSource:])
	return size, ok
}

func readSizeVarint(data []byte) (value int64, consumed int, ok bool) {
	for shift, i := uint(0), 0; i < len(data); i++ {
		value |= int64(data[i]&0x7f) << shift
		shift += 7
		if data[i]&0x80 == 0 {
			return value, i + 1, true
		}
	}
	return 0, 0, false
}

func packHoldsObjectOver(pack []byte, limit int64) bool {
	scanner := packfile.NewScanner(bytes.NewReader(pack))
	_, count, err := scanner.Header()
	if err != nil {
		return false
	}
	for i := uint32(0); i < count; i++ {
		header, err := scanner.NextObjectHeader()
		if err != nil {
			return false
		}
		if !header.Type.IsDelta() && header.Length > limit {
			return true
		}
		probe := &objectSizeProbe{limit: limit}
		if _, _, err := scanner.NextObject(probe); err != nil {
			return probe.exceeded
		}
		if header.Type == plumbing.OFSDeltaObject || header.Type == plumbing.REFDeltaObject {
			if size, ok := deltaResultSize(probe.head); ok && size > limit {
				return true
			}
		}
	}
	return false
}
