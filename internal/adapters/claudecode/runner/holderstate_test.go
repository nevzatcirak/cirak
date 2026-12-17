package runner

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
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

	if got := ex.HolderState(ctx, h.d); got != "none" {
		t.Fatalf("no process: %q", got)
	}
	// a sibling directory and another user's claude are not holders
	proc.set(5001, holderAt(filepath.Join(w.rootB, "other")))
	proc.set(5002, procEntry{uid: uint32(os.Getuid()) + 1, exe: holderExe, cwd: h.d})
	if got := ex.HolderState(ctx, h.d); got != "none" {
		t.Fatalf("a sibling and another uid: %q", got)
	}
	for name, cwd := range map[string]string{"in the session directory": h.d, "below it": filepath.Join(h.d, "sub"), "in the worker root": w.rootB, "in the lifecycle root": w.root} {
		proc.set(5000, holderAt(cwd))
		if got := ex.HolderState(ctx, h.d); got != "found" {
			t.Errorf("%s: %q, want found", name, got)
		}
	}
	proc.del(5000)
	// the scan cannot say none: no process list, over the pid bound, a candidate that cannot be read
	proc.pidErr = syscall.ENOSYS
	if got := ex.HolderState(ctx, h.d); got != "unknown" {
		t.Errorf("no process list: %q, want unknown", got)
	}
	proc.pidErr = nil
	ex.cfg.SingleUser.Worker.Holders.MaxPIDs = 1
	if got := ex.HolderState(ctx, h.d); got != "unknown" {
		t.Errorf("over the pid bound: %q, want unknown", got)
	}
	ex.cfg.SingleUser.Worker.Holders.MaxPIDs = 0
	// a cancelled request is not "none"
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := ex.HolderState(cctx, h.d); got == "none" {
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
	if got := ex.HolderState(context.Background(), h.d); got != "unknown" {
		t.Errorf("no scan: %q, want unknown (never none)", got)
	}
	ex.cfg.SingleUser.Worker = nil
	if got := ex.HolderState(context.Background(), h.d); got != "unknown" {
		t.Errorf("no worker profile: %q, want unknown", got)
	}
	ex.cfg.SingleUser = nil
	if got := ex.HolderState(context.Background(), h.d); got != "unknown" {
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
	if got := h.workerHarness.ex.HolderState(context.Background(), h.d); got != "none" {
		t.Fatalf("the Bridge's own child: %q, want none", got)
	}
	proc.set(7777, holderAt(h.d))
	if got := h.workerHarness.ex.HolderState(context.Background(), h.d); got != "found" {
		t.Fatalf("an interactive claude next to the Bridge's own child: %q, want found", got)
	}
	child.finish(Exit{Code: 0})
	h.wait(x.ID)
}
