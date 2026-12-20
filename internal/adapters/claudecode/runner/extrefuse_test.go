package runner

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Live S4 finding (rc.14): a worker start refused by the extension check (D81) was left `unknown` with the session guard held, so every approval needed a manual
// `cirak admin release-guard`. The refusal is decided at system/init, before any model turn, with the session id, the directory, the mode, the login, the version and
// the tools all verified: it is a definite failure, and the session is free for the next send_prompt.

func refuseRig(t *testing.T, st *memExtStore) (*workerHarness, string) {
	t.Helper()
	w := newWorkerWorld(t)
	d := filepath.Join(w.rootB, "repo")
	w.workerSession(t, "wb", d, workerUUID)
	w.record(t, workerUUID)
	h := newWorkerHarness(t, w, func(rt *claudecode.WorkerRuntime) {
		rt.Policy.AccountExtensions = true
		rt.Extensions = st
	})
	return h, d
}

func baselinePlus(extra ...string) []string {
	return append(append([]string{}, claudecode.BuiltinBaseline...), extra...)
}

func TestARefusedWorkerStartIsFailedAndFreesTheSession(t *testing.T) {
	st := &memExtStore{}
	h, d := refuseRig(t, st)
	x, _, err := h.send(workerUUID, "p", "key-worker-ref-01")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, d)
	c.emit(workerInitExt(workerUUID, d, baselinePlus("design", "engineering"), nil))
	c.emit(workerResult(workerUUID))
	c.finish(Exit{Code: 0})
	y := h.wait(x.ID)
	if y.State != "failed" || y.Unresolved != nil {
		t.Fatalf("state %q unresolved %+v: a refused start is a definite failure", y.State, y.Unresolved)
	}
	for _, want := range []string{"EXTENSIONS_UNAPPROVED", "design", "engineering", "cirak claude extensions approve wb"} {
		if !strings.Contains(y.Error, want) {
			t.Errorf("error %q lacks %q", y.Error, want)
		}
	}
	if strings.Contains(y.Error, "/p/") {
		t.Errorf("a path reached the error: %q", y.Error)
	}
	if y.Ended == nil {
		t.Error("a failed execution has no end time")
	}
	eventually(t, "the session guard is free", func() bool { held, _ := h.ex.SessionGuard("claudecode:" + workerUUID); return !held })
	if h.ex.InFlight() != 0 {
		t.Errorf("in flight %d", h.ex.InFlight())
	}
	// the observed set is still recorded, names only
	if st.saves != 1 || len(st.observed.Plugins) != len(claudecode.BuiltinBaseline)+2 {
		t.Errorf("observed %+v saves %d", st.observed, st.saves)
	}
	// the history says what happened: a failed turn, row 0, the refusal as its reason
	rs, err := h.ex.cfg.History.Read(workerUUID)
	if err != nil {
		t.Fatal(err)
	}
	var end *claudecode.Record
	for i := range rs.Records {
		if rs.Records[i].Kind == claudecode.KindTurnEnd {
			end = &rs.Records[i]
		}
	}
	if end == nil || end.State != "failed" || end.Row != "0" || end.Reason != "EXTENSIONS_UNAPPROVED" {
		t.Errorf("turn_end %+v", end)
	}
	// ... and after the approval the next send_prompt is accepted, with no release-guard in between
	st.have = true
	st.approved = claudecode.ExtensionSet{Version: 1, Plugins: baselinePlus("design", "engineering"), MCP: []string{}}
	x2, _, err := h.send(workerUUID, "again", "key-worker-ref-02")
	if err != nil {
		t.Fatalf("the next send after the approval: %v", err)
	}
	c2 := h.sp.child(t, d)
	for i := 0; c2 == c && i < 2500; i++ { // the spawner hands out the latest child of a directory: wait for the new one
		time.Sleep(2 * time.Millisecond)
		c2 = h.sp.child(t, d)
	}
	if c2 == c {
		t.Fatal("no second child was started after the approval")
	}
	c2.emit(workerInitExt(workerUUID, d, baselinePlus("design", "engineering"), nil))
	c2.emit(workerResult(workerUUID))
	c2.finish(Exit{Code: 0})
	if z := h.wait(x2.ID); z.State != "completed" {
		t.Fatalf("the approved run: %q %q", z.State, z.Error)
	}
}

// A deny-listed connector is also an extension refusal: failed, and the guard is free.
func TestADeniedConnectorRefusalFailsAndFreesTheSessionToo(t *testing.T) {
	st := &memExtStore{have: true, approved: claudecode.ExtensionSet{Version: 1, MCP: []string{"claude.ai CIRAK MCP"}}}
	h, d := refuseRig(t, st)
	x, _, err := h.send(workerUUID, "p", "key-worker-ref-03")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, d)
	c.emit(workerInitExt(workerUUID, d, claudecode.BuiltinBaseline, []string{"claude.ai CIRAK MCP"}))
	c.emit(workerResult(workerUUID))
	c.finish(Exit{Code: 0})
	y := h.wait(x.ID)
	if y.State != "failed" || !strings.Contains(y.Error, "EXTENSIONS_UNAPPROVED") {
		t.Fatalf("%q %q", y.State, y.Error)
	}
	eventually(t, "the session guard is free", func() bool { held, _ := h.ex.SessionGuard("claudecode:" + workerUUID); return !held })
}

// The same helper decides every start refusal, and only the extension class is definite: any other violation of the init event keeps the verdict, the guard and
// the `unknown` state of ADR-021 section 3 row 0 (the Bridge cannot prove what ran under another identity, mode or version).
func TestAnotherInitRefusalKeepsTheGuardAndTheUnknownState(t *testing.T) {
	cases := map[string]func(d string) string{
		"a wrong session id": func(d string) string {
			return workerInitExt("11111111-2222-4333-8444-555555555555", d, claudecode.BuiltinBaseline, nil)
		},
		"a wrong directory": func(d string) string { return workerInitExt(workerUUID, d+"/other", claudecode.BuiltinBaseline, nil) },
		"an unapproved plugin together with a wrong directory": func(d string) string {
			return workerInitExt(workerUUID, d+"/other", baselinePlus("design"), nil)
		},
	}
	for name, init := range cases {
		st := &memExtStore{}
		h, d := refuseRig(t, st)
		x, _, err := h.send(workerUUID, "p", "key-worker-ref-04")
		if err != nil {
			t.Fatal(err)
		}
		c := h.sp.child(t, d)
		c.emit(init(d))
		c.emit(workerResult(workerUUID))
		c.finish(Exit{Code: 0})
		y := h.wait(x.ID)
		if y.State != "unknown" {
			t.Errorf("%s: state %q, want unknown (ADR-021 row 0)", name, y.State)
		}
		if held, _ := h.ex.SessionGuard("claudecode:" + workerUUID); !held {
			t.Errorf("%s: the guard was freed", name)
		}
	}
}
