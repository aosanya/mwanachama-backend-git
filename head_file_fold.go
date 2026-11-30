package mwanachamagit

import (
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	headFoldPageRows    = 300
	headFoldVersion     = 2
	headFoldVersionText = "2"
)

var foldCasers = sync.Pool{New: func() any {
	caser := cases.Fold()
	return &caser
}}

func foldPath(path string) string {
	if isASCII(path) {
		return strings.ToLower(path)
	}
	caser := foldCasers.Get().(*cases.Caser)
	defer foldCasers.Put(caser)
	caser.Reset()
	return caser.String(norm.NFC.String(path))
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func foldedFolders(folders []string) ([]string, bool) {
	kept := make([]string, 0, len(folders))
	for _, folder := range folders {
		folded := foldPath(folder)
		if folded == "" {
			return nil, true
		}
		kept = append(kept, folded)
	}
	slices.Sort(kept)
	outermost := kept[:0]
	for _, prefix := range kept {
		if len(outermost) > 0 && strings.HasPrefix(prefix, outermost[len(outermost)-1]) {
			continue
		}
		outermost = append(outermost, prefix)
	}
	return outermost, false
}

func foldedFolderTest(column string, folders []string) (string, []any, bool) {
	prefixes, everything := foldedFolders(folders)
	if everything || len(prefixes) == 0 {
		return "", nil, false
	}
	var ranges []string
	var args []any
	for _, prefix := range prefixes {
		if upper, bounded := prefixUpperBound(prefix); bounded {
			ranges = append(ranges, "("+column+" >= ? AND "+column+" < ?)")
			args = append(args, prefix, upper)
			continue
		}
		ranges = append(ranges, column+" >= ?")
		args = append(args, prefix)
	}
	return "(" + strings.Join(ranges, " OR ") + ")", args, true
}

func prefixUpperBound(prefix string) (string, bool) {
	bound := []byte(prefix)
	for len(bound) > 0 && bound[len(bound)-1] == 0xFF {
		bound = bound[:len(bound)-1]
	}
	if len(bound) == 0 {
		return "", false
	}
	bound[len(bound)-1]++
	return string(bound), true
}

func (h headFiles) blobIDsUnder(folders []string) []string {
	prefixes, everything := foldedFolders(folders)
	if everything || len(prefixes) == 0 {
		return h.blobIDs()
	}
	ids := make([]string, 0, len(h.blobs))
	for _, b := range h.blobs {
		if b.ID == "" {
			continue
		}
		folded := foldPath(b.Path)
		if slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(folded, prefix) }) {
			ids = append(ids, b.ID)
		}
	}
	return ids
}
