package runner

import (
	"context"
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// R998-FIX-1 (#1008, A P2-2): one negative test per create control, so removing the control fails the suite. Each refusal
// must start no child and leave no guard.

func refusedWithNoChild(t *testing.T, h *createHarness, o createOut, code string) {
	t.Helper()
	if errCode(o.err) != code || o.res.Started || h.sp.count() != 0 {
		t.Fatalf("want %s with no child: %+v %v, %d execs", code, o.res, o.err, h.sp.count())
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + newUUID1); held {
		t.Fatal("a refused create left its guard")
	}
}

// (a) the path check of the directory (RootCheck) runs in the create preflight.
func TestCreatePreflightRunsThePathCheck(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	var checked []string
	h.ex.cfg.RootCheck = func(root string) error {
		checked = append(checked, root)
		return errors.New("not a real path")
	}
	refusedWithNoChild(t, h, await(t, h.start(h.w.root)), "FORBIDDEN")
	if len(checked) != 1 || checked[0] != h.w.root {
		t.Fatalf("path check calls %q", checked)
	}
}

// (b) the wrapper and single-user command validation (checkCommand) runs in the create preflight.
func TestCreatePreflightValidatesTheCommand(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	h.ex.cfg.Env.Home = h.w.home + "-other" // the child HOME is not the caller's home: checkCommand refuses
	refusedWithNoChild(t, h, await(t, h.start(h.w.root)), "FORBIDDEN")
}

// (c) the writer lock of the NEW id is taken before the bootstrap.
func TestCreatePreflightTakesTheWriterLockOfTheNewID(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	h.ex.cfg.Locks = &Locks{ids: map[string]bool{}} // no lazy locks: every new id is refused
	refusedWithNoChild(t, h, await(t, h.start(h.w.root)), "FORBIDDEN")
}

// (d) a refusal after the child slot was taken gives the slot back: with one slot, the next create still runs.
func TestCreateRefusalAfterTheSlotReleasesIt(t *testing.T) {
	h := newCreateHarness(t, newUUID1, newUUID2)
	h.ex.cfg.MaxChildren = 1
	// an invalid key hash makes the history store refuse BeginTurn, after the slot was taken
	o := func() createOut {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: h.w.root, Principal: "tester", KeyHash: "NOT-HEX"})
		return createOut{r, err}
	}()
	refusedWithNoChild(t, h, o, "UPSTREAM_FAILURE")
	ch := h.start(h.w.root)
	c := h.sp.child(t, h.w.root)
	c.emit(bootstrapInit(newUUID2, h.w.root))
	h.w.session(t, h.w.root, newUUID2)
	c.emit(bootstrapResult(newUUID2))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); o.err != nil || !o.res.Admitted {
		t.Fatalf("the slot of the refused create was not given back: %+v %v", o.res, o.err)
	}
}

// (e) the bootstrap holds busy[claudecode:<uuid>]: a send_prompt on that id while the bootstrap runs is SESSION_BUSY and
// starts no second child (ADR-035 2.3).
func TestCreateBootstrapHoldsTheSessionGuard(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	dir := h.w.root
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, dir))
	h.w.session(t, dir, newUUID1) // the transcript exists: the id is root-admissible now
	if held, _ := h.ex.SessionGuard("claudecode:" + newUUID1); !held {
		t.Fatal("the bootstrap does not hold the guard of the new id")
	}
	_, _, err := h.ex.Send(context.Background(), Request{Session: "claudecode:" + newUUID1, Prompt: "guessed", Key: "key-guess-0001", Principal: "tester"})
	if errCode(err) != "SESSION_BUSY" || h.sp.count() != 1 {
		t.Fatalf("send_prompt during the bootstrap: %v, %d execs", err, h.sp.count())
	}
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); o.err != nil || !o.res.Admitted {
		t.Fatalf("%+v %v", o.res, o.err)
	}
}
