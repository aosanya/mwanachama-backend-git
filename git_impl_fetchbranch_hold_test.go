package mwanachamagit

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	heldFetchCommits = 3000
	heldFetchFiles   = 400
	heldFetchMaxWait = 2 * time.Second
)

func fastImportStream(commits, files int) []byte {
	var b bytes.Buffer
	for c := 0; c < commits; c++ {
		message := fmt.Sprintf("commit %d", c)
		fmt.Fprintf(&b, "commit refs/heads/big\ncommitter T <t@example.com> %d +0000\ndata %d\n%s\n", 1700000000+c, len(message), message)
		if c == 0 {
			b.WriteString("from refs/heads/main\n")
			for f := 0; f < files; f++ {
				content := fmt.Sprintf("file %d\n", f)
				fmt.Fprintf(&b, "M 100644 inline dir%d/f%d.txt\ndata %d\n%s\n", f%20, f, len(content), content)
			}
		}
		content := fmt.Sprintf("change %d\n", c)
		fmt.Fprintf(&b, "M 100644 inline dir0/f0.txt\ndata %d\n%s\n", len(content), content)
	}
	return b.Bytes()
}

type probeFigures struct {
	name     string
	answered atomic.Int64
	failed   atomic.Int64
	slowest  atomic.Int64
}

func (p *probeFigures) note(d time.Duration, err error) {
	p.answered.Add(1)
	if err != nil {
		p.failed.Add(1)
	}
	for {
		old := p.slowest.Load()
		if int64(d) <= old || p.slowest.CompareAndSwap(old, int64(d)) {
			return
		}
	}
}

func runProbe(stop <-chan struct{}, wg *sync.WaitGroup, figures *probeFigures, do func(i int) error) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			start := time.Now()
			err := do(i)
			figures.note(time.Since(start), err)
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func TestWhileALargeFetchIsRecordedReadsSavesAndStatusChecksStillAnswer(t *testing.T) {
	keepCloneCopiesApart(t)
	src := newTransportSource(t)
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = src.BareDir
	cmd.Stdin = bytes.NewReader(fastImportStream(heldFetchCommits, heldFetchFiles))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fast-import: %v\n%s", err, out)
	}
	f := importedHistoryFixture(t, src)
	ctx := context.Background()
	big, err := f.rf.GetBranchByName(ctx, f.repoID, "big")
	if err != nil {
		t.Fatalf("GetBranchByName big: %v", err)
	}
	status, read, save := &probeFigures{name: "status check"}, &probeFigures{name: "read"}, &probeFigures{name: "save"}
	stop := make(chan struct{})
	var probes sync.WaitGroup

	started := time.Now()
	job, err := f.rf.FetchBranch(ctx, FetchBranchRequest{RepoID: f.repoID, BranchID: big.ID})
	if err != nil {
		t.Fatalf("FetchBranch: %v", err)
	}
	runProbe(stop, &probes, status, func(int) error { _, err := f.rf.GetFetchBranchStatus(ctx, job.ID); return err })
	runProbe(stop, &probes, read, func(int) error { _, err := f.rf.ReadFile(ctx, f.main.ID, "n.txt"); return err })
	runProbe(stop, &probes, save, func(i int) error {
		_, err := f.rf.WriteFile(ctx, WriteFileRequest{BranchID: f.main.ID, Path: "s.txt", Content: fmt.Sprintf("%d\n", i), Message: "save"})
		return err
	})
	final := waitFetchJobDone(t, f.rf, job.ID)
	close(stop)
	probes.Wait()

	if final.Status != fetchJobStatusCompleted {
		t.Fatalf("fetch status = %q (%s), want completed", final.Status, final.ErrorMessage)
	}
	t.Logf("fetch of %d commits and %d files took %s", heldFetchCommits, heldFetchFiles, time.Since(started))
	for _, p := range []*probeFigures{status, read, save} {
		slowest := time.Duration(p.slowest.Load())
		t.Logf("%s: %d answered, %d failed, slowest %s", p.name, p.answered.Load(), p.failed.Load(), slowest)
		if p.answered.Load() == 0 || p.failed.Load() != 0 || slowest > heldFetchMaxWait {
			t.Errorf("%s during the fetch: %d answered, %d failed, slowest %s, want every one answered within %s", p.name, p.answered.Load(), p.failed.Load(), slowest, heldFetchMaxWait)
		}
	}
}
