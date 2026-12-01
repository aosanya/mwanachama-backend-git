package mwanachamagit

import (
	"fmt"
	"strings"
)

const (
	patchContext       = 3
	lineTableCellsMost = 4_000_000
	noNewlineMark      = "\n\\ No newline at end of file"
)

type lineOp struct {
	kind byte
	text string
}

func patchLines(text string) []string {
	lines, newline := splitLines(text)
	if len(lines) > 0 && !newline {
		lines[len(lines)-1] += noNewlineMark
	}
	return lines
}

func lineOpsOf(before, after string) []lineOp {
	a, b := patchLines(before), patchLines(after)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	ops := make([]lineOp, 0, len(a)+len(b))
	for _, line := range a[:head] {
		ops = append(ops, lineOp{' ', line})
	}
	ops = append(ops, middleOps(a[head:len(a)-tail], b[head:len(b)-tail])...)
	for _, line := range a[len(a)-tail:] {
		ops = append(ops, lineOp{' ', line})
	}
	return ops
}

func middleOps(a, b []string) []lineOp {
	var ops []lineOp
	if len(a)*len(b) > lineTableCellsMost {
		for _, line := range a {
			ops = append(ops, lineOp{'-', line})
		}
		for _, line := range b {
			ops = append(ops, lineOp{'+', line})
		}
		return ops
	}
	table := lcsTable(a, b)
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, lineOp{' ', a[i]})
			i++
			j++
		case i < len(a) && (j == len(b) || table[i+1][j] >= table[i][j+1]):
			ops = append(ops, lineOp{'-', a[i]})
			i++
		default:
			ops = append(ops, lineOp{'+', b[j]})
			j++
		}
	}
	return ops
}

func countLineOps(ops []lineOp) (added, removed int) {
	for _, op := range ops {
		switch op.kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return added, removed
}

func unifiedPatch(path string, beforePresent, afterPresent bool, ops []lineOp) string {
	oldName, newName := "a/"+path, "b/"+path
	if !beforePresent {
		oldName = "/dev/null"
	}
	if !afterPresent {
		newName = "/dev/null"
	}
	var b strings.Builder
	for _, hunk := range hunksOf(ops) {
		b.WriteString(hunk)
	}
	if b.Len() == 0 {
		return ""
	}
	return "--- " + oldName + "\n+++ " + newName + "\n" + b.String()
}

func hunksOf(ops []lineOp) []string {
	oldAt := make([]int, len(ops)+1)
	newAt := make([]int, len(ops)+1)
	for k, op := range ops {
		oldAt[k+1], newAt[k+1] = oldAt[k], newAt[k]
		if op.kind != '+' {
			oldAt[k+1]++
		}
		if op.kind != '-' {
			newAt[k+1]++
		}
	}
	var hunks []string
	for k := 0; k < len(ops); {
		if ops[k].kind == ' ' {
			k++
			continue
		}
		start := max(0, k-patchContext)
		end := lastChangeNear(ops, k)
		stop := min(len(ops), end+1+patchContext)
		hunks = append(hunks, hunkText(ops[start:stop], oldAt[start], newAt[start], oldAt[stop]-oldAt[start], newAt[stop]-newAt[start]))
		k = stop
	}
	return hunks
}

func lastChangeNear(ops []lineOp, end int) int {
	for {
		next := end + 1
		for next < len(ops) && ops[next].kind == ' ' {
			next++
		}
		if next >= len(ops) || next-end-1 > 2*patchContext {
			return end
		}
		end = next
	}
}

func hunkText(ops []lineOp, oldBefore, newBefore, oldCount, newCount int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "@@ -%s +%s @@\n", hunkRange(oldBefore, oldCount), hunkRange(newBefore, newCount))
	for _, op := range ops {
		b.WriteByte(op.kind)
		b.WriteString(op.text)
		b.WriteByte('\n')
	}
	return b.String()
}

func hunkRange(before, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", before)
	case 1:
		return fmt.Sprintf("%d", before+1)
	default:
		return fmt.Sprintf("%d,%d", before+1, count)
	}
}
