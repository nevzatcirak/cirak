package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// WIRE-1e-2 (task #1621, D101 items 2 and 3 = DQ-13 and DQ-14 of #1587): a run the Spawner sends into a Docker workspace's container is built and checked with the container's
// own paths. The Spawner tells the runner the container view of the run's directory (its path under /work, and the host directory bound at the container's Claude
// configuration directory); the init event must name the container path (CanonicalRoot), the resume value is the admitted transcript under /home/ws/.claude, and the argv is
// the container variant with its own pre-exec check. A transcript that is not this workspace's is refused for a container run, and a workspace's transcript for a host run.

const wsID = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"

type wsWorld struct {
	*rootWorld
	state, work, claude string
}

func newWSWorld(t *testing.T) *wsWorld {
	t.Helper()
	w := newRootWorld(t)
	base := filepath.Dir(filepath.Dir(w.root)) // newRootWorld's real temp base
	ws := &wsWorld{rootWorld: w, state: filepath.Join(base, "state")}
	ws.work = filepath.Join(ws.state, wsID, "work")
	ws.claude = filepath.Join(ws.state, wsID, "claude")
	for _, d := range []string{ws.work, filepath.Join(ws.claude, "projects")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

// wsSession is what the CLI in the container writes for a session in /work/<rel>: the project name of the CONTAINER path, in the workspace's claude directory.
func (w *wsWorld) wsSession(t *testing.T, rel, uuid string) (hostDir, transcript string) {
	t.Helper()
	hostDir, cdir := w.work, "/work"
	if rel != "" {
		hostDir, cdir = filepath.Join(w.work, rel), "/work/"+rel
	}
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nd := filepath.Join(w.claude, "projects", encodeDir(cdir))
	if err := os.MkdirAll(nd, 0o700); err != nil {
		t.Fatal(err)
	}
	transcript = filepath.Join(nd, uuid+".jsonl")
	if err := os.WriteFile(transcript, []byte("never read by the bridge"), 0o600); err != nil {
		t.Fatal(err)
	}
	return hostDir, transcript
}

func (w *wsWorld) disc() *claudecode.Discovery {
	return &claudecode.Discovery{FS: claudecode.OSTree{}, Home: w.home, Roots: []string{w.work}, ConfigRoot: w.claude, Mount: &claudecode.DiscoveryMount{Container: "/work", Host: w.work}}
}

// viewSpawner is a Spawner that sends the runs of the workspace's work directory into a container and knows their container view.
type viewSpawner struct {
	*fakeSpawner
	w        *wsWorld
	noView   bool
	rights   string
	preCalls atomic.Int32
}

func (s *viewSpawner) mine(dir string) bool {
	return dir == s.w.work || strings.HasPrefix(dir, s.w.work+"/")
}

func (s *viewSpawner) ContainerPreflight(dir string) (func() error, bool) {
	if !s.mine(dir) {
		return nil, false
	}
	return func() error { s.preCalls.Add(1); return nil }, true
}

func (s *viewSpawner) ContainerView(dir string) (ContainerView, bool) {
	if !s.mine(dir) || s.noView {
		return ContainerView{}, false
	}
	return ContainerView{Dir: "/work" + strings.TrimPrefix(dir, s.w.work), ClaudeHost: s.w.claude, Rights: s.rights}, true
}

func (s *viewSpawner) Inside(p string) bool {
	return p == s.w.state || strings.HasPrefix(p, s.w.state+"/")
}

// wsHarness resolves through the workspace's discovery first, then the host's (the order of claudewire's resolveAll does not matter for these tests: the ids differ).
func wsHarness(t *testing.T, resolve func(w *wsWorld, host func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error)) (*dynHarness, *viewSpawner, *wsWorld) {
	t.Helper()
	w := newWSWorld(t)
	if resolve == nil {
		resolve = func(w *wsWorld, host func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error) {
			d := w.disc()
			return func(ctx context.Context, u string) (claudecode.Admitted, error) {
				if a, err := d.Resolve(ctx, u); err == nil {
					return a, nil
				}
				return host(ctx, u)
			}
		}
	}
	h := newDynHarness(t, w.rootWorld, func(host func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error) {
		return resolve(w, host)
	})
	vs := &viewSpawner{fakeSpawner: h.sp, w: w}
	h.ex.cfg.Spawner = vs
	return h, vs, w
}

func argAfter(argv []string, flag string) string {
	for i, a := range argv {
		if a == flag && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return ""
}

func TestAWorkspaceSessionRunsWithTheContainersPaths(t *testing.T) {
	h, vs, w := wsHarness(t, nil)
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "hello", "key-wsrun-000001")
	if err != nil {
		t.Fatalf("a workspace session was refused: %v", err)
	}
	c := h.sp.child(t, dir)
	c.emit(initFor(rootUUID, "/work/sub")) // the CLI in the container reports its own cwd
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view %+v", y)
	}
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	if spec.Dir != dir {
		t.Errorf("the spawner was given %q, want the host work directory %q (the spawner maps it)", spec.Dir, dir)
	}
	if got := argAfter(spec.Argv, "--resume"); got != "/home/ws/.claude/projects/-work-sub/"+rootUUID+".jsonl" {
		t.Errorf("--resume %q", got)
	}
	if err := claudecode.CheckArgvContainer(spec.Argv); err != nil {
		t.Errorf("the argv is not the container shape: %v", err)
	}
	if err := claudecode.CheckArgvSingleUser(spec.Argv, w.home, []string{"/data/ocdata"}); err == nil {
		t.Error("the host check accepts the container argv")
	}
	if !strings.Contains(argAfter(spec.Argv, "--settings"), `"/work/sub/CLAUDE.md"`) || strings.Contains(argAfter(spec.Argv, "--settings"), w.state) {
		t.Errorf("the settings are not the container's: %s", argAfter(spec.Argv, "--settings"))
	}
	if vs.preCalls.Load() != 1 {
		t.Errorf("the container preflight ran %d times", vs.preCalls.Load())
	}
}

func TestAWorkspaceRunWhoseInitNamesTheHostDirectoryEndsUnknown(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	dir, _ := w.wsSession(t, "sub", rootUUID)
	x, _, err := h.send(rootUUID, "hello", "key-wsrun-000002")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	c.emit(initFor(rootUUID, dir)) // the host path is not where a container's CLI runs
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "unknown" {
		t.Fatalf("state %q, want unknown", y.State)
	}
	if held, _ := h.ex.SessionGuard("claudecode:" + rootUUID); !held {
		t.Error("the guard must stay held after an identity mismatch")
	}
}

// admittedAs answers one admission with the given directory and transcript (the chain is empty: these runs are refused before the pre-exec recheck).
func admittedAs(dir, transcript string) func(*wsWorld, func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error) {
	return func(*wsWorld, func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error) {
		return func(_ context.Context, u string) (claudecode.Admitted, error) {
			return claudecode.Admitted{ID: "claudecode:" + u, UUID: u, Dir: dir, Transcript: transcript}, nil
		}
	}
}

func TestATranscriptThatIsNotTheWorkspacesIsRefusedForAContainerRunAndTheReverse(t *testing.T) {
	for name, c := range map[string]func(w *wsWorld) (dir, transcript string){
		"another workspace's transcript for a container run": func(w *wsWorld) (string, string) {
			return filepath.Join(w.work, "sub"), filepath.Join(w.state, "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "claude", "projects", "-work-sub", rootUUID+".jsonl")
		},
		"a host transcript for a container run": func(w *wsWorld) (string, string) {
			return filepath.Join(w.work, "sub"), filepath.Join(w.home, ".claude", "projects", encodeDir(filepath.Join(w.work, "sub")), rootUUID+".jsonl")
		},
		"a workspace transcript for a host run": func(w *wsWorld) (string, string) {
			return w.root, filepath.Join(w.claude, "projects", encodeDir(w.root), rootUUID+".jsonl")
		},
		"a transcript outside every store for a container run": func(w *wsWorld) (string, string) {
			return filepath.Join(w.work, "sub"), filepath.Join(w.claude, "other", "-work-sub", rootUUID+".jsonl")
		},
		"the workspace's transcript of another session": func(w *wsWorld) (string, string) {
			return filepath.Join(w.work, "sub"), filepath.Join(w.claude, "projects", "-work-sub", "cccccccc-cccc-4ccc-8ccc-cccccccccccc.jsonl")
		},
	} {
		var dir, tr string
		h, _, _ := wsHarness(t, func(w *wsWorld, host func(context.Context, string) (claudecode.Admitted, error)) func(context.Context, string) (claudecode.Admitted, error) {
			dir, tr = c(w)
			return admittedAs(dir, tr)(w, host)
		})
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_, _, err := h.send(rootUUID, "hello", "key-wsrun-000003")
		if errCode(err) != "FORBIDDEN" {
			t.Errorf("%s: %v", name, err)
		}
		if n := h.sp.count(); n != 0 {
			t.Errorf("%s: %d children started", name, n)
		}
	}
}

func TestAContainerRunTheSpawnerCannotMapIsRefused(t *testing.T) {
	h, vs, w := wsHarness(t, nil)
	w.wsSession(t, "sub", rootUUID)
	vs.noView = true
	if _, _, err := h.send(rootUUID, "hello", "key-wsrun-000004"); errCode(err) != "FORBIDDEN" {
		t.Fatalf("an unmappable container run: %v", err)
	}
	if n := h.sp.count(); n != 0 {
		t.Fatalf("%d children started", n)
	}
	// a Spawner that sends a run into a container but has no view at all (only the preflight) is refused the same way
	h2, _, w2 := wsHarness(t, nil)
	w2.wsSession(t, "sub", rootUUID)
	h2.ex.cfg.Spawner = &containerSpawner{fakeSpawner: h2.sp, prefix: w2.work}
	if _, _, err := h2.send(rootUUID, "hello", "key-wsrun-000005"); errCode(err) != "FORBIDDEN" {
		t.Fatalf("a container run without a view: %v", err)
	}
}

func TestAHostSessionBesideTheWorkspacesIsUnchanged(t *testing.T) {
	h, vs, w := wsHarness(t, nil)
	sub := filepath.Join(w.root, "sub")
	tr := w.session(t, sub, rootUUID)
	x, _, err := h.send(rootUUID, "hello", "key-wsrun-000006")
	if err != nil {
		t.Fatal(err)
	}
	finishWith(h, sub, initFor(rootUUID, sub), `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"`+rootUUID+`","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("a host run: %+v", y)
	}
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	if argAfter(spec.Argv, "--resume") != tr || claudecode.CheckArgvSingleUser(spec.Argv, w.home, []string{"/data/ocdata"}) != nil {
		t.Errorf("a host run's argv changed: %q", spec.Argv)
	}
	if vs.preCalls.Load() != 0 {
		t.Error("a host run ran the container preflight")
	}
}

// ---- create ------------------------------------------------------------------------------------------------------------------

func wsCreateHarness(t *testing.T, uuids ...string) (*createHarness, *viewSpawner, *wsWorld) {
	t.Helper()
	h, vs, w := wsHarness(t, nil)
	ch := &createHarness{dynHarness: h}
	d := w.disc()
	h.ex.cfg.SingleUser.Exists = func(ctx context.Context, u string) (bool, error) {
		if hit, err := d.Exists(ctx, u); err != nil || hit {
			return hit, err
		}
		return h.disc.Exists(ctx, u)
	}
	h.ex.cfg.NewUUID = func() (string, error) {
		ch.mu.Lock()
		defer ch.mu.Unlock()
		u := uuids[0]
		uuids = uuids[1:]
		return u, nil
	}
	return ch, vs, w
}

func TestACreateInAWorkspaceRunsTheContainerBootstrap(t *testing.T) {
	h, vs, w := wsCreateHarness(t, newUUID1)
	dir := filepath.Join(w.work, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.ex.cfg.FS.(*rootFS).breakIt() // the host command file: a container create does not use it
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, "/work/proj"))
	w.wsSession(t, "proj", newUUID1) // what the CLI in the container writes
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if o.err != nil || o.res.Outcome != "completed" || !o.res.Admitted || o.res.IdentityMismatch {
		t.Fatalf("result %+v %v", o.res, o.err)
	}
	h.sp.mu.Lock()
	spec := h.sp.specs[0]
	h.sp.mu.Unlock()
	want, err := claudecode.BuildContainerCreateArgv(claudecode.CreateArgvConfig{UUID: newUUID1, Root: "/work/proj"})
	if err != nil || !slices.Equal(spec.Argv, want) || spec.Dir != dir {
		t.Fatalf("spec %q in %s, want %q (%v)", spec.Argv, spec.Dir, want, err)
	}
	if err := claudecode.CheckArgvCreate(spec.Argv, w.home, []string{"/data/ocdata"}); err == nil {
		t.Error("the host create check accepts the container create argv")
	}
	if vs.preCalls.Load() != 1 {
		t.Errorf("the container preflight ran %d times", vs.preCalls.Load())
	}
}

func TestACreateInAWorkspaceWhoseInitNamesTheHostPathIsAnIdentityMismatch(t *testing.T) {
	h, _, w := wsCreateHarness(t, newUUID1)
	dir := filepath.Join(w.work, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := h.start(dir)
	c := h.sp.child(t, dir)
	c.emit(bootstrapInit(newUUID1, dir))
	c.finish(Exit{Code: 0})
	if o := await(t, ch); o.res.Outcome == "completed" || o.res.Admitted {
		t.Fatalf("a create whose init names the host path: %+v %v", o.res, o.err)
	}
}

func TestACreateInAWorkspaceTheSpawnerCannotMapStartsNothing(t *testing.T) {
	h, vs, w := wsCreateHarness(t, newUUID1)
	vs.noView = true
	dir := filepath.Join(w.work, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	o := await(t, h.start(dir))
	if errCode(o.err) != "FORBIDDEN" || o.res.Started {
		t.Fatalf("%+v %v", o.res, o.err)
	}
	if n := h.sp.count(); n != 0 {
		t.Fatalf("%d children", n)
	}
}

func TestACreateInAWorkspaceRunsTheContainerPreflightNotTheHostCommandCheck(t *testing.T) {
	// the container preflight refuses: the create is refused before anything starts, though the host command file is fine
	h, _, w := wsCreateHarness(t, newUUID1)
	h.ex.cfg.Spawner = &refusingView{viewSpawner: &viewSpawner{fakeSpawner: h.sp, w: w}}
	dir := filepath.Join(w.work, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	o := await(t, h.start(dir))
	if errCode(o.err) != "FORBIDDEN" || o.res.Started || h.sp.count() != 0 {
		t.Fatalf("%+v %v", o.res, o.err)
	}
}

type refusingView struct{ *viewSpawner }

func (r *refusingView) ContainerPreflight(dir string) (func() error, bool) {
	if !r.mine(dir) {
		return nil, false
	}
	return func() error { return os.ErrPermission }, true
}

// Task #1657 (#1647 P3-3): a Spawner that sends runs into containers (a ContainerPreflighter) but cannot say which paths are the workspaces' (no ContainerMapper) cannot keep
// a host run off a workspace transcript, so a host run through it is refused, never resumed with that guard silently skipped.
func TestAHostRunThroughASpawnerWithoutAMapperIsRefused(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h.ex.cfg.Spawner = preflightOnly{&containerSpawner{fakeSpawner: h.sp, prefix: w.work}} // the preflight only: no ContainerView, no Inside
	if _, _, err := h.send(rootUUID, "hello", "key-wsrun-000020"); errCode(err) != "FORBIDDEN" {
		t.Fatalf("a host run through a Spawner without a mapper: %v", err)
	}
	if n := h.sp.count(); n != 0 {
		t.Fatalf("%d children started", n)
	}
}

// preflightOnly is a Spawner with the container preflight and nothing of the mapper (what a wrapper that forwards only Start and ContainerPreflight looks like).
type preflightOnly struct{ c *containerSpawner }

func (p preflightOnly) Start(sp Spec) (Child, error) { return p.c.Start(sp) }
func (p preflightOnly) ContainerPreflight(dir string) (func() error, bool) {
	return p.c.ContainerPreflight(dir)
}

// insideAll is a mapper that calls every path the workspaces' (as when the host's home lies in the state tree).
type insideAll struct{ *viewSpawner }

func (insideAll) Inside(string) bool { return true }

// Task #1657 (#1648 P3-3): a host run whose transcript the mapper names as the workspaces' is refused, even when the host's own transcript check admits it.
func TestAHostRunOnATranscriptTheMapperCallsTheWorkspacesIsRefused(t *testing.T) {
	h, vs, w := wsHarness(t, nil)
	sub := filepath.Join(w.root, "sub")
	w.session(t, sub, rootUUID)
	h.ex.cfg.Spawner = insideAll{vs}
	if _, _, err := h.send(rootUUID, "hello", "key-wsrun-000021"); errCode(err) != "FORBIDDEN" {
		t.Fatalf("a host run on a transcript inside the workspaces' tree: %v", err)
	}
	if n := h.sp.count(); n != 0 {
		t.Fatalf("%d children started", n)
	}
}
