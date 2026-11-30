package mwanachamagit

import (
	"testing"
)

const historyManyFiles = 12

func spreadOverTwelveHistoryFiles(t *testing.T) (*historyFixture, map[string]string, map[string]string) {
	t.Helper()
	transportRequireGit(t)
	f := newHistoryFixture(t)
	before := f.toolAnswers(t)
	cloneBefore := historyCloneAnswers(t, f.serve(t), f.commits)
	oldest := f.rowsOf(t, f.commits[0])
	rest := f.rowsOf(t, f.commits[1:len(f.commits)-1]...)
	f.close(t)

	repoDB := historyOpenRaw(t, f.path, objectstoreModeReadWrite)
	for number := 1; number <= historyManyFiles; number++ {
		path := f.createHistoryFile(t, repoDB, number)
		copied := 0
		switch number {
		case 1:
			copied = f.copyRowsInto(t, repoDB, path, oldest)
		case historyManyFiles:
			copied = f.copyRowsInto(t, repoDB, path, rest)
		}
		saveHistorySegment(t, repoDB, path, historySegment{number: number, rowCount: copied, sealed: number < historyManyFiles})
	}
	f.deleteRowsFromRepo(t, repoDB, oldest)
	f.deleteRowsFromRepo(t, repoDB, rest)
	if _, err := repoDB.Exec("VACUUM"); err != nil {
		t.Fatalf("VACUUM: %v", err)
	}
	if err := repoDB.Close(); err != nil {
		t.Fatalf("close repository index: %v", err)
	}
	f.open(t)
	return f, before, cloneBefore
}

func TestHistoryManyFiles_ARowInTheTwelfthHistoryFileIsFoundByKey(t *testing.T) {
	f, before, _ := spreadOverTwelveHistoryFiles(t)
	after := f.toolAnswers(t)

	for _, key := range []string{"diff 2..5", "diff 3..4", "read early a.txt", "read early b.txt", "list early", "diff early..main"} {
		if after[key] != before[key] {
			t.Errorf("%s with its rows in history file %d = %s, want %s", key, historyManyFiles, after[key], before[key])
		}
	}
}

func TestHistoryManyFiles_AnAncestryWalkCrossesFromTheTwelfthHistoryFileToTheFirst(t *testing.T) {
	f, before, _ := spreadOverTwelveHistoryFiles(t)
	after := f.toolAnswers(t)

	for _, key := range []string{"log main", "log early", "log a.txt main", "diff 1..5", "diff 1..2"} {
		if after[key] != before[key] {
			t.Errorf("%s across history files 12 and 1 = %s, want %s", key, after[key], before[key])
		}
	}
}

func TestHistoryManyFiles_EveryAnswerAndACloneAreAsBeforeWithTwelveHistoryFiles(t *testing.T) {
	f, before, cloneBefore := spreadOverTwelveHistoryFiles(t)

	requireSameAnswers(t, "with twelve history files", before, f.toolAnswers(t))
	requireSameAnswers(t, "clone with twelve history files", cloneBefore, historyCloneAnswers(t, f.serve(t), f.commits))
}
