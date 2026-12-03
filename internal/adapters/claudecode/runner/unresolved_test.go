package runner

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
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
