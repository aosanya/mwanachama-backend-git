package mwanachamagit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type treeEntryRow struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
}

func parseTreeMode(spelled string) (filemode.FileMode, error) {
	mode, err := strconv.ParseUint(spelled, 8, 32)
	if err != nil {
		return filemode.Empty, fmt.Errorf("tree entry mode %q: %w", spelled, err)
	}
	return filemode.FileMode(mode), nil
}

func spelledTreeMode(mode filemode.FileMode) string {
	return fmt.Sprintf("%06o", uint32(mode))
}

func treeEntriesJSON(entries []object.TreeEntry) (string, error) {
	rows := make([]treeEntryRow, len(entries))
	for i, e := range entries {
		rows[i] = treeEntryRow{Name: e.Name, Mode: spelledTreeMode(e.Mode), SHA: e.Hash.String()}
	}
	out, err := json.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("encode tree entries: %w", err)
	}
	return string(out), nil
}

func parseTreeEntries(stored string) ([]object.TreeEntry, error) {
	var rows []treeEntryRow
	if err := json.Unmarshal([]byte(stored), &rows); err != nil {
		return nil, fmt.Errorf("decode tree entries: %w", err)
	}
	entries := make([]object.TreeEntry, len(rows))
	for i, row := range rows {
		mode, err := parseTreeMode(row.Mode)
		if err != nil {
			return nil, err
		}
		if !plumbing.IsHash(row.SHA) {
			return nil, fmt.Errorf("tree entry %q names %q, which is not a hash", row.Name, row.SHA)
		}
		entries[i] = object.TreeEntry{Name: row.Name, Mode: mode, Hash: plumbing.NewHash(row.SHA)}
	}
	return entries, nil
}

func encodedTreeEntries(entries []object.TreeEntry) []byte {
	var raw bytes.Buffer
	for _, e := range entries {
		fmt.Fprintf(&raw, "%o %s", uint32(e.Mode), e.Name)
		raw.WriteByte(0)
		raw.Write(e.Hash[:])
	}
	return raw.Bytes()
}

func treeHashOf(raw []byte) plumbing.Hash {
	return plumbing.ComputeHash(plumbing.TreeObject, raw)
}

func treeRegenerates(sha string, entries []object.TreeEntry) bool {
	return treeHashOf(encodedTreeEntries(entries)).String() == sha
}

func treeEntriesOfRaw(raw []byte) ([]object.TreeEntry, error) {
	obj := &plumbing.MemoryObject{}
	obj.SetType(plumbing.TreeObject)
	if _, err := obj.Write(raw); err != nil {
		return nil, err
	}
	var tree object.Tree
	if err := tree.Decode(obj); err != nil {
		return nil, fmt.Errorf("decode tree: %w", err)
	}
	return tree.Entries, nil
}

func rawObjectBytes(obj plumbing.EncodedObject) ([]byte, error) {
	reader, err := obj.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func gitTreeOrderName(e object.TreeEntry) string {
	if e.Mode == filemode.Dir {
		return e.Name + "/"
	}
	return e.Name
}

func sortInGitTreeOrder(entries []object.TreeEntry) {
	sort.Slice(entries, func(i, j int) bool { return gitTreeOrderName(entries[i]) < gitTreeOrderName(entries[j]) })
}
