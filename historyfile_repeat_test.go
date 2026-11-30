package mwanachamagit

import (
	"context"
	"fmt"
	"testing"
)

const (
	historyUnmovableOverBytes = 31_000_000
	historyRepeatWrites       = 10
	historyNewMovableBytes    = 2_500_000
	historyFewMovableBytes    = 800_000
)

func (f *historyFixture) fillWithRowsTheMoveCannotTake(t *testing.T) {
	t.Helper()
	if _, err := f.rf.sql.Exec("CREATE TABLE unmovable (data BLOB)"); err != nil {
		t.Fatalf("create unmovable: %v", err)
	}
	for f.databaseBytes(t) < historyUnmovableOverBytes {
		if _, err := f.rf.sql.Exec("INSERT INTO unmovable (data) VALUES (zeroblob(500000))"); err != nil {
			t.Fatalf("fill unmovable: %v", err)
		}
	}
}

func (f *historyFixture) writeRanAMove(t *testing.T, i int) bool {
	t.Helper()
	if _, err := f.rf.sql.Exec("DROP TABLE IF EXISTS temp.protected_commits"); err != nil {
		t.Fatalf("clear move mark: %v", err)
	}
	writeFeatureFiles(t, f.rf, f.trigger.ID, []featureFile{{Path: fmt.Sprintf("r%02d.txt", i), Content: "r\n"}})
	var n int
	if err := f.rf.sql.QueryRow("SELECT count(*) FROM sqlite_temp_master WHERE name = 'protected_commits'").Scan(&n); err != nil {
		t.Fatalf("read move mark: %v", err)
	}
	return n > 0
}

func TestHistoryRepeat_ARepositoryThatCannotShrinkDoesNotRunTheMoveOnEveryWrite(t *testing.T) {
	f := newHistoryFixture(t)
	f.fillWithRowsTheMoveCannotTake(t)
	if _, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "first.txt", Content: "first\n"}); err != nil {
		t.Fatalf("first write over the mark: %v", err)
	}
	if size := f.databaseBytes(t); size < historyMoveAtBytes {
		t.Fatalf("repository shrank to %d bytes, the fill was movable", size)
	}

	ran := 0
	for i := 0; i < historyRepeatWrites; i++ {
		if f.writeRanAMove(t, i) {
			ran++
		}
	}

	if ran > 1 {
		t.Errorf("%d of %d small writes ran the move again although it cannot get under the mark, want at most 1", ran, historyRepeatWrites)
	}
}

func (f *historyFixture) stayOverTheMark(t *testing.T) {
	t.Helper()
	f.fillWithRowsTheMoveCannotTake(t)
	writeFeatureFiles(t, f.rf, f.trigger.ID, []featureFile{{Path: "first.txt", Content: "first\n"}})
	if size := f.databaseBytes(t); size < historyMoveAtBytes {
		t.Fatalf("repository shrank to %d bytes, the fill was movable", size)
	}
}

func (f *historyFixture) requireFillerMoved(t *testing.T) {
	t.Helper()
	if n := f.fillerLinkCount(t); n != 0 {
		t.Errorf("%d rows the move can take are still in place", n)
	}
}

func TestHistoryRepeat_TheMoveRunsAgainOnceEnoughRowsItCanTakeAppear(t *testing.T) {
	f := newHistoryFixture(t)
	f.stayOverTheMark(t)
	if f.writeRanAMove(t, 0) {
		t.Errorf("a write with nothing new ran the move")
	}
	f.fillTo(t, f.databaseBytes(t)+historyNewMovableBytes)

	if !f.writeRanAMove(t, 1) {
		t.Errorf("the move did not run after %d bytes of rows it can take", historyNewMovableBytes)
	}
	f.requireFillerMoved(t)
}

func TestHistoryRepeat_AWriteRefusedAsFullRunsTheMoveEvenAfterOneThatStayedOver(t *testing.T) {
	f := newHistoryFixture(t)
	f.stayOverTheMark(t)
	f.fillTo(t, f.databaseBytes(t)+historyFewMovableBytes)
	f.capPagesAt(t, 0)

	_, err := f.rf.WriteFile(context.Background(), WriteFileRequest{BranchID: f.trigger.ID, Path: "d.txt", Content: "delta\n", Message: historyBigMessage()})

	if err != nil {
		t.Fatalf("a write at the cap answered %v, want it taken after the move", err)
	}
	f.requireFillerMoved(t)
}

func TestHistoryRepeat_TheNextCrossingOfTheMarkRunsTheMoveOnceTheRepositoryHasBeenUnderIt(t *testing.T) {
	f := newHistoryFixture(t)
	f.stayOverTheMark(t)
	for _, statement := range []string{"DELETE FROM unmovable", "VACUUM"} {
		if _, err := f.rf.sql.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if f.writeRanAMove(t, 0) {
		t.Errorf("a write under the mark ran the move")
	}
	f.fillTo(t, historyFillOverBytes)

	if !f.writeRanAMove(t, 1) {
		t.Errorf("the move did not run when the mark was crossed again")
	}
}
