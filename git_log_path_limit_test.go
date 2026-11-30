package mwanachamagit

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestLog_APathHistoryWithALimitAnswersAsManyEntriesAsGitLogDoes(t *testing.T) {
	s := newFileGitServer(t)
	ctx := context.Background()
	for round := 1; round <= 6; round++ {
		for _, file := range []string{"busy.txt", "other.txt", "another.txt"} {
			content := fmt.Sprintf("%s round %d\n", file, round)
			if _, err := s.rf.WriteFile(ctx, WriteFileRequest{BranchID: s.main, Path: file, Content: content}); err != nil {
				t.Fatalf("WriteFile %s: %v", file, err)
			}
		}
	}
	work := s.clone(t)

	for _, limit := range []int{1, 2, 3, 5, 6, 8} {
		want := strings.Fields(transportGit(t, work, "log", "-n", fmt.Sprint(limit), "--format=%H", "--", "busy.txt"))
		entries, err := s.rf.Log(ctx, s.main, LogFilter{Path: "busy.txt", Limit: limit})
		if err != nil {
			t.Fatalf("Log limit %d: %v", limit, err)
		}
		got := make([]string, 0, len(entries))
		for _, entry := range entries {
			got = append(got, entry.SHA)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Log of busy.txt with limit %d = %d entries %v, git log -n %d -- busy.txt = %d entries %v", limit, len(got), got, limit, len(want), want)
		}
	}
}
