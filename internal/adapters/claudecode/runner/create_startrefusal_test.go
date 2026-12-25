package runner

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SANDBOX-CREATE (task #1841): a Spawner that refuses before any exec existed (StartRefusal) makes the create a definite refusal with the closed word: no bootstrap child ran, so
// it is not an unknown outcome and "a session may exist" is not said. Any other Start error keeps its old meaning.

type refusedStart struct{ word string }

func (e refusedStart) Error() string            { return "refused " + e.word }
func (e refusedStart) StartRefusedWord() string { return e.word }

func TestASpawnerRefusalBeforeAnyExecIsADefiniteCreateRefusal(t *testing.T) {
	h := newCreateHarness(t, newUUID1, newUUID2)
	dir := filepath.Join(h.w.root, "w1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.sp.failure = refusedStart{"workspace_sandbox"}
	o := await(t, h.start(dir))
	if o.res.Started || o.res.Refusal != "workspace_sandbox" || o.res.Outcome != "" || o.res.Admitted {
		t.Fatalf("result %+v", o.res)
	}
	if errCode(o.err) != "FORBIDDEN" || o.err == nil || !strings.Contains(o.err.Error(), "workspace_sandbox") || strings.Contains(o.err.Error(), "may exist") {
		t.Fatalf("error %v", o.err)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + newUUID1); held {
		t.Fatal("a refused create holds a guard")
	}
	// the refusal does not wedge the executor: the next create (the sandbox answering now) runs
	h.sp.mu.Lock()
	h.sp.failure = nil
	h.sp.mu.Unlock()
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID2, dir))
	h.w.session(t, dir, newUUID2)
	c.emit(bootstrapResult(newUUID2))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); o.err != nil || !o.res.Started || o.res.Refusal != "" || o.res.Outcome != "completed" {
		t.Fatalf("the next create: %+v %v", o.res, o.err)
	}
}

// An error that is not a StartRefusal (a daemon that died after the exec may exist) keeps the old meaning: started, outcome failed, a session may exist.
func TestAnyOtherSpawnerErrorKeepsItsOldMeaning(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	dir := filepath.Join(h.w.root, "w1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.sp.failure = errors.New("daemon gone")
	o := await(t, h.start(dir))
	if !o.res.Started || o.res.Refusal != "" || o.res.Outcome != "failed" || o.err != nil {
		t.Fatalf("result %+v, %v", o.res, o.err)
	}
}
