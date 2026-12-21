package runner

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// D93 (task #1497): the concurrent_writer decision of a worker run, through the runner with a fake /proc.

type cwLog struct {
	mu    sync.Mutex
	calls []string
	hits  [][]claudecode.HolderHit
}

func (l *cwLog) record(session, exec string, hits []claudecode.HolderHit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, session+" "+exec)
	l.hits = append(l.hits, append([]claudecode.HolderHit(nil), hits...))
}

func newD93Harness(t *testing.T, w *workerWorld, proc *procTable, clk *clockBox, log *cwLog) *s3Harness {
	t.Helper()
	d := filepath.Join(w.rootB, "repo")
	h := &s3Harness{proc: proc, now: clk, d: d}
	h.tr = w.workerSession(t, "wb", d, workerUUID)
	w.record(t, workerUUID)
	h.workerHarness = newWorkerHarness(t, w, func(wr *claudecode.WorkerRuntime) {
		wr.Holders = &claudecode.HolderScan{FS: proc, UID: uint32(os.Getuid()), Families: []string{"/usr/local/libexec"}, Now: clk.Now}
		wr.HolderTick = 20 * time.Millisecond
	}, func(c *Config) { c.Now = clk.Now; c.OnConcurrentWriter = log.record })
	return h
}

// startD93Run starts a worker run whose child answers SIGINT like the real CLI, and returns the execution id and the child.
func startD93Run(t *testing.T, h *s3Harness, key string) (string, *fakeChild) {
	t.Helper()
	h.setMtime(t, time.Hour)
	x, _, err := h.send(workerUUID, "work", key)
	if err != nil {
		t.Fatal(err)
	}
	child := h.sp.child(t, h.d)
	child.onSignal = func(c *fakeChild, sig Signal) {
		if sig == SigInt {
			c.emit(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":1,"session_id":"` + workerUUID + `","terminal_reason":"aborted_streaming","total_cost_usd":0,"permission_denials":[]}`)
			c.finish(Exit{Code: 0})
		}
	}
	child.emit(workerInit(workerUUID, h.d))
	h.proc.set(child.pid, holderAt(h.d)) // Cirak's own child is in the process table and never a holder
	return x.ID, child
}

// Item 1: the interrupt record names the tripping process (pid, comm, reason) and the runner hands the same list to its one log line.
func TestTheConcurrentWriterInterruptNamesTheTrippingProcess(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	log := &cwLog{}
	h := newD93Harness(t, w, proc, &clockBox{t: time.Now()}, log)
	id, _ := startD93Run(t, h, "key-d93-diag-0001")
	proc.set(7777, holderAt(filepath.Join(h.d, "sub")))
	done := h.wait(id)
	if done.State != "interrupted" || done.StopReason != "concurrent_writer" {
		t.Fatalf("final view: state %q stop_reason %q", done.State, done.StopReason)
	}
	want := []execution.StopHolder{{PID: 7777, Comm: "claude", Reason: "family_exe"}}
	if len(done.StopDetail) != 1 || done.StopDetail[0] != want[0] {
		t.Errorf("stop_detail %+v, want %+v", done.StopDetail, want)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.calls) != 1 || log.calls[0] != done.SessionID+" "+id || len(log.hits[0]) != 1 || log.hits[0][0].PID != 7777 {
		t.Errorf("log calls %v hits %+v", log.calls, log.hits)
	}
}
