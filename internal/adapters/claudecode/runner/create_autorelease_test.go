package runner

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Task #1284: a create bootstrap refused at init verification (IDENTITY_MISMATCH, EXTENSIONS_UNAPPROVED, a pre-init hook event) must not hold the session guard. The
// session id was drawn fresh by Cirak, the child is latched before any model turn, and the release-guard live check (child exited, process group empty, settle window)
// is run before the guard is dropped. Runs on an existing session (send_prompt) keep the guard, as before.

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func captureSlog(t *testing.T) *syncBuf {
	t.Helper()
	buf := &syncBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

const autoSettle = 30 * time.Millisecond

func (h *createHarness) refusedAtInit(dir string, groupBusy bool) createOut {
	h.ex.cfg.CreateReleaseSettle = autoSettle
	ch := h.start(dir)
	c := h.sp.child(t0(h), dir)
	c.mu.Lock()
	c.groupBusy = groupBusy
	c.mu.Unlock()
	c.emit(bootstrapInit(newUUID2, dir)) // another session id: IDENTITY_MISMATCH at init
	h.w.session(h.t, dir, newUUID1)
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	return await(h.t, ch)
}

func t0(h *createHarness) *testing.T { return h.t }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func TestACreateRefusedAtInitReleasesItsGuardAfterTheLiveCheck(t *testing.T) {
	logs := captureSlog(t)
	h := newCreateHarness(t, newUUID1)
	o := h.refusedAtInit(h.w.root, false)
	if o.err != nil || !o.res.IdentityMismatch {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	sess := "claudecode:" + newUUID1
	eventually(t, "the guard is released", func() bool { held, _ := h.ex.SessionGuard(sess); return !held })
	if n := h.ex.InFlight(); n != 0 {
		t.Errorf("in flight %d, want 0", n)
	}
	if got := h.ex.UnresolvedExited(); len(got) != 0 {
		t.Errorf("an auto-released create is still listed unresolved: %v", got)
	}
	out := logs.String()
	for _, want := range []string{"event=guard_release", "guard_released_by=create_init_refusal", "outcome=released", "session_id=" + sess, "child_exited=true", "group_empty=true", "rechecked=true", "settle_ms=30"} {
		if !strings.Contains(out, want) {
			t.Errorf("the audit line lacks %q:\n%s", want, out)
		}
	}
	// nothing but what the record already holds: no prompt, no path, no init detail
	for _, bad := range []string{h.w.root, "tools", "cwd"} {
		if strings.Contains(out, "guard_released_by") && strings.Contains(lineWith(out, "guard_released_by"), bad) {
			t.Errorf("the audit line carries %q", bad)
		}
	}
}

func lineWith(s, sub string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

func TestALingeringChildKeepsTheGuardOfARefusedCreate(t *testing.T) {
	logs := captureSlog(t)
	h := newCreateHarness(t, newUUID1)
	o := h.refusedAtInit(h.w.root, true) // a member of the process group is still alive
	if o.err != nil {
		t.Fatal(o.err)
	}
	time.Sleep(10 * autoSettle)
	sess := "claudecode:" + newUUID1
	if held, _ := h.ex.SessionGuard(sess); !held {
		t.Fatal("the guard of a create whose process group is not empty was released")
	}
	if h.ex.InFlight() != 1 {
		t.Errorf("in flight %d, want 1", h.ex.InFlight())
	}
	if strings.Contains(logs.String(), "guard_released_by=create_init_refusal") && strings.Contains(logs.String(), "outcome=released") {
		t.Errorf("a release was audited although the check failed:\n%s", logs.String())
	}
}

// the rule is by verdict: the row is init verification (0), the state unknown, the reason one of the two refusals; every other unknown verdict keeps its guard
func TestOnlyAnInitVerificationRefusalIsReleasable(t *testing.T) {
	v := func(row, state, reason string) claudecode.Verdict {
		return claudecode.Verdict{Decided: true, Row: row, State: state, Reason: reason}
	}
	cases := []struct {
		name string
		v    claudecode.Verdict
		want bool
	}{
		{"identity mismatch at init", v("0", "unknown", "IDENTITY_MISMATCH"), true},
		{"extensions unapproved at init", v("0", "unknown", "EXTENSIONS_UNAPPROVED"), true},
		{"a pre-init hook event latches as the first", func() claudecode.Verdict {
			x := v("0", "unknown", "IDENTITY_MISMATCH")
			x.Violations = []string{"pre_init_hook_event"}
			return x
		}(), true},
		{"an undecided verdict", claudecode.Verdict{Row: "0", State: "unknown", Reason: "IDENTITY_MISMATCH"}, false},
		{"another row, same reason", v("6b", "unknown", "IDENTITY_MISMATCH"), false},
		{"init row but a completed state", v("0", "completed", "IDENTITY_MISMATCH"), false},
		{"a process that ended without a result", v("9", "unknown", "PROCESS_ENDED_WITHOUT_RESULT"), false},
		{"submission unconfirmed", v("1", "unknown", "SUBMISSION_UNCONFIRMED"), false},
		{"init row with another reason", v("0", "unknown", "SOMETHING_ELSE"), false},
	}
	for _, c := range cases {
		if got := createRefusalReleasable(c.v); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// the second refusal of row 0 releases too, through the real worker create path (the default settle, so it waits for it)
func TestAWorkerCreateRefusedForItsExtensionsReleasesItsGuard(t *testing.T) {
	logs := captureSlog(t)
	st := &memExtStore{}
	o, _, h := workerCreateExt(t, true, st, func(d string) string {
		return bootstrapInitExt(newUUID1, d, append([]string{"cc-plugin-synced"}, claudecode.BuiltinBaseline...), nil, nil)
	}, false)
	if o.err != nil || !o.res.ExtensionsUnapproved {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	sess := "claudecode:" + newUUID1
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if held, _ := h.ex.SessionGuard(sess); !held {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if held, _ := h.ex.SessionGuard(sess); held || h.ex.InFlight() != 0 {
		t.Fatalf("the guard of a create refused for its extensions is still held (in flight %d)", h.ex.InFlight())
	}
	if !strings.Contains(logs.String(), "guard_released_by=create_init_refusal") {
		t.Errorf("no audit line:\n%s", logs.String())
	}
}

// the release waits for the run to be done: ReleaseGuard refuses a run that has not ended, so a goroutine that did not wait would lose a race against the end of work and
// leave the guard held (flaky, fail-safe, but the feature would not work). Pinned on a synthetic run whose done channel the test holds open.
func TestTheAutoReleaseWaitsForTheRunToBeDone(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	h.ex.cfg.CreateReleaseSettle = autoSettle
	sess := "claudecode:" + newUUID1
	r := h.ex.newCreateRun(newUUID1, sess, "", claudecode.CreateParams{Dir: h.w.root})
	r.done = make(chan struct{})
	v := claudecode.Verdict{Decided: true, Row: "0", State: "unknown", Reason: "IDENTITY_MISMATCH"}
	r.mu.Lock()
	r.view.State, r.decided, r.verdict = "unknown", true, v
	r.mu.Unlock()
	h.ex.mu.Lock()
	h.ex.busy[sess] = r.id
	h.ex.runs[r.id] = r
	h.ex.mu.Unlock()
	h.ex.autoReleaseCreate(r, v)
	time.Sleep(6 * autoSettle)
	if held, _ := h.ex.SessionGuard(sess); !held {
		t.Fatal("the guard was released before the run was done")
	}
	close(r.done)
	eventually(t, "the guard is released once the run is done", func() bool { held, _ := h.ex.SessionGuard(sess); return !held })
}

// a run on an EXISTING session latched at init verification keeps its guard, however long one waits (the unchanged behaviour: only a create releases)
func TestASendPromptRunRefusedAtInitKeepsItsGuard(t *testing.T) {
	logs := captureSlog(t)
	h := newCreateHarness(t, newUUID1)
	h.ex.cfg.CreateReleaseSettle = autoSettle
	h.w.session(t, h.w.root, rootUUID)
	x, _, err := h.send(rootUUID, "hello", "key-autorel-0001")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, h.w.root)
	c.emit(initFor(newUUID2, h.w.root)) // another session id: IDENTITY_MISMATCH
	x = h.wait(x.ID)
	c.finish(Exit{Code: 0})
	if x.State != "unknown" {
		t.Fatalf("state %s", x.State)
	}
	time.Sleep(10 * autoSettle)
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); !held {
		t.Fatal("a send_prompt run refused at init lost its guard")
	}
	if strings.Contains(logs.String(), "create_init_refusal") {
		t.Errorf("an auto release was audited for a non-create run:\n%s", logs.String())
	}
}
