package runner

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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
	delay time.Duration // a log line that lags behind the decision, as it may under load
	seen  chan struct{} // closed by the first call
	once  sync.Once
}

// wait returns when the log line has been written, or fails the test when it never is (the line is the contract; its timing is not).
func (l *cwLog) wait(t *testing.T) {
	t.Helper()
	select {
	case <-l.seen:
	case <-time.After(10 * time.Second):
		t.Fatal("the runner never wrote its log line for the concurrent writer")
	}
}

func (l *cwLog) record(session, exec string, hits []claudecode.HolderHit) {
	time.Sleep(l.delay)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, session+" "+exec)
	l.hits = append(l.hits, append([]claudecode.HolderHit(nil), hits...))
	if l.seen != nil {
		l.once.Do(func() { close(l.seen) })
	}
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
	concurrentWriterNamesTheTrippingProcess(t, 0)
}

// #1527: the runner calls the log hook after the decision is visible and its lock is released, so the final view can be read before the one log line is written.
// The test must not read the log at the moment the run ends (it failed with "log calls [] hits []" under load): it is run here with a log that lags.
func TestTheConcurrentWriterLogLineMayLagTheFinalView(t *testing.T) {
	concurrentWriterNamesTheTrippingProcess(t, 300*time.Millisecond)
}

func concurrentWriterNamesTheTrippingProcess(t *testing.T, lag time.Duration) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	log := &cwLog{delay: lag, seen: make(chan struct{})}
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
	log.wait(t)
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.calls) != 1 || log.calls[0] != done.SessionID+" "+id || len(log.hits[0]) != 1 || log.hits[0][0].PID != 7777 {
		t.Errorf("log calls %v hits %+v", log.calls, log.hits)
	}
}

// Item 2, through the runner: the go toolchain and a test binary below the run's own child are no concurrent writer; a descendant that resumes the
// session is; a second claude that is not a descendant is.
func TestTheOwnRunsDescendantsDoNotInterruptItUnlessTheyResumeTheSession(t *testing.T) {
	for name, c := range map[string]struct {
		add       func(child int) map[int]procEntry
		interrupt bool
	}{
		"go children": {func(child int) map[int]procEntry {
			return map[int]procEntry{
				8001: {uid: uint32(os.Getuid()), exe: "/usr/local/go/bin/go", cwd: "", ppid: child},
				8002: {uid: uint32(os.Getuid()), exeErr: syscall.EACCES, cmdline: []string{"/tmp/go-build1/b001/x.test"}, ppid: 8001},
				8003: {uid: uint32(os.Getuid()), exe: holderExe, cmdline: []string{holderExe, "--version"}, ppid: 8002},
			}
		}, false},
		"descendant claude --resume <same uuid>": {func(child int) map[int]procEntry {
			return map[int]procEntry{8101: {uid: uint32(os.Getuid()), exe: holderExe, cmdline: []string{holderExe, "--resume", workerUUID}, ppid: child}}
		}, true},
		"non-descendant second claude": {func(int) map[int]procEntry {
			return map[int]procEntry{8201: {uid: uint32(os.Getuid()), exe: holderExe, cmdline: []string{holderExe}, ppid: 1}}
		}, true},
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			w := newWorkerWorld(t)
			proc := newProcTable()
			h := newD93Harness(t, w, proc, &clockBox{t: time.Now()}, &cwLog{})
			id, child := startD93Run(t, h, "key-d93-desc-0001")
			for pid, e := range c.add(child.pid) {
				if e.cwd == "" {
					e.cwd = h.d
				}
				proc.set(pid, e)
			}
			if !c.interrupt {
				time.Sleep(200 * time.Millisecond) // ten scan ticks
				if st, _ := h.ex.Get(id); st.State == "interrupted" {
					t.Fatalf("interrupted by its own descendants: %+v", st.StopDetail)
				}
				child.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + workerUUID + `","total_cost_usd":0,"permission_denials":[]}`)
				child.finish(Exit{Code: 0})
				if done := h.wait(id); done.StopReason != "" {
					t.Fatalf("stop_reason %q", done.StopReason)
				}
				return
			}
			if done := h.wait(id); done.State != "interrupted" || done.StopReason != "concurrent_writer" {
				t.Fatalf("state %q stop_reason %q", done.State, done.StopReason)
			}
		})
	}
}

// The record keeps at most eight tripping processes (claudecode.MaxHolderPIDs); the log line receives them all.
func TestTheInterruptRecordKeepsAtMostEightProcesses(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	// the log line is written after the run's state is committed (run.go: a deferred call once mu is released), so the test waits for it and the line is slowed: the order is then the same on every machine
	log := &cwLog{delay: 100 * time.Millisecond, seen: make(chan struct{})}
	h := newD93Harness(t, w, proc, &clockBox{t: time.Now()}, log)
	id, _ := startD93Run(t, h, "key-d93-cap-00001")
	proc.mu.Lock() // all at once: a scan between two inserts would see only some
	for i := 0; i < claudecode.MaxHolderPIDs+3; i++ {
		e := holderAt(h.d)
		e.ppid = 1
		proc.procs[20000+i] = e
	}
	proc.mu.Unlock()
	done := h.wait(id)
	if done.StopReason != "concurrent_writer" || len(done.StopDetail) != claudecode.MaxHolderPIDs || done.StopDetail[0].PID != 20000 {
		t.Fatalf("stop_reason %q detail %+v", done.StopReason, done.StopDetail)
	}
	log.wait(t)
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.hits) != 1 || len(log.hits[0]) != claudecode.MaxHolderPIDs+3 {
		t.Errorf("log calls %d, hits %+v", len(log.hits), log.hits)
	}
}
