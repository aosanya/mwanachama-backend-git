package mwanachamagit

import (
	"testing"
)

type historyCrash struct {
	copied    bool
	deleted   bool
	pending   bool
	vacuumDue bool
}

func crashMidMove(t *testing.T, crash historyCrash) (*historyFixture, map[string]string, historyRows, string) {
	t.Helper()
	f := newHistoryFixture(t)
	before := f.toolAnswers(t)
	rows := f.rowsOf(t, f.commits[:len(f.commits)-1]...)
	f.close(t)

	repoDB := historyOpenRaw(t, f.path, objectstoreModeReadWrite)
	path := f.createHistoryFile(t, repoDB, 1)
	copied := 0
	if crash.copied {
		copied = f.copyRowsInto(t, repoDB, path, rows)
	}
	if crash.deleted {
		f.deleteRowsFromRepo(t, repoDB, rows)
	}
	saveHistorySegment(t, repoDB, path, historySegment{number: 1, rowCount: copied, pending: crash.pending, vacuumDue: crash.vacuumDue})
	if err := repoDB.Close(); err != nil {
		t.Fatalf("close repository index: %v", err)
	}

	f.open(t)
	return f, before, rows, path
}

func requireNoneInRepo(t *testing.T, f *historyFixture, rows historyRows) {
	t.Helper()
	for table, n := range f.countInRepo(t, rows) {
		if n != 0 {
			t.Errorf("%d moved rows of %s still in the repository index after the open finished the move", n, table)
		}
	}
}

func TestHistoryCrash_AfterTheHistoryFileWasCommittedTheRepositoryReadsAndTheOpenDeletesTheCopies(t *testing.T) {
	f, before, rows, path := crashMidMove(t, historyCrash{copied: true, pending: true})

	requireSameAnswers(t, "after a crash with rows in both files", before, f.toolAnswers(t))
	requireNoneInRepo(t, f, rows)
	if pending, _ := f.segmentState(t, 1); pending != 0 {
		t.Errorf("pending = %d after the open, want 0", pending)
	}
	if n := countRowsInFile(t, path, f); n == 0 {
		t.Errorf("the history file lost its rows when the open finished the move")
	}
}

func TestHistoryCrash_AfterTheRowsLeftTheRepositoryButBeforeVacuumTheRepositoryReadsAndTheOpenVacuums(t *testing.T) {
	f, before, _, _ := crashMidMove(t, historyCrash{copied: true, deleted: true, vacuumDue: true})

	requireSameAnswers(t, "after a crash before VACUUM", before, f.toolAnswers(t))
	if _, vacuumDue := f.segmentState(t, 1); vacuumDue != 0 {
		t.Errorf("vacuum_due = %d after the open, want 0", vacuumDue)
	}
	var free int
	if err := f.rf.sql.QueryRow("PRAGMA main.freelist_count").Scan(&free); err != nil {
		t.Fatalf("freelist_count: %v", err)
	}
	if free != 0 {
		t.Errorf("%d free pages after the open finished the move, want 0", free)
	}
}

func TestHistoryCrash_BeforeAnyRowWasCopiedTheRepositoryReadsAndTheOpenClearsPending(t *testing.T) {
	f, before, rows, _ := crashMidMove(t, historyCrash{pending: true})

	requireSameAnswers(t, "after a crash before the copy", before, f.toolAnswers(t))
	if pending, _ := f.segmentState(t, 1); pending != 0 {
		t.Errorf("pending = %d after the open, want 0", pending)
	}
	counts := f.countInRepo(t, rows)
	for _, table := range []string{f.tables.Commits, f.tables.Trees, f.tables.TreeBlobs} {
		if counts[table] == 0 {
			t.Errorf("rows of %s were deleted from the repository index although the history file holds none", table)
		}
	}
}

func TestHistoryCrash_RowsOnlyInAHistoryFileAreReadAfterAReopen(t *testing.T) {
	f, before, _, _ := crashMidMove(t, historyCrash{copied: true, deleted: true})

	requireSameAnswers(t, "rows only in a history file", before, f.toolAnswers(t))
	f.reopen(t)
	requireSameAnswers(t, "rows only in a history file after a second reopen", before, f.toolAnswers(t))
}
