package mwanachamagit

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
)

const (
	deltaUnit          = "# widgets\n"
	deltaUnitCount     = 4000000
	deltaCopyOpcode    = 0x90
	packObjectCommit   = 1
	packObjectTree     = 2
	packObjectBlob     = 3
	packObjectRefDelta = 7
)

type growthPush struct {
	commit plumbing.Hash
	pack   []byte
}

func sizeVarint(n int) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n == 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func repeatedCopyDelta(sourceSize, copies int) []byte {
	delta := append(sizeVarint(sourceSize), sizeVarint(sourceSize*copies)...)
	for i := 0; i < copies; i++ {
		delta = append(delta, deltaCopyOpcode, byte(sourceSize))
	}
	return delta
}

func packObjectHeader(kind, size int) []byte {
	first := byte(kind<<4) | byte(size&0x0f)
	size >>= 4
	if size == 0 {
		return []byte{first}
	}
	out := []byte{first | 0x80}
	return append(out, sizeVarint(size)...)
}

func deflated(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(raw); err != nil {
		t.Fatalf("deflate: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("deflate close: %v", err)
	}
	return buf.Bytes()
}

func encodedRaw(t *testing.T, encode func(plumbing.EncodedObject) error) []byte {
	t.Helper()
	obj := &plumbing.MemoryObject{}
	if err := encode(obj); err != nil {
		t.Fatalf("encode: %v", err)
	}
	r, err := obj.Reader()
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return raw
}

func newGrowthPush(t *testing.T, parentSHA string) growthPush {
	t.Helper()
	return newGrowthPushOf(t, parentSHA, false)
}

func newSelfContainedGrowthPush(t *testing.T, parentSHA string) growthPush {
	t.Helper()
	return newGrowthPushOf(t, parentSHA, true)
}

func newGrowthPushOf(t *testing.T, parentSHA string, carryBase bool) growthPush {
	t.Helper()
	baseSHA := plumbing.ComputeHash(plumbing.BlobObject, []byte(deltaUnit))
	grown := bytes.Repeat([]byte(deltaUnit), deltaUnitCount)
	grownSHA := plumbing.ComputeHash(plumbing.BlobObject, grown)

	tree := &object.Tree{Entries: []object.TreeEntry{{Name: "huge.txt", Mode: filemode.Regular, Hash: grownSHA}}}
	treeRaw := encodedRaw(t, tree.Encode)
	treeHash := plumbing.ComputeHash(plumbing.TreeObject, treeRaw)

	signature := object.Signature{Name: "grower", Email: "grower@example.com", When: time.Unix(1700000000, 0).UTC()}
	commit := &object.Commit{
		Author: signature, Committer: signature, Message: "grow\n",
		TreeHash: treeHash, ParentHashes: []plumbing.Hash{plumbing.NewHash(parentSHA)},
	}
	commitRaw := encodedRaw(t, commit.Encode)
	commitHash := plumbing.ComputeHash(plumbing.CommitObject, commitRaw)

	delta := repeatedCopyDelta(len(deltaUnit), deltaUnitCount)
	var pack bytes.Buffer
	pack.WriteString("PACK")
	objects := byte(3)
	if carryBase {
		objects++
	}
	pack.Write([]byte{0, 0, 0, 2, 0, 0, 0, objects})
	if carryBase {
		pack.Write(packObjectHeader(packObjectBlob, len(deltaUnit)))
		pack.Write(deflated(t, []byte(deltaUnit)))
	}
	pack.Write(packObjectHeader(packObjectCommit, len(commitRaw)))
	pack.Write(deflated(t, commitRaw))
	pack.Write(packObjectHeader(packObjectTree, len(treeRaw)))
	pack.Write(deflated(t, treeRaw))
	pack.Write(packObjectHeader(packObjectRefDelta, len(delta)))
	pack.Write(baseSHA[:])
	pack.Write(deflated(t, delta))
	trailer := sha1.Sum(pack.Bytes())
	pack.Write(trailer[:])
	return growthPush{commit: commitHash, pack: pack.Bytes()}
}

func sendRawPack(t *testing.T, url string, tip plumbing.Hash, pack []byte) map[string]string {
	t.Helper()
	req := packp.NewReferenceUpdateRequest()
	req.Capabilities.Set("report-status")
	req.Commands = []*packp.Command{{Name: "refs/heads/grow", Old: plumbing.ZeroHash, New: tip}}
	req.Packfile = io.NopCloser(bytes.NewReader(pack))
	var body bytes.Buffer
	if err := req.Encode(&body); err != nil {
		t.Fatalf("encode request: %v", err)
	}
	resp, err := http.Post(url+"/git-receive-pack", "application/x-git-receive-pack-request", &body)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	return reportStatuses(t, resp.StatusCode, resp.Status, resp.Body)
}
