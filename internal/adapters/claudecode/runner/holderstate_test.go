package runner

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-037 S2 (gated on ADR-035 section 4 S3): the console asks, read-only, whether a human claude holds a session before the extension may open a writer
// terminal. HolderState is the single-writer scan of a Bridge start, answered as one closed word: none, found, or unknown (the scan cannot say none).

func TestHolderStateAnswersNoneFoundOrUnknown(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	ctx := context.Background()
	ex := h.workerHarness.ex

	if got := holderWord(ex, ctx, h.d); got != "none" {
		t.Fatalf("no process: %q", got)
	}
	// a sibling directory and another user's claude are not holders
	proc.set(5001, holderAt(filepath.Join(w.rootB, "other")))
	proc.set(5002, procEntry{uid: uint32(os.Getuid()) + 1, exe: holderExe, cwd: h.d})
	if got := holderWord(ex, ctx, h.d); got != "none" {
		t.Fatalf("a sibling and another uid: %q", got)
	}
	for name, cwd := range map[string]string{"in the session directory": h.d, "below it": filepath.Join(h.d, "sub"), "in the worker root": w.rootB, "in the lifecycle root": w.root} {
		proc.set(5000, holderAt(cwd))
		if got := holderWord(ex, ctx, h.d); got != "found" {
			t.Errorf("%s: %q, want found", name, got)
		}
	}
	proc.del(5000)
	// the scan cannot say none: no process list, over the pid bound, a candidate that cannot be read
	proc.pidErr = syscall.ENOSYS
	if got := holderWord(ex, ctx, h.d); got != "unknown" {
		t.Errorf("no process list: %q, want unknown", got)
	}
	proc.pidErr = nil
	ex.cfg.SingleUser.Worker.Holders.MaxPIDs = 1
	if got := holderWord(ex, ctx, h.d); got != "unknown" {
		t.Errorf("over the pid bound: %q, want unknown", got)
	}
	ex.cfg.SingleUser.Worker.Holders.MaxPIDs = 0
	// a cancelled request is not "none"
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := holderWord(ex, cctx, h.d); got == "none" {
		t.Error("a cancelled scan answered none")
	}
}

func TestHolderStateIsUnknownWhenNoScanIsConfigured(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	ex := h.workerHarness.ex
	ex.cfg.SingleUser.Worker.Holders = nil
	if got := holderWord(ex, context.Background(), h.d); got != "unknown" {
		t.Errorf("no scan: %q, want unknown (never none)", got)
	}
	ex.cfg.SingleUser.Worker = nil
	if got := holderWord(ex, context.Background(), h.d); got != "unknown" {
		t.Errorf("no worker profile: %q, want unknown", got)
	}
	ex.cfg.SingleUser = nil
	if got := holderWord(ex, context.Background(), h.d); got != "unknown" {
		t.Errorf("no single-user mode: %q, want unknown", got)
	}
}

// The Bridge's own child is in the process table, in the same directory, and is never a holder: a console page that polls while Cirak runs a prompt must not
// read its own child as "another claude" (the busy state already covers the run).
func TestHolderStateNeverCountsTheBridgesOwnChild(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, time.Hour)
	h.setMtime(t, time.Hour)
	x, _, err := h.send(workerUUID, "work", "key-hs-own-child-01")
	if err != nil {
		t.Fatal(err)
	}
	child := h.sp.child(t, h.d)
	child.emit(workerInit(workerUUID, h.d))
	proc.set(child.pid, holderAt(h.d))
	if got := holderWord(h.workerHarness.ex, context.Background(), h.d); got != "none" {
		t.Fatalf("the Bridge's own child: %q, want none", got)
	}
	proc.set(7777, holderAt(h.d))
	if got := holderWord(h.workerHarness.ex, context.Background(), h.d); got != "found" {
		t.Fatalf("an interactive claude next to the Bridge's own child: %q, want found", got)
	}
	child.finish(Exit{Code: 0})
	h.wait(x.ID)
}

// holderWord is the word of HolderState for the recorded worker session.
func holderWord(ex *Executor, ctx context.Context, d string) string {
	w, _ := ex.HolderState(ctx, workerUUID, d)
	return w
}

// D74: the single_user mode without the worker profile answers by session id. A claude of the service user resuming this session is found (with its
// pid), one resuming another session is not, and an unreadable command line is unknown, never none.
func TestHolderStateBySessionIDInSingleUser(t *testing.T) {
	proc := newProcTable()
	uid := uint32(os.Getuid())
	ex := &Executor{cfg: Config{SingleUser: &claudecode.SingleUserRuntime{
		Holders: &claudecode.SessionScan{FS: proc, UID: uid, Families: []string{"/usr/local/libexec"}}}}}
	ctx := context.Background()
	const other = "00000000-0000-4000-8000-0000000000aa"
	check := func(name, wantWord string, wantPIDs []int) {
		t.Helper()
		w, pids := ex.HolderState(ctx, workerUUID, "/srv/anywhere")
		if w != wantWord || !reflect.DeepEqual(pids, wantPIDs) {
			t.Errorf("%s: %q %v, want %q %v", name, w, pids, wantWord, wantPIDs)
		}
	}
	check("no process", "none", nil)
	proc.set(10, procEntry{uid: uid, exe: holderExe, cmdline: []string{"claude", "--resume", other}})
	proc.set(11, procEntry{uid: uid + 1, exe: holderExe, cmdline: []string{"claude", "--resume", workerUUID}})
	proc.set(12, procEntry{uid: uid, exe: holderExe, cmdline: []string{"claude", "--resume", workerUUID[:30]}})
	check("another session, another uid, a prefix", "none", nil)
	proc.set(30, procEntry{uid: uid, exe: holderExe, cmdline: []string{"claude", "--resume", workerUUID}})
	proc.set(20, procEntry{uid: uid, exe: holderExe, cmdline: []string{"claude", "--resume=" + workerUUID}})
	check("two holders", "found", []int{20, 30})
	proc.set(40, procEntry{uid: uid, exe: "/usr/bin/node", exeErr: syscall.EACCES})
	check("an unreadable candidate", "unknown", nil)
	proc.del(40)
	proc.pidErr = syscall.ENOSYS
	check("no process list", "unknown", nil)
	proc.pidErr = nil
	ex.cfg.SingleUser.Holders.Families = nil
	check("no claude command directory", "unknown", nil)
}

// With the worker profile both scans run: a holder by directory or by session id is found, and either one that cannot finish makes the answer unknown.
func TestHolderStateWithTheWorkerProfileRunsBothScans(t *testing.T) {
	w := newWorkerWorld(t)
	proc := newProcTable()
	clk := &clockBox{t: time.Now()}
	h := newS3Harness(t, w, proc, clk, 0)
	ex := h.workerHarness.ex
	uid := uint32(os.Getuid())
	ex.cfg.SingleUser.Holders = &claudecode.SessionScan{FS: proc, UID: uid, Families: []string{"/usr/local/libexec"}}
	ctx := context.Background()
	if got, _ := ex.HolderState(ctx, workerUUID, h.d); got != "none" {
		t.Fatalf("no process: %q", got)
	}
	proc.set(61, procEntry{uid: uid, exe: holderExe, cwd: "/elsewhere", cmdline: []string{"claude", "--resume", workerUUID}})
	if got, pids := ex.HolderState(ctx, workerUUID, h.d); got != "found" || !reflect.DeepEqual(pids, []int{61}) {
		t.Fatalf("a holder by session id outside the directory: %q %v", got, pids)
	}
	proc.set(60, holderAt(h.d))
	if got, pids := ex.HolderState(ctx, workerUUID, h.d); got != "found" || !reflect.DeepEqual(pids, []int{60, 61}) {
		t.Fatalf("a holder by directory and one by id: %q %v", got, pids)
	}
	proc.del(60)
	proc.del(61)
	ex.cfg.SingleUser.Holders.Families = nil
	if got, _ := ex.HolderState(ctx, workerUUID, h.d); got != "unknown" {
		t.Fatalf("the session scan unavailable: %q, want unknown", got)
	}
}
