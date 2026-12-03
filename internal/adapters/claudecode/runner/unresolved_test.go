package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// R4-INFLIGHT (#835): an execution that ended `unknown` (an identity mismatch) with its child GONE (a known exit and an empty
// process group) still counts in flight (the guard is held, D14 Q3), but it is listed apart so the operator is told what clears it.
// A running child, and a child whose process group still has members, are never listed: they may be alive.

func unresolvedRun(t *testing.T, mutate func(*dynHarness)) (*dynHarness, string) {
	t.Helper()
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	if mutate != nil {
		mutate(h)
	}
	x, _, err := h.send(rootUUID, "hello", "key-unres-000001")
	if err != nil {
		t.Fatal(err)
	}
	return h, x.ID
}

func TestAnExitedUnresolvedRunIsListedApartButStillCountsInFlight(t *testing.T) {
	h, id := unresolvedRun(t, nil)
	sub := filepath.Join(h.w.root, "sub")
	c := h.sp.child(t, sub)
	c.emit(unresInit(rootUUID, sub, 1)) // the live finding: the init event names a plugin
	c.finish(Exit{Code: 0})
	if y := h.wait(id); y.State != "unknown" {
		t.Fatalf("state %q, want unknown", y.State)
	}
	if n := h.ex.InFlight(); n != 1 {
		t.Fatalf("InFlight = %d, the unresolved run must still count (fail closed)", n)
	}
	u := h.ex.UnresolvedExited()
	if len(u) != 1 || u[0].ExecutionID != id || u[0].SessionID != "claudecode:"+rootUUID {
		t.Fatalf("UnresolvedExited = %+v, want the one run %s", u, id)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); !held {
		t.Fatal("the guard must stay held: only the operator releases it (D14 Q3)")
	}
}

func TestARunningChildIsNeverListedAsUnresolved(t *testing.T) {
	h, id := unresolvedRun(t, nil)
	sub := filepath.Join(h.w.root, "sub")
	c := h.sp.child(t, sub)
	c.emit(unresInit(rootUUID, sub, 0)) // a clean init, no exit: the child is alive
	_ = id
	if n := h.ex.InFlight(); n != 1 {
		t.Fatalf("InFlight = %d, want 1 (running)", n)
	}
	if u := h.ex.UnresolvedExited(); len(u) != 0 {
		t.Fatalf("a running child was listed as exited: %+v", u)
	}
	c.finish(Exit{Code: 0})
}

func TestAnUnresolvedRunWhoseProcessGroupIsNotEmptyIsNeverListed(t *testing.T) {
	h, id := unresolvedRun(t, func(h *dynHarness) { h.sp.tweak = func(c *fakeChild) { c.groupBusy = true } })
	sub := filepath.Join(h.w.root, "sub")
	c := h.sp.child(t, sub)
	c.emit(unresInit(rootUUID, sub, 1))
	c.finish(Exit{Code: 0})
	if y := h.wait(id); y.State != "unknown" {
		t.Fatalf("state %q, want unknown", y.State)
	}
	if n := h.ex.InFlight(); n != 1 {
		t.Fatalf("InFlight = %d, want 1", n)
	}
	if u := h.ex.UnresolvedExited(); len(u) != 0 {
		t.Fatalf("a run whose group still has members was listed as gone: %+v", u)
	}
}

// unresInit is an init event with n plugins (everything else as the profile expects).
func unresInit(uuid, cwd string, n int) string {
	pl := make([]string, n)
	for i := range pl {
		pl[i] = fmt.Sprintf(`{"name":"p%d"}`, i)
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":["Read","Glob","Grep"],"mcp_servers":[],"plugins":[%s],"apiKeySource":"none","permissionMode":"default"}`, uuid, cwd, strings.Join(pl, ","))
}

// R836-FIX-1 (#846 P2-1): after the OPERATOR released the guard of an exited unresolved run (the release re-checks that the child exited and
// its process group is empty), nothing of that run is alive: it no longer counts in flight and is no longer listed, so the printed
// release command really unblocks stop/restart. Nothing releases a guard on its own (D14 Q3/Q8 unchanged).
func TestAnOperatorReleasedRunNoLongerCountsInFlightNorIsListed(t *testing.T) {
	h, id := unresolvedRun(t, nil)
	sub := filepath.Join(h.w.root, "sub")
	c := h.sp.child(t, sub)
	c.emit(unresInit(rootUUID, sub, 1))
	c.finish(Exit{Code: 0})
	if y := h.wait(id); y.State != "unknown" {
		t.Fatalf("state %q, want unknown", y.State)
	}
	if h.ex.InFlight() != 1 || len(h.ex.UnresolvedExited()) != 1 {
		t.Fatalf("before the release: InFlight=%d listed=%d", h.ex.InFlight(), len(h.ex.UnresolvedExited()))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.ex.ReleaseGuard(ctx, "claudecode:"+rootUUID, id, ReleaseOptions{Settle: 10 * time.Millisecond}); err != nil {
		t.Fatalf("the operator release failed: %v", err)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); held {
		t.Fatal("the guard is still held after the release")
	}
	if n := h.ex.InFlight(); n != 0 {
		t.Fatalf("a released run still counts in flight: %d", n)
	}
	if u := h.ex.UnresolvedExited(); len(u) != 0 {
		t.Fatalf("a released run is still listed: %+v", u)
	}
}

// #845 P3-1: a run whose exit is UNKNOWN (the wrapper's wait status is lost) may still be alive: never listed, still counted.
func TestARunWhoseExitIsUnknownIsNeverListed(t *testing.T) {
	h, id := unresolvedRun(t, nil)
	sub := filepath.Join(h.w.root, "sub")
	c := h.sp.child(t, sub)
	c.emit(unresInit(rootUUID, sub, 0)) // a clean init: a mismatch would interrupt the child, which the fake answers with a KNOWN exit
	c.finish(Exit{Unknown: true})
	if y := h.wait(id); y.State != "unknown" {
		t.Fatalf("state %q, want unknown", y.State)
	}
	if n := h.ex.InFlight(); n != 1 {
		t.Fatalf("InFlight = %d, want 1", n)
	}
	if u := h.ex.UnresolvedExited(); len(u) != 0 {
		t.Fatalf("a run with an unknown exit was listed as gone: %+v", u)
	}
}

// #846 P3-3: the list is bounded to ten entries while every run still counts in flight.
func TestTheUnresolvedListIsBoundedToTen(t *testing.T) {
	w := newRootWorld(t)
	h := newDynHarness(t, w, nil)
	const total = 12
	for i := 0; i < total; i++ {
		uuid := fmt.Sprintf("aaaaaaaa-aaaa-4aaa-8aaa-%012d", i)
		dir := filepath.Join(w.root, fmt.Sprintf("p%02d", i))
		w.session(t, dir, uuid)
		x, _, err := h.send(uuid, "hello", fmt.Sprintf("key-bound-%07d", i))
		if err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		c := h.sp.child(t, dir)
		c.emit(unresInit(uuid, dir, 1))
		c.finish(Exit{Code: 0})
		if y := h.wait(x.ID); y.State != "unknown" {
			t.Fatalf("run %d state %q", i, y.State)
		}
	}
	if n := h.ex.InFlight(); n != total {
		t.Fatalf("InFlight = %d, want %d", n, total)
	}
	if u := h.ex.UnresolvedExited(); len(u) != 10 {
		t.Fatalf("listed %d, want the bound of 10", len(u))
	}
}
