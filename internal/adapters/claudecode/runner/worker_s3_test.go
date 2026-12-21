package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-035 slice S3 (D61 Q4): the single writer at the runner. A fake /proc stands in for the process table; the transcript is a REAL file
// whose mtime the tests set; the clock is the executor's own (Config.Now), so no test sleeps for a window.

const holderExe = "/usr/local/libexec/claude-2.1.339" // another installed version, in the CommandDirs of workerPolicyFor

type procTable struct {
	mu     sync.Mutex
	procs  map[int]procEntry
	pidErr error
}

type procEntry struct {
	uid      uint32
	exe, cwd string
	exeErr   error
	cmdline  []string
	ppid     int // D93 item 2
}

func newProcTable() *procTable { return &procTable{procs: map[int]procEntry{}} }

func (p *procTable) set(pid int, e procEntry) { p.mu.Lock(); p.procs[pid] = e; p.mu.Unlock() }
func (p *procTable) del(pid int)              { p.mu.Lock(); delete(p.procs, pid); p.mu.Unlock() }

func (p *procTable) PIDs() ([]int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int
	for pid := range p.procs {
		out = append(out, pid)
	}
	return out, p.pidErr
}
func (p *procTable) get(pid int) (procEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.procs[pid]
	if !ok {
		return procEntry{}, os.ErrNotExist
	}
	return e, nil
}
func (p *procTable) Owner(pid int) (uint32, error) { e, err := p.get(pid); return e.uid, err }
func (p *procTable) Exe(pid int) (string, error) {
	e, err := p.get(pid)
	return e.exe, firstErr(err, e.exeErr)
}
func (p *procTable) Cwd(pid int) (string, error)  { e, err := p.get(pid); return e.cwd, err }
func (p *procTable) Comm(pid int) (string, error) { _, err := p.get(pid); return "claude", err }
func (p *procTable) PPid(pid int) (int, error)    { e, err := p.get(pid); return e.ppid, err }
func (p *procTable) Cmdline(pid int) ([]string, error) {
	e, err := p.get(pid)
	return e.cmdline, err
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

type s3Harness struct {
	*workerHarness
	proc *procTable
	now  *clockBox
	d    string
	tr   string
}

type clockBox struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clockBox) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clockBox) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// newS3Harness builds a recorded worker session under worker root B, a fake process table and a fake clock. tick is the mid-run scan
// interval (0 keeps the 30 s default).
func newS3Harness(t *testing.T, w *workerWorld, proc *procTable, clk *clockBox, tick time.Duration) *s3Harness {
	t.Helper()
	d := filepath.Join(w.rootB, "repo")
	h := &s3Harness{proc: proc, now: clk, d: d}
	h.tr = w.workerSession(t, "wb", d, workerUUID)
	w.record(t, workerUUID)
	h.workerHarness = newWorkerHarness(t, w, func(wr *claudecode.WorkerRuntime) {
		wr.Holders = &claudecode.HolderScan{FS: proc, UID: uint32(os.Getuid()), Families: []string{"/usr/local/libexec"}, Now: clk.Now}
		wr.HolderTick = tick
	}, func(c *Config) { c.Now = clk.Now })
	return h
}

// quiet makes the transcript old enough to be quiet at the current fake time.
func (h *s3Harness) setMtime(t *testing.T, age time.Duration) {
	t.Helper()
	m := h.now.Now().Add(-age)
	if err := os.Chtimes(h.tr, m, m); err != nil {
		t.Fatal(err)
	}
}

func holderAt(cwd string) procEntry {
	return procEntry{uid: uint32(os.Getuid()), exe: holderExe, cwd: cwd}
}

func errReason(err error) string {
	type reasoner interface{ error }
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestSingleWriterRefusesAStartWhileAnInteractiveClaudeHoldsTheSession(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	h.setMtime(t, time.Hour)
	for name, cwd := range map[string]string{"in the session directory": h.d, "below it": filepath.Join(h.d, "sub"), "in the worker root": w.rootB, "in the lifecycle root": w.root} {
		proc.set(5000, holderAt(cwd))
		_, _, err := h.send(workerUUID, "work", "key-s3-holder-"+strings.ReplaceAll(name, " ", ""))
		if errCode(err) != "SESSION_BUSY" || !strings.Contains(err.Error(), "interactive_holder") || !strings.Contains(err.Error(), "1 process") {
			t.Errorf("%s: %v", name, err)
		}
		if h.sp.count() != 0 {
			t.Fatalf("%s: a child was started", name)
		}
	}
	// the guard was released by every refusal: with the holder gone the session starts
	proc.del(5000)
	proc.set(5001, holderAt(filepath.Join(w.rootB, "other"))) // a sibling is not a holder
	if _, _, err := h.send(workerUUID, "work", "key-s3-clear-0001"); err != nil {
		t.Fatalf("a sibling directory refused the start: %v", err)
	}
}

func TestSingleWriterRefusesAnIncompleteScanAndAnUnavailableOne(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	h.setMtime(t, time.Hour)
	proc.pidErr = syscall.ENOSYS
	_, _, err := h.send(workerUUID, "work", "key-s3-unavail-01")
	if errCode(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "scan_unavailable") || h.sp.count() != 0 {
		t.Fatalf("no process list: %v", err)
	}
	proc.pidErr = nil
	proc.set(1, procEntry{uid: uint32(os.Getuid()), exe: "/usr/bin/vim", cwd: "/"})
	h.workerHarness.ex.cfg.SingleUser.Worker.Holders.MaxPIDs = 0 // default bound; now make it tiny through the scan value
	h.workerHarness.ex.cfg.SingleUser.Worker.Holders.MaxPIDs = 1
	proc.set(2, procEntry{uid: uint32(os.Getuid()), exe: "/usr/bin/vim", cwd: "/"})
	_, _, err = h.send(workerUUID, "work", "key-s3-incompl-01")
	if errCode(err) != "SESSION_BUSY" || !strings.Contains(err.Error(), "scan_incomplete") || h.sp.count() != 0 {
		t.Fatalf("over the pid bound: %v", err)
	}
}

func TestSingleWriterRefusesAnActiveTranscriptAndAcceptsAQuietOne(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	h.setMtime(t, 60*time.Second) // cold start: no last run of the Bridge on this session
	_, _, err := h.send(workerUUID, "work", "key-s3-active-001")
	if errCode(err) != "SESSION_BUSY" || !strings.Contains(err.Error(), "transcript_active") || h.sp.count() != 0 {
		t.Fatalf("a transcript written 60 s ago: %v", err)
	}
	h.setMtime(t, 200*time.Second)
	x, _, err := h.send(workerUUID, "work", "key-s3-quiet-0001")
	if err != nil {
		t.Fatalf("a transcript written 200 s ago was refused: %v", err)
	}
	finishWith(h.dynHarness, h.d, workerInit(workerUUID, h.d), workerResult(workerUUID))
	h.wait(x.ID)
	// the Bridge's own run just wrote the transcript: right after it, 60 s of silence is not needed again
	clk.Advance(30 * time.Second)
	if err := os.Chtimes(h.tr, clk.Now().Add(-20*time.Second), clk.Now().Add(-20*time.Second)); err != nil {
		t.Fatal(err)
	}
	// a write 20 s ago that is AFTER the end of the last run is someone else's
	if _, _, err := h.send(workerUUID, "again", "key-s3-after-0001"); errCode(err) != "SESSION_BUSY" {
		t.Fatalf("a write after the Bridge's last run was accepted: %v", err)
	}
}

// A holder that appears while Cirak's own run is going makes the Bridge interrupt its own child; the run ends interrupted with
// stop_reason concurrent_writer and the guard is released. The Bridge's own child (in the process table, in the same directory) is never the holder.
func TestSingleWriterInterruptsTheOwnRunWhenAHolderAppears(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 20*time.Millisecond)
	h.setMtime(t, time.Hour)
	x, _, err := h.send(workerUUID, "work", "key-s3-mid-000001")
	if err != nil {
		t.Fatal(err)
	}
	child := h.sp.child(t, h.d)
	child.onSignal = func(c *fakeChild, sig Signal) { // the real CLI answers SIGINT with an aborted result and a clean exit
		if sig == SigInt {
			c.emit(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":1,"session_id":"` + workerUUID + `","terminal_reason":"aborted_streaming","total_cost_usd":0,"permission_denials":[]}`)
			c.finish(Exit{Code: 0})
		}
	}
	child.emit(workerInit(workerUUID, h.d)) // the run is under way
	proc.set(child.pid, holderAt(h.d))      // Cirak's own child: in the process table, never a holder
	time.Sleep(120 * time.Millisecond)
	if st, _ := h.ex.Get(x.ID); st.State == "interrupted" {
		t.Fatal("the Bridge's own child was taken for a holder")
	}
	proc.set(7777, holderAt(filepath.Join(h.d, "sub"))) // an interactive claude appears
	done := h.wait(x.ID)
	if done.State != "interrupted" || done.StopReason != "concurrent_writer" {
		t.Fatalf("final view: state %q stop_reason %q", done.State, done.StopReason)
	}
	proc.del(7777)
	if _, _, err := h.send(workerUUID, "next", "key-s3-after-000002"); errCode(err) == "SESSION_BUSY" && !strings.Contains(err.Error(), "transcript_active") {
		t.Fatalf("the guard was not released: %v", err)
	}
}

// An unknown end keeps the guard (only the ADR-020 operator path releases it): S3 does not change that.
func TestSingleWriterKeepsTheGuardOfAnUnknownEnd(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	h.setMtime(t, time.Hour)
	x, _, err := h.send(workerUUID, "work", "key-s3-unknown-001")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, h.d)
	c.emit(workerInit(workerUUID, h.d))
	c.finish(Exit{Unknown: true}) // the wait status is unknown: the child may still be alive
	if y := h.wait(x.ID); y.State != "unknown" {
		t.Fatalf("final state %q", y.State)
	}
	_, _, err = h.send(workerUUID, "again", "key-s3-unknown-002")
	if errCode(err) != "SESSION_BUSY" {
		t.Fatalf("an unknown end released the guard: %v", err)
	}
}

// The recorded result of a long run is still returned for the same key long after it ended (the run cap plus 59 minutes), with no
// second child.
func TestTheIdempotencyRecordOutlivesTheRunCapPlusAnHour(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	h.setMtime(t, time.Hour)
	x, _, err := h.send(workerUUID, "long", "key-s3-idem-000001")
	if err != nil {
		t.Fatal(err)
	}
	finishWith(h.dynHarness, h.d, workerInit(workerUUID, h.d), workerResult(workerUUID))
	h.wait(x.ID)
	clk.Advance(2*time.Hour + 59*time.Minute) // worker RunMax of this harness is 2 h
	y, replay, err := h.send(workerUUID, "long", "key-s3-idem-000001")
	if err != nil || !replay || y.ID != x.ID || h.sp.count() != 1 {
		t.Fatalf("replay=%v id=%q want %q, %d children, err=%v", replay, y.ID, x.ID, h.sp.count(), err)
	}
}

// After a restart (a fresh executor over the same state) the Bridge has no last run: a write 60 s ago is foreign, and an orphaned child of the
// previous process is a holder because it is no longer a recorded child.
func TestSingleWriterColdStartTreatsAnyRecentWriteAndAnOrphanAsForeign(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	h.setMtime(t, 60*time.Second)
	if _, _, err := h.send(workerUUID, "work", "key-s3-cold-000001"); errCode(err) != "SESSION_BUSY" || !strings.Contains(err.Error(), "transcript_active") {
		t.Fatalf("cold start with a write 60 s ago: %v", err)
	}
	h.setMtime(t, time.Hour)
	proc.set(31337, holderAt(h.d)) // the previous process's orphaned child: not in this executor's own set
	if _, _, err := h.send(workerUUID, "work", "key-s3-cold-000002"); errCode(err) != "SESSION_BUSY" || !strings.Contains(err.Error(), "interactive_holder") {
		t.Fatalf("an orphaned child was not a holder: %v", err)
	}
}

var _ = context.Background
var _ = errReason
