package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-035 slice S1 (D61) at the runner: the create bootstrap over a REAL temp HOME and root, with the fake spawner standing in
// for the claude binary (it records argv, cwd and stdin). The test writes the transcript the CLI would have written; the
// code under test only lstat-s it.

const (
	newUUID1 = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	newUUID2 = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
)

type createHarness struct {
	*dynHarness
	mu    sync.Mutex
	draws []string
}

func newCreateHarness(t *testing.T, uuids ...string) *createHarness {
	t.Helper()
	w := newRootWorld(t)
	h := &createHarness{dynHarness: newDynHarness(t, w, nil)}
	h.ex.cfg.SingleUser.Exists = h.disc.Exists
	h.ex.cfg.NewUUID = func() (string, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if len(uuids) == 0 {
			return "", fmt.Errorf("no uuid left")
		}
		u := uuids[0]
		uuids = uuids[1:]
		h.draws = append(h.draws, u)
		return u, nil
	}
	return h
}

func bootstrapInit(uuid, cwd string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":[],"mcp_servers":[],"plugins":[],"apiKeySource":"none","permissionMode":"dontAsk"}`, uuid, cwd)
}

func bootstrapResult(uuid string) string {
	return `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + uuid + `","terminal_reason":"completed","total_cost_usd":0.001,"permission_denials":[],"result":"ready"}`
}

type createOut struct {
	res claudecode.CreateResult
	err error
}

func (h *createHarness) start(dir string) chan createOut {
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: dir, Principal: "tester", KeyHash: "0123456789abcdef"})
		ch <- createOut{r, err}
	}()
	return ch
}

func await(t *testing.T, ch chan createOut) createOut {
	t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(10 * time.Second):
		t.Fatal("CreateSession did not return")
		return createOut{}
	}
}

func TestCreateBootstrapHappyPathPinsArgvCwdAndStdin(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	dir := filepath.Join(h.w.root, "w1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, dir))
	h.w.session(t, dir, newUUID1) // what the CLI writes
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if o.err != nil || !o.res.Started || o.res.Outcome != "completed" || !o.res.Admitted || o.res.IdentityMismatch || o.res.Redraw || o.res.SessionID != "claudecode:"+newUUID1 {
		t.Fatalf("result %+v, %v", o.res, o.err)
	}
	h.sp.mu.Lock()
	specs := slices.Clone(h.sp.specs)
	h.sp.mu.Unlock()
	if len(specs) != 1 {
		t.Fatalf("%d execs", len(specs))
	}
	want, err := claudecode.BuildCreateArgv(claudecode.CreateArgvConfig{UUID: newUUID1, Root: dir, Home: h.w.home, Deny: []string{"/data/ocdata"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(specs[0].Argv, want) || specs[0].Dir != dir || specs[0].Path != wrapperPath {
		t.Fatalf("spec %q in %s, want %q", specs[0].Argv, specs[0].Dir, want)
	}
	if err := claudecode.CheckArgvCreate(specs[0].Argv, h.w.home, []string{"/data/ocdata"}); err != nil {
		t.Fatal(err)
	}
	if got := c.stdinString(); got != claudecode.CirakBootstrapPrompt {
		t.Fatalf("stdin %q", got)
	}
	// the new session is root-admitted and takes prompts like any other
	if held, _ := h.ex.SessionGuard("claudecode:" + newUUID1); held {
		t.Fatal("a completed bootstrap still holds the guard")
	}
}

func TestCreateCollisionRedrawsOnceThenRefusesWithNoExec(t *testing.T) {
	h := newCreateHarness(t, newUUID1, newUUID2)
	h.w.session(t, filepath.Join(h.w.root, "old"), newUUID1) // an existing session with the first uuid
	dir := h.w.root
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID2, dir))
	h.w.session(t, dir, newUUID2)
	c.emit(bootstrapResult(newUUID2))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); !o.res.Redraw || o.res.SessionID != "claudecode:"+newUUID2 || !o.res.Admitted {
		t.Fatalf("redraw %+v %v", o.res, o.err)
	}
	// both draws collide: uuid_collision, nothing exec'd
	h2 := newCreateHarness(t, newUUID1, newUUID1)
	h2.w.session(t, filepath.Join(h2.w.root, "elsewhere"), newUUID1)
	o := await(t, h2.start(h2.w.root))
	if errCode(o.err) != "UPSTREAM_FAILURE" || !strings.Contains(o.err.Error(), "uuid_collision") || o.res.Started || h2.sp.count() != 0 || len(h2.draws) != 2 {
		t.Fatalf("double collision: %+v %v, %d execs, draws %v", o.res, o.err, h2.sp.count(), h2.draws)
	}
	// a collision outside every root still counts (the check is over every project name)
	h3 := newCreateHarness(t, newUUID1, newUUID1)
	h3.w.session(t, filepath.Join(filepath.Dir(h3.w.root), "not-a-root"), newUUID1)
	if o := await(t, h3.start(h3.w.root)); !strings.Contains(fmt.Sprint(o.err), "uuid_collision") || h3.sp.count() != 0 {
		t.Fatalf("a collision outside the roots: %v", o.err)
	}
}

func TestCreateIdentityMismatchIsReported(t *testing.T) {
	for name, line := range map[string]func(dir string) string{
		"session_id": func(dir string) string { return bootstrapInit(newUUID2, dir) },
		"cwd":        func(dir string) string { return bootstrapInit(newUUID1, dir+"/x") },
		"tools":      func(dir string) string { return strings.Replace(bootstrapInit(newUUID1, dir), `"tools":[]`, `"tools":["Bash"]`, 1) },
		"mode":       func(dir string) string { return strings.Replace(bootstrapInit(newUUID1, dir), "dontAsk", "default", 1) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newCreateHarness(t, newUUID1)
			dir := h.w.root
			ch := h.start(dir)
			c := h.sp.child(t, dir)
			c.emit(line(dir))
			h.w.session(t, dir, newUUID1)
			c.emit(bootstrapResult(newUUID1))
			c.finish(Exit{Code: 0})
			o := await(t, ch)
			if o.err != nil || !o.res.Started || !o.res.IdentityMismatch || o.res.Admitted || o.res.Outcome == "completed" {
				t.Fatalf("%+v %v", o.res, o.err)
			}
		})
	}
}

func TestCreateExitZeroWithoutATranscriptIsNotAdmitted(t *testing.T) {
	h := newCreateHarness(t, newUUID1)
	dir := h.w.root
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, dir))
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); o.err != nil || !o.res.Started || o.res.Outcome != "completed" || o.res.Admitted {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	// a transcript under ANOTHER directory is not this create's session
	h2 := newCreateHarness(t, newUUID1)
	ch = h2.start(h2.w.root)
	c = h2.sp.child(t, h2.w.root)
	c.emit(bootstrapInit(newUUID1, h2.w.root))
	h2.w.session(t, filepath.Join(h2.w.root, "other"), newUUID1)
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); o.res.Admitted {
		t.Fatalf("admitted in another directory: %+v", o.res)
	}
}

func TestCreateTimeoutIsUnknownAndNeverRetried(t *testing.T) {
	h := newCreateHarness(t, newUUID1, newUUID2)
	h.ex.cfg.CreateRunMax = 150 * time.Millisecond
	dir := h.w.root
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, dir)) // and then nothing: the cap fires
	o := await(t, ch)
	if o.err != nil || !o.res.Started || o.res.Outcome == "completed" || o.res.Admitted {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	if !c.gotSignal(SigInt) {
		t.Fatal("the cap did not interrupt the bootstrap child")
	}
	if h.sp.count() != 1 || len(h.draws) != 1 {
		t.Fatalf("retried: %d execs, draws %v", h.sp.count(), h.draws)
	}
}

func TestCreateRefusalsStartNothing(t *testing.T) {
	// two_user: no single-user runtime
	th := newHarness(t, nil)
	if _, err := th.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: th.sessions[0].Root}); errCode(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "claude_two_user") || th.sp.count() != 0 {
		t.Fatalf("two_user: %v, %d execs", err, th.sp.count())
	}
	// no version pin
	h := newCreateHarness(t, newUUID1)
	h.ex.cfg.AllowedVersions = nil
	if o := await(t, h.start(h.w.root)); errCode(o.err) != "FORBIDDEN" || h.sp.count() != 0 {
		t.Fatalf("no version pin: %v", o.err)
	}
	// a directory that overlaps the deny list
	h2 := newCreateHarness(t, newUUID1)
	h2.ex.cfg.SingleUser.Deny = []string{h2.w.root + "/secret"}
	if o := await(t, h2.start(h2.w.root)); errCode(o.err) != "FORBIDDEN" || h2.sp.count() != 0 {
		t.Fatalf("deny overlap: %v", o.err)
	}
	// the Policy's workspace check refuses
	h3 := newCreateHarness(t, newUUID1)
	h3.ex.cfg.SingleUser.RootCheck = func(context.Context, string, string) (bool, error) { return false, nil }
	if o := await(t, h3.start(h3.w.root)); errCode(o.err) != "FORBIDDEN" || h3.sp.count() != 0 {
		t.Fatalf("workspace check: %v", o.err)
	}
	// a store that cannot be checked fails closed
	h4 := newCreateHarness(t, newUUID1)
	h4.ex.cfg.SingleUser.Exists = func(context.Context, string) (bool, error) { return false, claudecode.ErrBudget }
	if o := await(t, h4.start(h4.w.root)); errCode(o.err) != "UPSTREAM_FAILURE" || h4.sp.count() != 0 {
		t.Fatalf("store check: %v", o.err)
	}
	if held, _ := h4.ex.SessionGuard("claudecode:" + newUUID1); held {
		t.Fatal("a refused create left a guard")
	}
}

func TestNewSessionUUIDIsALowerCaseV4(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		u, err := NewSessionUUID()
		if err != nil || !claudecode.ValidUUID(u) || u != strings.ToLower(u) || u[14] != '4' || !strings.ContainsRune("89ab", rune(u[19])) || seen[u] {
			t.Fatalf("%q %v", u, err)
		}
		seen[u] = true
	}
}
