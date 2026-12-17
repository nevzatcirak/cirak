package runner

import (
	"sync/atomic"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-025 A1 (D77): the Claude executor's lifecycle reservation and the archive refusal of send_prompt, as execution.Manager has them for OpenCode
// (ADR-025 4.3, 4.5). A reservation keeps a new run out (SESSION_BUSY) and is refused while a run holds the session; an archived session refuses a
// new run (FORBIDDEN session_archived) and spawns nothing, while a replay of an earlier key still returns that execution.

func TestClaudeLifecycleReservationExcludesARun(t *testing.T) {
	h := newHarness(t, nil)
	id := h.sessions[0].ID
	release, err := h.ex.ReserveLifecycle(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ex.ReserveLifecycle(id); errCode(err) != "SESSION_BUSY" {
		t.Fatalf("a second reservation: %v", err)
	}
	if _, _, err := h.send(1, "p", "key-lifecycle-01"); errCode(err) != "SESSION_BUSY" {
		t.Fatalf("a send during the reservation: %v, want SESSION_BUSY", err)
	}
	if h.sp.count() != 0 {
		t.Fatal("a child was spawned during the reservation")
	}
	if held, _ := h.ex.SessionGuard(id); held {
		t.Fatal("the reservation is not a run guard")
	}
	if !h.ex.LifecycleGuard(id) || h.ex.LifecycleGuard(h.sessions[1].ID) {
		t.Fatal("LifecycleGuard")
	}
	release()
	release() // idempotent
	if h.ex.LifecycleGuard(id) {
		t.Fatal("still reserved after release")
	}
	x := h.mustSend(1, "p", "key-lifecycle-02")
	if _, err := h.ex.ReserveLifecycle(id); errCode(err) != "SESSION_BUSY" {
		t.Fatalf("a reservation while a run holds the session: %v", err)
	}
	h.complete(1)
	h.wait(x.ID)
}

func TestClaudeArchivedSessionRefusesANewRun(t *testing.T) {
	h := newHarness(t, nil)
	first := h.mustSend(1, "p", "key-archived-01")
	h.complete(1)
	h.wait(first.ID)
	var archived atomic.Bool
	var asked atomic.Value
	h.ex.SetArchiveCheck(func(s string) bool { asked.Store(s); return archived.Load() })
	archived.Store(true)
	spawned := h.sp.count()
	_, _, err := h.send(1, "p", "key-archived-02")
	var e *execution.Error
	if ee, ok := err.(*execution.Error); ok {
		e = ee
	}
	if e == nil || e.Code != "FORBIDDEN" || e.Reason != "session_archived" {
		t.Fatalf("send to an archived session: %v, want FORBIDDEN session_archived", err)
	}
	if asked.Load() != h.sessions[0].ID {
		t.Fatalf("the check was asked for %v, want the canonical claudecode: id", asked.Load())
	}
	if h.sp.count() != spawned {
		t.Fatal("a child was spawned for an archived session")
	}
	if x, replay, err := h.send(1, "p", "key-archived-01"); err != nil || !replay || x.ID != first.ID {
		t.Fatalf("a replay of an earlier key: %v %v %v", x.ID, replay, err)
	}
	archived.Store(false)
	x := h.mustSend(1, "p", "key-archived-03")
	h.complete(1)
	h.wait(x.ID)
	h.ex.SetArchiveCheck(nil)
}

// complete runs session n's current child to a completed verdict (row 3, guard released).
func (h *harness) complete(n int) {
	h.t.Helper()
	c := h.next(n)
	c.emit(h.initLine(n))
	c.emit(h.assistantLine(n, "done"))
	c.emit(h.resultLine(n, nil))
	c.finish(Exit{Code: 0})
	h.sp.mu.Lock()
	delete(h.sp.byDir, h.root(n)) // the next run of the session is a new child
	h.sp.mu.Unlock()
}
