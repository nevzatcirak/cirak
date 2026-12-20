package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// D89 item 1.2 (task #1433): a create refused at init ONLY for its extension set is a definite failure, as a refused worker start is (#1379, PR #1395): state failed,
// code EXTENSIONS_UNAPPROVED, the observed names and the approve command in the error. The guard is still freed by the create auto-release of #1284 (the live check that
// the child exited and its process group is empty, a settle window, a re-check, and the AUDIT-01 line through OnCreateRelease); a lingering process group keeps it.

// nextUUID is the second create's id (not one the worker world already holds).
const nextUUID = "ffffffff-ffff-4fff-8fff-ffffffffffff"

// refusedWorkerCreate runs one worker create whose init lists an unapproved plugin, with a short settle and the process group busy or not, and reports every release.
func refusedWorkerCreate(t *testing.T, groupBusy bool) (createOut, *workerHarness, *releaseLog, string) {
	t.Helper()
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, func(rt *claudecode.WorkerRuntime) {
		rt.Policy.AccountExtensions = true
		rt.Extensions = &memExtStore{}
	})
	l := &releaseLog{}
	h.ex.cfg.OnCreateRelease = func(session, exec string, ev ReleaseEvidence, err error) {
		l.mu.Lock()
		l.calls = append(l.calls, releaseCall{session, exec, ev, err})
		l.mu.Unlock()
	}
	h.ex.cfg.CreateReleaseSettle = autoSettle
	uuids := []string{newUUID1, nextUUID}
	var umu sync.Mutex
	h.ex.cfg.NewUUID = func() (string, error) {
		umu.Lock()
		defer umu.Unlock()
		if len(uuids) == 0 {
			return "", os.ErrNotExist // a third draw is a test failure, never a panic
		}
		u := uuids[0]
		uuids = uuids[1:]
		return u, nil
	}
	d := filepath.Join(w.rootB, "proj")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
		ch <- createOut{r, err}
	}()
	c := h.sp.child(t, d)
	c.mu.Lock()
	c.groupBusy = groupBusy
	c.mu.Unlock()
	c.emit(bootstrapInitExt(newUUID1, d, append([]string{"cc-plugin-synced"}, claudecode.BuiltinBaseline...), nil, nil))
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	return await(t, ch), h, l, d
}

func TestARefusedWorkerCreateIsFailedAndFreesItsGuardAfterTheLiveCheck(t *testing.T) {
	o, h, calls, d := refusedWorkerCreate(t, false)
	if o.err != nil || !o.res.ExtensionsUnapproved || o.res.IdentityMismatch {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	if o.res.Outcome != "failed" {
		t.Errorf("the create's outcome is %q, want failed (a definite refusal, D89 item 1.2)", o.res.Outcome)
	}
	sess := "claudecode:" + newUUID1
	eventually(t, "the guard is released", func() bool { held, _ := h.ex.SessionGuard(sess); return !held })
	eventually(t, "the release is reported (the audit line)", func() bool { return len(calls.all()) == 1 })
	c := calls.all()[0]
	if c.err != nil || c.session != sess || !c.ev.ChildExited || !c.ev.GroupEmpty || !c.ev.Rechecked || c.ev.GuardReleasedAt == nil || c.ev.SettleMS != autoSettle.Milliseconds() {
		t.Errorf("the release did not run the live check: %+v", c)
	}
	v, err := h.ex.Verdict(c.exec)
	if err != nil || v.State != "failed" || v.Code != "EXTENSIONS_UNAPPROVED" || v.Row != "0" {
		t.Errorf("verdict %+v %v, want failed EXTENSIONS_UNAPPROVED at row 0", v, err)
	}
	x, err := h.ex.Get(c.exec)
	if err != nil || x.State != "failed" || !strings.HasPrefix(x.Error, "EXTENSIONS_UNAPPROVED: ") || !strings.Contains(x.Error, "cc-plugin-synced") || !strings.Contains(x.Error, "cirak claude extensions approve") || x.GuardReleasedAt == nil {
		t.Errorf("execution %+v %v", x, err)
	}
	if got := h.ex.UnresolvedExited(); len(got) != 0 {
		t.Errorf("a released failed create is listed unresolved: %v", got)
	}
	if n := h.ex.InFlight(); n != 0 {
		t.Errorf("in flight %d, want 0", n)
	}
	// the next create is accepted and runs (nothing is left held by the refused one)
	h.sp.mu.Lock()
	delete(h.sp.byDir, d) // wait for the second child, not the first one in the same directory
	h.sp.mu.Unlock()
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "fedcba9876543210"})
		ch <- createOut{r, err}
	}()
	c2 := h.sp.child(t, d)
	c2.emit(bootstrapInitExt(nextUUID, d, claudecode.BuiltinBaseline, nil, nil))
	h.ww.workerSession(t, "wb", d, nextUUID)
	c2.emit(bootstrapResult(nextUUID))
	c2.finish(Exit{Code: 0})
	if o2 := await(t, ch); o2.err != nil || !o2.res.Started || o2.res.Outcome != "completed" {
		t.Errorf("the next create: %+v %v", o2.res, o2.err)
	}
}

func TestALingeringChildKeepsTheGuardOfAFailedCreateUntilTheCheckPasses(t *testing.T) {
	o, h, calls, _ := refusedWorkerCreate(t, true)
	if o.err != nil || o.res.Outcome != "failed" {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	eventually(t, "the failed check is reported", func() bool { return len(calls.all()) == 1 })
	sess := "claudecode:" + newUUID1
	if held, _ := h.ex.SessionGuard(sess); !held {
		t.Fatal("the guard of a failed create whose process group is not empty was released")
	}
	c := calls.all()[0]
	if c.err == nil || c.ev.GuardReleasedAt != nil {
		t.Fatalf("the reported outcome of a failed check: %+v", c)
	}
	// the operator's release-guard is still the way out once the group is empty (the check runs again)
	ch := h.sp.child(t, filepath.Join(h.ww.rootB, "proj"))
	ch.mu.Lock()
	ch.groupBusy = false
	ch.mu.Unlock()
	if _, err := h.ex.ReleaseGuard(context.Background(), sess, c.exec, ReleaseOptions{Settle: autoSettle}); err != nil {
		t.Fatalf("release-guard of a failed create: %v", err)
	}
	if held, _ := h.ex.SessionGuard(sess); held {
		t.Error("still held")
	}
}

// a create refused for its identity is unchanged: unknown, released by the same auto-release (D89 item 1.1: only the extension refusal is definite)
func TestACreateRefusedForItsIdentityStaysUnknown(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	o := h.refusedAtInit(h.w.root, false)
	if o.err != nil || !o.res.IdentityMismatch || o.res.Outcome != "unknown" {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	eventually(t, "the guard is released", func() bool { held, _ := h.ex.SessionGuard("claudecode:" + newUUID1); return !held })
}

func TestTheFailedCreateRefusalIsReleasableByTheCheckOnly(t *testing.T) {
	v := func(state, reason string, released bool) claudecode.Verdict {
		return claudecode.Verdict{Decided: true, Row: "0", State: state, Reason: reason, Code: reason, GuardReleased: released}
	}
	cases := []struct {
		name string
		v    claudecode.Verdict
		want bool
	}{
		{"failed for the extension set, guard kept for the check", v("failed", "EXTENSIONS_UNAPPROVED", false), true},
		{"failed for the extension set but already released", v("failed", "EXTENSIONS_UNAPPROVED", true), false},
		{"failed for an identity (never decided so)", v("failed", "IDENTITY_MISMATCH", false), false},
		{"failed on another row", func() claudecode.Verdict { x := v("failed", "EXTENSIONS_UNAPPROVED", false); x.Row = "3"; return x }(), false},
		{"unknown for the extension set (the older form)", v("unknown", "EXTENSIONS_UNAPPROVED", false), true},
	}
	for _, c := range cases {
		if got := createRefusalReleasable(c.v); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// the doctor's held-guard list (UnresolvedExited) names a failed create whose guard is still held, as it names an unknown run; a failed send_prompt run is not listed
// (its guard was released by its verdict). Pinned on synthetic runs: an exited child, its group gone, the guard held.
func TestTheHeldGuardListNamesAFailedCreateWhoseGuardIsHeld(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	mk := func(uuid string, create bool) string {
		sess := "claudecode:" + uuid
		r := h.ex.newCreateRun(uuid, sess, "", claudecode.CreateParams{Dir: h.w.root})
		r.create = create
		r.mu.Lock()
		r.view.State, r.decided, r.exited, r.gone = "failed", true, true, true
		r.verdict = claudecode.Verdict{Decided: true, Row: "0", State: "failed", Reason: "EXTENSIONS_UNAPPROVED", Code: "EXTENSIONS_UNAPPROVED"}
		r.mu.Unlock()
		h.ex.mu.Lock()
		h.ex.busy[sess] = r.id
		h.ex.runs[r.id] = r
		h.ex.mu.Unlock()
		return sess
	}
	want := mk(newUUID1, true)
	mk(nextUUID, false)
	got := h.ex.UnresolvedExited()
	if len(got) != 1 || got[0].SessionID != want {
		t.Errorf("listed %v, want only %s", got, want)
	}
}
