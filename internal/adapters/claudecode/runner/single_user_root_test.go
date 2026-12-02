package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-021 A1 slice S3 at the runner: root admission of a claudecode: session (no explicit list) by the names-only
// resolution over a REAL temp tree, the child's cwd and --resume value, the lazy writer lock, the per-call admission and the
// pre-exec recheck. The jsonl files here are never read by the code under test.

type rootWorld struct {
	home, root, lockDir string
	resolves            atomic.Int32
}

func encodeDir(p string) string {
	b := []byte(p)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

func newRootWorld(t *testing.T) *rootWorld {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &rootWorld{home: filepath.Join(base, "home"), root: filepath.Join(base, "srv", "app")}
	for _, d := range []string{filepath.Join(w.home, ".claude", "projects"), w.root} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// session creates a project directory under the root (or the given path) and the transcript the CLI would have written.
func (w *rootWorld) session(t *testing.T, dir string, uuid string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	nd := filepath.Join(w.home, ".claude", "projects", encodeDir(dir))
	if err := os.MkdirAll(nd, 0o700); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(nd, uuid+".jsonl")
	if err := os.WriteFile(tr, []byte("never read by the bridge"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tr
}

type dynHarness struct {
	t      *testing.T
	ex     *Executor
	sp     *fakeSpawner
	w      *rootWorld
	locks  *Locks
	disc   *claudecode.Discovery
	resolv func(context.Context, string) (claudecode.Admitted, error)
}

func newDynHarness(t *testing.T, w *rootWorld, wrap func(func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error)) *dynHarness {
	t.Helper()
	h := &dynHarness{t: t, w: w, sp: newFakeSpawner()}
	hist := private(t, "hist")
	lockDir := private(t, "locks")
	h.disc = &claudecode.Discovery{FS: claudecode.OSTree{}, Home: w.home, Roots: []string{w.root}}
	h.resolv = func(ctx context.Context, uuid string) (claudecode.Admitted, error) {
		w.resolves.Add(1)
		return h.disc.Resolve(ctx, uuid)
	}
	if wrap != nil {
		h.resolv = wrap(h.resolv)
	}
	sc := claudecode.DefaultStoreConfig()
	cfg := Config{Wrapper: wrapperPath, FS: &rootFS{wrapper: wrapperPath}, Env: claudecode.EnvConfig{Home: w.home, Lang: "C.UTF-8"}, MaxTurns: 20,
		AllowedVersions: []string{"2.1.322"}, Tools: []string{"Read", "Glob", "Grep"}, Spawner: h.sp,
		RunMax: 10 * time.Second, Grace: 10 * time.Second, CloseWait: 10 * time.Second, MaxChildren: 4,
		SingleUser: &claudecode.SingleUserRuntime{Home: w.home, UID: 1000, Deny: []string{"/data/ocdata"}, Resolve: h.resolv, Tree: claudecode.OSTree{}}}
	s3(&cfg, &sc)
	cfg.SingleUser.Resolve, cfg.SingleUser.Tree = h.resolv, claudecode.OSTree{}
	cfg.Env = claudecode.EnvConfig{Home: w.home, Lang: "C.UTF-8"}
	st, err := claudecode.OpenStore(hist, sc)
	if err != nil {
		t.Fatal(err)
	}
	if h.locks, err = NewLazyLocks(lockDir); err != nil {
		t.Fatal(err)
	}
	w.lockDir = lockDir
	cfg.History, cfg.Locks = st, h.locks
	if h.ex, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.sp.mu.Lock()
		for _, c := range h.sp.byDir {
			c.finish(Exit{Code: 1})
		}
		h.sp.mu.Unlock()
		h.ex.Close()
		h.locks.Close()
		st.Close()
	})
	return h
}

func (h *dynHarness) send(uuid, prompt, key string) (execution.Execution, bool, error) {
	return h.ex.Send(context.Background(), Request{Session: "claudecode:" + uuid, Prompt: prompt, Key: key, Principal: "tester"})
}

func (h *dynHarness) wait(id string) execution.Execution {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, err := h.ex.Wait(ctx, id)
	if err != nil {
		h.t.Fatalf("wait: %v (state %s)", err, x.State)
	}
	return x
}

const rootUUID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

func initFor(uuid, cwd string) string {
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":["Read","Glob","Grep"],"mcp_servers":[],"plugins":[],"apiKeySource":"none","permissionMode":"default"}`, uuid, cwd)
}

func finishWith(h *dynHarness, dir string, lines ...string) {
	c := h.sp.child(h.t, dir)
	for _, l := range lines {
		c.emit(l)
	}
	c.finish(Exit{Code: 0})
}

func TestRootAdmittedSessionRunsInTheResolvedDirectoryWithTheTranscriptPath(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	tr := w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	x, _, err := h.send(rootUUID, "hello", "key-root-0000001")
	if err != nil {
		t.Fatalf("a root-admitted session was refused: %v", err)
	}
	c := h.sp.child(t, sub)
	c.emit(initFor(rootUUID, sub))
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view %+v", y)
	}
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	if spec.Dir != sub {
		t.Fatalf("the child's cwd = %q, want the resolved project directory %q", spec.Dir, sub)
	}
	var resume string
	for i, a := range spec.Argv {
		if a == "--resume" {
			resume = spec.Argv[i+1]
		}
		if a == rootUUID {
			t.Errorf("the uuid reached argv: %q", spec.Argv)
		}
	}
	if resume != tr {
		t.Fatalf("--resume = %q, want the admitted transcript path %q", resume, tr)
	}
	if err := claudecode.CheckArgvSingleUser(spec.Argv, w.home, []string{"/data/ocdata"}); err != nil {
		t.Fatalf("argv: %v", err)
	}
}

func TestRootAdmissionRefusesWhatTheResolutionRefuses(t *testing.T) {
	w := newRootWorld(t)
	h := newDynHarness(t, w, nil)
	// no transcript at all
	if _, _, err := h.send(rootUUID, "p", "key-root-0000002"); errCode(err) != "NOT_FOUND" {
		t.Fatalf("an unknown session = %v", err)
	}
	// a lookalike collision under the root
	other := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	w.session(t, filepath.Join(w.root, "a", "b"), other)
	if err := os.MkdirAll(filepath.Join(w.root, "a-b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.send(other, "p", "key-root-0000003"); errCode(err) != "NOT_FOUND" {
		t.Fatalf("a same-root collision = %v", err)
	}
	if h.sp.count() != 0 {
		t.Fatalf("a refused admission started %d children", h.sp.count())
	}
}

func TestRootAdmissionIsDecidedOnEveryCallNeverFromAMemory(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	x, _, err := h.send(rootUUID, "p1", "key-root-0000004")
	if err != nil {
		t.Fatal(err)
	}
	finishWith(h, sub, initFor(rootUUID, sub), `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"`+rootUUID+`","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	h.wait(x.ID)
	if got := h.w.resolves.Load(); got < 1 {
		t.Fatalf("the first call did not resolve (%d)", got)
	}
	// the directory is deleted: the second call must refuse (nothing is remembered between calls)
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.send(rootUUID, "p2", "key-root-0000005"); errCode(err) != "NOT_FOUND" {
		t.Fatalf("a deleted directory was admitted from memory: %v", err)
	}
}

func TestRootAdmittedSessionTakesItsWriterLockAtTheFirstPrompt(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	other, err := execution.OpenSessionLocks(w.lockDir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.AcquireClaude("claudecode:" + rootUUID); err != nil {
		t.Fatalf("the lock should be free before the first prompt: %v", err)
	}
	other.Close()
	x, _, err := h.send(rootUUID, "p", "key-root-0000006")
	if err != nil {
		t.Fatal(err)
	}
	finishWith(h, sub, initFor(rootUUID, sub), `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"`+rootUUID+`","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	h.wait(x.ID)
	rival, err := execution.OpenSessionLocks(w.lockDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rival.Close()
	if err := rival.AcquireClaude("claudecode:" + rootUUID); err == nil {
		t.Fatal("another writer took the lock of a session this writer admitted")
	}
}

func TestPreExecRecheckRefusesAChainThatChangedAfterAdmission(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, func(inner func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error) {
		return func(ctx context.Context, uuid string) (claudecode.Admitted, error) {
			a, err := inner(ctx, uuid)
			if err == nil {
				// a same-uid process swaps the project directory for a new one (a new inode) after admission, before exec
				moved := sub + ".moved"
				if e := os.Rename(sub, moved); e != nil {
					t.Error(e)
				}
				if e := os.Mkdir(sub, 0o755); e != nil {
					t.Error(e)
				}
			}
			return a, err
		}
	})
	x, _, err := h.send(rootUUID, "p", "key-root-0000007")
	if err != nil {
		t.Fatalf("the admission itself must succeed (the swap happens after it): %v", err)
	}
	y := h.wait(x.ID)
	if h.sp.count() != 0 {
		t.Fatalf("a changed chain still started %d children (final %+v)", h.sp.count(), y)
	}
	if y.State == "completed" {
		t.Fatalf("a changed chain completed: %+v", y)
	}
}

func TestRootAdmittedPostInitMismatchEndsTheRunUnknown(t *testing.T) {
	for name, line := range map[string]func(uuid, dir string) string{
		"another session id": func(uuid, dir string) string { return initFor("cccccccc-cccc-4ccc-8ccc-cccccccccccc", dir) },
		"another cwd":        func(uuid, dir string) string { return initFor(uuid, filepath.Dir(dir)) },
	} {
		w := newRootWorld(t)
		sub := filepath.Join(w.root, "sub")
		w.session(t, sub, rootUUID)
		h := newDynHarness(t, w, nil)
		x, _, err := h.send(rootUUID, "p", "key-root-0000008")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		c := h.sp.child(t, sub)
		c.emit(line(rootUUID, sub))
		c.finish(Exit{Code: 0})
		y := h.wait(x.ID)
		if y.State != "unknown" {
			t.Errorf("%s: state %q, want unknown", name, y.State)
		}
		if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); !held {
			t.Errorf("%s: the guard must stay held after an identity mismatch", name)
		}
	}
}

func TestRootAdmittedSessionStillRefusesARootThatOverlapsTheDenyList(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	h.ex.cfg.SingleUser.Deny = []string{w.root} // a protected path that contains the resolved directory
	if _, _, err := h.send(rootUUID, "p", "key-root-0000009"); errCode(err) != "FORBIDDEN" {
		t.Fatalf("an overlapping root = %v", err)
	}
	if h.sp.count() != 0 {
		t.Fatalf("started %d children", h.sp.count())
	}
}

// R784-FIX-1 (#785 P3): a send whose context carries the chain admitted in the same call does not resolve again (one budget
// per call), and still runs in the resolved directory with the pre-exec recheck; a chain for another session is ignored.
func TestRootSendResolvesOnceWhenTheContextCarriesTheAdmittedChain(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	adm, err := h.disc.Resolve(t.Context(), rootUUID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := claudecode.WithAdmitted(t.Context(), &adm)
	x, _, err := h.ex.Send(ctx, Request{Session: "claudecode:" + rootUUID, Prompt: "p", Key: "key-root-0000010", Principal: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.resolves.Load(); got != 0 {
		t.Fatalf("a send that carried its admission resolved %d more time(s)", got)
	}
	finishWith(h, sub, initFor(rootUUID, sub), `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"`+rootUUID+`","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final %+v", y)
	}
	// a chain admitted for ANOTHER session is not used
	other := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	w.session(t, filepath.Join(w.root, "o"), other)
	ctx2 := claudecode.WithAdmitted(t.Context(), &adm)
	if _, _, err := h.ex.Send(ctx2, Request{Session: "claudecode:" + other, Prompt: "p", Key: "key-root-0000011", Principal: "t"}); err != nil {
		t.Fatal(err)
	}
	if got := w.resolves.Load(); got != 1 {
		t.Fatalf("a chain of another session must be ignored and the session resolved: %d", got)
	}
}

// #786 P3-1: the runner repeats the Policy's workspace identity check on the resolved directory before every root start.
func TestRootStartAppliesTheWorkspaceIdentityCheck(t *testing.T) {
	w := newRootWorld(t)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h := newDynHarness(t, w, nil)
	var asked []string
	h.ex.cfg.SingleUser.RootCheck = func(_ context.Context, session, dir string) (bool, error) {
		asked = append(asked, session+"@"+dir)
		return false, nil
	}
	if _, _, err := h.send(rootUUID, "p", "key-root-0000012"); errCode(err) != "FORBIDDEN" {
		t.Fatalf("a denied identity check = %v", err)
	}
	h.ex.cfg.SingleUser.RootCheck = func(context.Context, string, string) (bool, error) { return false, fmt.Errorf("boom") }
	if _, _, err := h.send(rootUUID, "p", "key-root-0000013"); errCode(err) != "UPSTREAM_FAILURE" {
		t.Fatalf("a failing identity check = %v", err)
	}
	if h.sp.count() != 0 || len(asked) != 1 || asked[0] != "claudecode:"+rootUUID+"@"+sub {
		t.Fatalf("children %d, asked %v", h.sp.count(), asked)
	}
}

// #797 P3-2: a session on the EXPLICIT list is admitted by the list (the ACL rule), not by root: the runner neither resolves
// it nor applies the root identity check, even when a denying RootCheck is installed. Pinned so that the bypass is a
// decision and not an accident.
func TestExplicitListSessionNeverReachesTheRootResolutionOrTheRootCheck(t *testing.T) {
	var resolves, checks atomic.Int32
	h := newHarness(t, func(c *Config, sc *claudecode.StoreConfig) {
		singleUser(c, sc)
		c.SingleUser.Resolve = func(context.Context, string) (claudecode.Admitted, error) {
			resolves.Add(1)
			return claudecode.Admitted{}, claudecode.ErrNotAdmitted
		}
		c.SingleUser.Tree = claudecode.OSTree{}
		c.SingleUser.RootCheck = func(context.Context, string, string) (bool, error) {
			checks.Add(1)
			return false, nil // a check that would deny everything
		}
	})
	x := h.mustSend(1, "listed prompt", "key-su-listed-0001")
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.assistantLine(1, "done"))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("a listed session did not run: %+v", y)
	}
	if resolves.Load() != 0 || checks.Load() != 0 {
		t.Fatalf("a listed session was resolved %d time(s) and root-checked %d time(s)", resolves.Load(), checks.Load())
	}
}
