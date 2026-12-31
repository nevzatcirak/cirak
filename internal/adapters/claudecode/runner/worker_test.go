package runner

import (
	"context"
	"errors"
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

// ADR-035 slice S2 (D61) at the runner: profile selection by directory and creation record (Q9), the worker argv and its
// checker, the closed worker environment, the worker limits, the start refusals (temp directory, pinned settings, sandbox,
// free space, OpenCode layout, charset), the worker post-init check and create under a worker root. A fake spawner stands in
// for the claude binary; the homes, roots, config directories and the record are REAL temp directories.

const workerUUID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"

type fakeWorkerHost struct {
	mu         sync.Mutex
	lifecycle  []string
	gh         []string
	tmpErr     error
	pinErr     error
	free       uint64
	pinned     map[string]string
	tmps       []string
	recordErr  error
	recordUIDs []uint32
}

func (f *fakeWorkerHost) ListNames(dir string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(dir, "/"+claudecode.WorkerGHDir) {
		return slices.Clone(f.gh), nil
	}
	return slices.Clone(f.lifecycle), nil
}

func (f *fakeWorkerHost) EnsureTmp(p string, uid uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tmps = append(f.tmps, p)
	return f.tmpErr
}

func (f *fakeWorkerHost) PinConfig(dir string, uid uint32, content string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pinned == nil {
		f.pinned = map[string]string{}
	}
	f.pinned[dir] = content
	return f.pinErr
}

func (f *fakeWorkerHost) FreeBytes(string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.free, nil
}

func (f *fakeWorkerHost) Record(r claudecode.WorkerRecord, uuid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordErr != nil {
		return f.recordErr
	}
	f.recordUIDs = append(f.recordUIDs, r.UID)
	p := filepath.Join(r.Dir, uuid)
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		return err
	}
	return os.Chmod(p, 0o600)
}

// sandboxFS answers lstat for bwrap and socat in /usr/bin (root-owned executables), nothing else.
type sandboxFS struct{ missing string }

func (s sandboxFS) Lstat(p string) (claudecode.FileInfo, error) {
	if (p == "/usr/bin/bwrap" || p == "/usr/bin/socat") && filepath.Base(p) != s.missing {
		return claudecode.FileInfo{Mode: 0o755, UID: 0, Nlink: 1}, nil
	}
	return claudecode.FileInfo{}, os.ErrNotExist
}

type workerWorld struct {
	*rootWorld
	rootA, rootB, base, recDir string
}

func newWorkerWorld(t *testing.T) *workerWorld {
	t.Helper()
	w := &workerWorld{rootWorld: newRootWorld(t)}
	w.rootA, w.rootB = filepath.Join(w.root, "wa"), filepath.Join(w.root, "wb")
	w.base = filepath.Join(w.home, ".local", "state", "cirak", "claude-worker")
	for _, d := range []string{w.rootA, w.rootB, filepath.Join(w.base, "wa", "projects"), filepath.Join(w.base, "wb", "projects")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.recDir = private(t, "rec")
	return w
}

// workerSession writes the transcript a worker run's CLI writes: under that worker's CLAUDE_CONFIG_DIR.
func (w *workerWorld) workerSession(t *testing.T, worker, dir, uuid string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	nd := filepath.Join(w.base, worker, "projects", encodeDir(dir))
	if err := os.MkdirAll(nd, 0o700); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(nd, uuid+".jsonl")
	if err := os.WriteFile(tr, []byte("never read by the bridge"), 0o600); err != nil {
		t.Fatal(err)
	}
	return tr
}

func (w *workerWorld) record(t *testing.T, uuid string) {
	t.Helper()
	p := filepath.Join(w.recDir, uuid)
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

type workerHarness struct {
	*dynHarness
	ww     *workerWorld
	host   *fakeWorkerHost
	policy claudecode.WorkerPolicy
	cfg    Config
}

func workerPolicyFor(w *workerWorld) claudecode.WorkerPolicy {
	return claudecode.WorkerPolicy{Home: w.home, Deny: []string{"/data/ocdata"}, Roots: []string{w.rootA, w.rootB}, Lifecycle: w.root,
		Egress: []string{"github.com", "proxy.golang.org"}, ConfigBase: w.base,
		OpenCode: []string{w.home + "/.config/opencode", w.home + "/.local/share/opencode"}, CommandDirs: []string{"/usr/local/libexec"}}
}

func newWorkerHarness(t *testing.T, w *workerWorld, mod func(*claudecode.WorkerRuntime), cfgMods ...func(*Config)) *workerHarness {
	t.Helper()
	h := &workerHarness{ww: w, host: &fakeWorkerHost{lifecycle: []string{"wa", "wb", "oc", claudecode.WorkerGHDir}, gh: []string{"wa", "wb"}, free: 8 << 30}}
	h.policy = workerPolicyFor(w)
	discs := map[string]*claudecode.Discovery{}
	for _, r := range h.policy.Roots {
		name, _ := claudecode.WorkerName(r)
		discs[r] = &claudecode.Discovery{FS: claudecode.OSTree{}, Home: w.home, Roots: []string{r}, ConfigRoot: h.policy.ConfigDir(name)}
	}
	wr := &claudecode.WorkerRuntime{Policy: h.policy, Host: h.host, Record: claudecode.WorkerRecord{Dir: w.recDir, UID: uint32(os.Getuid())},
		Resolve: func(ctx context.Context, root, uuid string) (claudecode.Admitted, error) {
			if d := discs[root]; d != nil {
				return d.Resolve(ctx, uuid)
			}
			return claudecode.Admitted{}, claudecode.ErrNotAdmitted
		},
		Exists: func(ctx context.Context, root, uuid string) (bool, error) { return discs[root].Exists(ctx, uuid) },
		RunMax: 2 * time.Hour, SandboxFS: sandboxFS{}}
	if mod != nil {
		mod(wr)
	}
	h.dynHarness = newDynHarnessWith(t, w.rootWorld, func(c *Config) {
		c.SingleUser.Worker = wr
		for _, m := range cfgMods {
			m(c)
		}
	})
	h.ex.cfg.SingleUser.Exists = h.disc.Exists
	return h
}

// newDynHarnessWith is newDynHarness with a hook on the configuration before New validates it.
func newDynHarnessWith(t *testing.T, w *rootWorld, mod func(*Config)) *dynHarness {
	t.Helper()
	h, err := tryDynHarness(t, w, mod)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func tryDynHarness(t *testing.T, w *rootWorld, mod func(*Config)) (*dynHarness, error) {
	t.Helper()
	h := &dynHarness{t: t, w: w, sp: newFakeSpawner()}
	h.disc = &claudecode.Discovery{FS: claudecode.OSTree{}, Home: w.home, Roots: []string{w.root}}
	h.resolv = func(ctx context.Context, uuid string) (claudecode.Admitted, error) { return h.disc.Resolve(ctx, uuid) }
	sc := claudecode.DefaultStoreConfig()
	cfg := Config{Wrapper: wrapperPath, FS: &rootFS{wrapper: wrapperPath}, Env: claudecode.EnvConfig{Home: w.home, Lang: "C.UTF-8"}, MaxTurns: 20,
		AllowedVersions: []string{"2.1.322"}, Tools: []string{"Read", "Glob", "Grep"}, Spawner: h.sp,
		RunMax: 10 * time.Second, Grace: 10 * time.Second, CloseWait: 10 * time.Second, MaxChildren: 4,
		SingleUser: &claudecode.SingleUserRuntime{Home: w.home, UID: 1000, Deny: []string{"/data/ocdata"}, Resolve: h.resolv, Tree: claudecode.OSTree{}}}
	s3(&cfg, &sc)
	if mod != nil {
		mod(&cfg)
	}
	st, err := claudecode.OpenStore(private(t, "hist"), sc)
	if err != nil {
		t.Fatal(err)
	}
	if h.locks, err = NewLazyLocks(private(t, "locks")); err != nil {
		t.Fatal(err)
	}
	cfg.History, cfg.Locks = st, h.locks
	if h.ex, err = New(cfg); err != nil {
		h.locks.Close()
		st.Close()
		return nil, err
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
	return h, nil
}

func workerInit(uuid, cwd string, mods ...string) string {
	tools, mode := `["Read","Glob","Grep","Edit","Write","Bash"]`, "dontAsk"
	for _, m := range mods {
		if k, v, ok := strings.Cut(m, "="); ok && k == "tools" {
			tools = v
		} else if ok && k == "mode" {
			mode = v
		}
	}
	return fmt.Sprintf(`{"type":"system","subtype":"init","session_id":%q,"cwd":%q,"claude_code_version":"2.1.322","tools":%s,"mcp_servers":[],"plugins":[],"apiKeySource":"none","permissionMode":%q}`, uuid, cwd, tools, mode)
}

func workerResult(uuid string) string {
	return `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + uuid + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`
}

func (h *workerHarness) expectedRun(t *testing.T, root, d string) claudecode.WorkerRun {
	t.Helper()
	r, err := h.policy.Run(root, d, h.host.lifecycle, h.host.gh)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (h *workerHarness) onlySpec(t *testing.T) Spec {
	t.Helper()
	h.sp.mu.Lock()
	defer h.sp.mu.Unlock()
	if len(h.sp.specs) != 1 {
		t.Fatalf("%d execs, want 1", len(h.sp.specs))
	}
	return h.sp.specs[0]
}

func TestWorkerRecordedSessionGetsTheWorkerArgvAndEnvironment(t *testing.T) {
	w := newWorkerWorld(t)
	d := filepath.Join(w.rootB, "repo")
	tr := w.workerSession(t, "wb", d, workerUUID)
	w.record(t, workerUUID)
	h := newWorkerHarness(t, w, nil)
	x, _, err := h.send(workerUUID, "work", "key-worker-00001")
	if err != nil {
		t.Fatalf("a recorded worker session was refused: %v", err)
	}
	finishWith(h.dynHarness, d, workerInit(workerUUID, d), workerResult(workerUUID))
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view %+v", y)
	}
	spec := h.onlySpec(t)
	run := h.expectedRun(t, w.rootB, d)
	want, err := claudecode.BuildWorkerArgv(claudecode.WorkerArgvConfig{UUID: workerUUID, MaxTurns: 300, Transcript: tr, Run: run})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(spec.Argv, want) || spec.Dir != d {
		t.Fatalf("argv %q in %s\nwant %q", spec.Argv, spec.Dir, want)
	}
	if err := claudecode.CheckArgvWorker(spec.Argv, run); err != nil {
		t.Fatal(err)
	}
	wantEnv, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: w.home, Lang: "C.UTF-8", Worker: claudecode.WorkerEnvOf(run)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(spec.Env, wantEnv) {
		t.Fatalf("env %q\nwant %q", spec.Env, wantEnv)
	}
	for _, kv := range spec.Env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok && (len(v) > 16 || v != "/tmp/cw-wb") {
			t.Fatalf("TMPDIR %q", v)
		}
	}
	// the start checked the temp directory and pinned the worker's user settings
	user, _ := claudecode.RenderWorkerUserSettings(run)
	if h.host.pinned[run.ConfigDir] != user || !slices.Equal(h.host.tmps, []string{"/tmp/cw-wb"}) {
		t.Fatalf("pinned %v tmps %v", h.host.pinned, h.host.tmps)
	}
}

func TestWorkerRootWithoutARecordKeepsTheReadOnlyArgv(t *testing.T) {
	for name, dir := range map[string]func(*workerWorld) string{
		"unrecorded session under a worker root": func(w *workerWorld) string { return filepath.Join(w.rootB, "repo") },
		"sibling outside every worker root":      func(w *workerWorld) string { return filepath.Join(w.root, "wbb", "repo") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorkerWorld(t)
			d := dir(w)
			tr := w.session(t, d, rootUUID) // in ~/.claude: an interactive session, not created by Cirak
			w.record(t, rootUUID)           // even a record does not make a ~/.claude session a worker session
			h := newWorkerHarness(t, w, nil)
			x, _, err := h.send(rootUUID, "read", "key-worker-00002")
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			finishWith(h.dynHarness, d, initFor(rootUUID, d), workerResult(rootUUID))
			if y := h.wait(x.ID); y.State != "completed" {
				t.Fatalf("final view %+v", y)
			}
			spec := h.onlySpec(t)
			want, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: rootUUID, MaxTurns: 20, Root: d, Tools: []string{"Read", "Glob", "Grep"},
				SingleUser: &claudecode.SingleUser{Home: w.home, Transcript: tr, Deny: []string{"/data/ocdata"}}})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(spec.Argv, want) || claudecode.CheckArgvSingleUser(spec.Argv, w.home, []string{"/data/ocdata"}) != nil {
				t.Fatalf("argv %q\nwant today's read-only %q", spec.Argv, want)
			}
			wantEnv, _ := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: w.home, Lang: "C.UTF-8", SingleUser: true})
			if !slices.Equal(spec.Env, wantEnv) {
				t.Fatalf("env %q, want today's %q", spec.Env, wantEnv)
			}
			if len(h.host.tmps) != 0 || len(h.host.pinned) != 0 {
				t.Fatal("a read-only run touched the worker host")
			}
		})
	}
}

func TestWorkerSessionInTheConfigTreeNeedsAValidRecord(t *testing.T) {
	for name, forge := range map[string]func(t *testing.T, w *workerWorld){
		"no record": func(t *testing.T, w *workerWorld) {},
		"symlinked record": func(t *testing.T, w *workerWorld) {
			target := filepath.Join(t.TempDir(), "x")
			if err := os.WriteFile(target, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(w.recDir, workerUUID)); err != nil {
				t.Fatal(err)
			}
		},
		"record mode 0644": func(t *testing.T, w *workerWorld) {
			w.record(t, workerUUID)
			if err := os.Chmod(filepath.Join(w.recDir, workerUUID), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"record under an upper-case name": func(t *testing.T, w *workerWorld) {
			w.record(t, strings.ToUpper(workerUUID))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorkerWorld(t)
			w.workerSession(t, "wb", filepath.Join(w.rootB, "repo"), workerUUID)
			forge(t, w)
			h := newWorkerHarness(t, w, nil)
			if _, _, err := h.send(workerUUID, "p", "key-worker-00003"); errCode(err) != "NOT_FOUND" {
				t.Fatalf("an unrecorded worker-tree session = %v", err)
			}
			if h.sp.count() != 0 {
				t.Fatal("exec without a record")
			}
		})
	}
}

func TestWorkerRecordSurvivesARestart(t *testing.T) {
	w := newWorkerWorld(t)
	d := filepath.Join(w.rootA, "r")
	w.workerSession(t, "wa", d, workerUUID)
	w.record(t, workerUUID)
	for i := 0; i < 2; i++ { // a fresh manager over the same state directory
		h := newWorkerHarness(t, w, nil)
		x, _, err := h.send(workerUUID, "p", fmt.Sprintf("key-worker-1000%d", i))
		if err != nil {
			t.Fatalf("manager %d: %v", i, err)
		}
		finishWith(h.dynHarness, d, workerInit(workerUUID, d), workerResult(workerUUID))
		h.wait(x.ID)
		if spec := h.onlySpec(t); !slices.Contains(spec.Argv, "dontAsk") || !slices.Contains(spec.Argv, "--allowedTools") {
			t.Fatalf("manager %d did not use the worker argv: %q", i, spec.Argv)
		}
	}
}

func TestWorkerPathCharsetIsRefusedAtSelectionWithNoExec(t *testing.T) {
	w := newWorkerWorld(t)
	d := filepath.Join(w.rootB, "a b")
	w.session(t, d, rootUUID)
	h := newWorkerHarness(t, w, nil)
	_, _, err := h.send(rootUUID, "p", "key-worker-00004")
	if errCode(err) != "INVALID_INPUT" || !strings.Contains(err.Error(), "worker_path_charset") {
		t.Fatalf("a d outside the charset = %v", err)
	}
	if h.sp.count() != 0 {
		t.Fatal("exec after a charset refusal (no fall back to the read-only argv)")
	}
}

func TestWorkerStartRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		mod  func(*workerHarness)
		code string
	}{
		"free space below min_free": {func(h *workerHarness) { h.host.free = 1 << 30 }, "SESSION_LIMIT"},
		"temp directory check":      {func(h *workerHarness) { h.host.tmpErr = errors.New("symlink") }, "FORBIDDEN"},
		"config directory check":    {func(h *workerHarness) { h.host.pinErr = errors.New("mode") }, "FORBIDDEN"},
		"bwrap missing":             {func(h *workerHarness) { h.ex.cfg.SingleUser.Worker.SandboxFS = sandboxFS{missing: "bwrap"} }, "FORBIDDEN"},
		"socat missing":             {func(h *workerHarness) { h.ex.cfg.SingleUser.Worker.SandboxFS = sandboxFS{missing: "socat"} }, "FORBIDDEN"},
		"OpenCode layout lost":      {func(h *workerHarness) { h.ex.cfg.SingleUser.Worker.Policy.OpenCode = nil }, "FORBIDDEN"},
		"bad lifecycle name":        {func(h *workerHarness) { h.host.lifecycle = append(h.host.lifecycle, "a b") }, "FORBIDDEN"},
		"bad credential name":       {func(h *workerHarness) { h.host.gh = append(h.host.gh, "lost+found") }, "FORBIDDEN"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorkerWorld(t)
			d := filepath.Join(w.rootB, "repo")
			w.workerSession(t, "wb", d, workerUUID)
			w.record(t, workerUUID)
			h := newWorkerHarness(t, w, nil)
			tc.mod(h)
			_, _, err := h.send(workerUUID, "p", "key-worker-00005")
			if errCode(err) != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
			if tc.code == "SESSION_LIMIT" && !strings.Contains(err.Error(), "disk_low") {
				t.Fatalf("reason %v", err)
			}
			if h.sp.count() != 0 {
				t.Fatal("exec after a start refusal")
			}
		})
	}
}

func TestWorkerPostInitNeedsDontAskAndTheSixTools(t *testing.T) {
	for name, init := range map[string]string{
		"permission mode default": workerInit(workerUUID, "@D@", "mode=default"),
		"permission mode bypass":  workerInit(workerUUID, "@D@", "mode=bypassPermissions"),
		"read-only tools":         workerInit(workerUUID, "@D@", `tools=["Read","Glob","Grep"]`),
		"a seventh tool":          workerInit(workerUUID, "@D@", `tools=["Read","Glob","Grep","Edit","Write","Bash","WebFetch"]`),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorkerWorld(t)
			d := filepath.Join(w.rootB, "repo")
			w.workerSession(t, "wb", d, workerUUID)
			w.record(t, workerUUID)
			h := newWorkerHarness(t, w, nil)
			x, _, err := h.send(workerUUID, "p", "key-worker-00006")
			if err != nil {
				t.Fatal(err)
			}
			c := h.sp.child(t, d)
			c.emit(strings.ReplaceAll(init, "@D@", d))
			c.emit(workerResult(workerUUID))
			c.finish(Exit{Code: 0})
			if y := h.wait(x.ID); y.State != "unknown" {
				t.Fatalf("a worker init with %s ended %s, want unknown", name, y.State)
			}
		})
	}
}

func TestWorkerLimitsReplaceTheReadOnlyOnesOnlyForWorkerRuns(t *testing.T) {
	w := newWorkerWorld(t)
	dw := filepath.Join(w.rootB, "repo")
	w.workerSession(t, "wb", dw, workerUUID)
	w.record(t, workerUUID)
	dr := filepath.Join(w.root, "plain")
	w.session(t, dr, rootUUID)
	h := newWorkerHarness(t, w, func(wr *claudecode.WorkerRuntime) { wr.MaxTurns, wr.MaxBudgetUSD = 777, "9.5" })
	xw, _, err := h.send(workerUUID, "p", "key-worker-00007")
	if err != nil {
		t.Fatal(err)
	}
	xr, _, err := h.send(rootUUID, "p", "key-worker-00008")
	if err != nil {
		t.Fatal(err)
	}
	h.ex.mu.Lock()
	rw, rr := h.ex.runs[xw.ID], h.ex.runs[xr.ID]
	h.ex.mu.Unlock()
	rw.mu.Lock()
	wMax := rw.runMax
	rw.mu.Unlock()
	rr.mu.Lock()
	rMax := rr.runMax
	rr.mu.Unlock()
	if wMax != 2*time.Hour || rMax != 0 {
		t.Fatalf("runMax worker %v, read-only %v (0 = the read-only RunMax)", wMax, rMax)
	}
	finishWith(h.dynHarness, dw, workerInit(workerUUID, dw), workerResult(workerUUID))
	finishWith(h.dynHarness, dr, initFor(rootUUID, dr), workerResult(rootUUID))
	h.wait(xw.ID)
	h.wait(xr.ID)
	h.sp.mu.Lock()
	specs := slices.Clone(h.sp.specs)
	h.sp.mu.Unlock()
	for _, s := range specs {
		turns := s.Argv[slices.Index(s.Argv, "--max-turns")+1]
		budget := ""
		if i := slices.Index(s.Argv, "--max-budget-usd"); i >= 0 {
			budget = s.Argv[i+1]
		}
		switch s.Dir {
		case dw:
			if turns != "777" || budget != "9.5" {
				t.Errorf("worker run turns %s budget %q", turns, budget)
			}
		case dr:
			if turns != "20" || budget != "" {
				t.Errorf("read-only run turns %s budget %q", turns, budget)
			}
		}
	}
}

func TestWorkerConfigurationBoundsAtNew(t *testing.T) {
	w := newWorkerWorld(t)
	for name, mod := range map[string]func(*claudecode.WorkerRuntime){
		"run max over 24h": func(wr *claudecode.WorkerRuntime) { wr.RunMax = 24*time.Hour + time.Second },
		"run max under 1m": func(wr *claudecode.WorkerRuntime) { wr.RunMax = 30 * time.Second },
		"turns 1001":       func(wr *claudecode.WorkerRuntime) { wr.MaxTurns = 1001 },
		"bad budget":       func(wr *claudecode.WorkerRuntime) { wr.MaxBudgetUSD = "-1" },
		"no OpenCode":      func(wr *claudecode.WorkerRuntime) { wr.Policy.OpenCode = nil },
		"no host":          func(wr *claudecode.WorkerRuntime) { wr.Host = nil },
		"no discovery":     func(wr *claudecode.WorkerRuntime) { wr.Resolve = nil },
	} {
		wr := &claudecode.WorkerRuntime{Policy: workerPolicyFor(w), Host: &fakeWorkerHost{},
			Resolve: func(context.Context, string, string) (claudecode.Admitted, error) {
				return claudecode.Admitted{}, claudecode.ErrNotAdmitted
			},
			Exists: func(context.Context, string, string) (bool, error) { return false, nil }}
		mod(wr)
		if _, err := tryDynHarness(t, w.rootWorld, func(c *Config) { c.SingleUser.Worker = wr }); err == nil {
			t.Errorf("%s: New accepted", name)
		}
	}
	// the defaults: 300 turns, 3 h, 4 GiB
	h := newWorkerHarness(t, w, func(wr *claudecode.WorkerRuntime) { wr.RunMax = 0 })
	got := h.ex.cfg.SingleUser.Worker
	if got.MaxTurns != 300 || got.RunMax != 3*time.Hour || got.MinFree != 4<<30 {
		t.Fatalf("defaults %d %v %d", got.MaxTurns, got.RunMax, got.MinFree)
	}
}

// The runner selects the ONE checker of the run's profile: a worker argv for a read-only run, a read-only argv for a worker
// run and a worker argv for a create are refused at exec time (3.5: a switch, never an ||).
func TestRunnerCheckerFollowsTheProfile(t *testing.T) {
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, nil)
	d := filepath.Join(w.rootB, "repo")
	wrun := h.expectedRun(t, w.rootB, d)
	tr := filepath.Join(w.base, "wb", "projects", encodeDir(d), workerUUID+".jsonl")
	workerArgv, err := claudecode.BuildWorkerArgv(claudecode.WorkerArgvConfig{UUID: workerUUID, MaxTurns: 300, Transcript: tr, Run: wrun})
	if err != nil {
		t.Fatal(err)
	}
	roTr := filepath.Join(w.home, ".claude", "projects", encodeDir(d), workerUUID+".jsonl")
	readOnly, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: workerUUID, MaxTurns: 20, Root: d, Tools: []string{"Read", "Glob", "Grep"},
		SingleUser: &claudecode.SingleUser{Home: w.home, Transcript: roTr, Deny: []string{"/data/ocdata"}}})
	if err != nil {
		t.Fatal(err)
	}
	workerRun := &run{e: h.ex, worker: &wrun}
	readOnlyRun := &run{e: h.ex}
	createRun := &run{e: h.ex, create: true}
	if err := h.ex.checkArgv(workerRun, workerArgv); err != nil {
		t.Fatalf("a worker run refuses its own argv: %v", err)
	}
	if err := h.ex.checkArgv(readOnlyRun, readOnly); err != nil {
		t.Fatalf("a read-only run refuses its own argv: %v", err)
	}
	if h.ex.checkArgv(readOnlyRun, workerArgv) == nil {
		t.Error("a read-only run accepts the worker argv")
	}
	if h.ex.checkArgv(workerRun, readOnly) == nil {
		t.Error("a worker run accepts the read-only argv")
	}
	if h.ex.checkArgv(createRun, workerArgv) == nil {
		t.Error("a create run accepts the worker argv")
	}
}

func TestWorkerCreateUsesTheWorkerConfigDirAndRecordsTheSession(t *testing.T) {
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, nil)
	uuids := []string{newUUID1}
	h.ex.cfg.NewUUID = func() (string, error) { u := uuids[0]; uuids = uuids[1:]; return u, nil }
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
	c.emit(bootstrapInit(newUUID1, d))
	w.workerSession(t, "wb", d, newUUID1) // the CLI writes under CLAUDE_CONFIG_DIR
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if o.err != nil || !o.res.Admitted || o.res.Profile != "worker" {
		t.Fatalf("result %+v %v", o.res, o.err)
	}
	spec := h.onlySpec(t)
	if err := claudecode.CheckArgvCreate(spec.Argv, w.home, []string{"/data/ocdata"}); err != nil {
		t.Fatalf("the worker create bootstrap is not the create shape: %v", err)
	}
	if !slices.Contains(spec.Env, "CLAUDE_CONFIG_DIR="+filepath.Join(w.base, "wb")) {
		t.Fatalf("bootstrap env %q has no worker CLAUDE_CONFIG_DIR", spec.Env)
	}
	if !(claudecode.WorkerRecord{Dir: w.recDir, UID: uint32(os.Getuid())}).Has(newUUID1) {
		t.Fatal("the created session is not recorded")
	}
	if _, ok := h.host.pinned[filepath.Join(w.base, "wb")]; !ok {
		t.Fatal("the worker user settings were not pinned before the bootstrap")
	}
	// the next send_prompt runs the worker profile (in the same directory: forget the bootstrap child first)
	h.sp.mu.Lock()
	delete(h.sp.byDir, d)
	h.sp.mu.Unlock()
	x, _, err := h.send(newUUID1, "first", "key-worker-00009")
	if err != nil {
		t.Fatal(err)
	}
	finishWith(h.dynHarness, d, workerInit(newUUID1, d), workerResult(newUUID1))
	h.wait(x.ID)
	h.sp.mu.Lock()
	second := h.sp.specs[len(h.sp.specs)-1]
	h.sp.mu.Unlock()
	if err := claudecode.CheckArgvWorker(second.Argv, h.expectedRun(t, w.rootB, d)); err != nil {
		t.Fatalf("the first prompt after a worker create is not a worker run: %v", err)
	}
}

func TestReadOnlyCreateHasNoWorkerConfigDirAndNoRecord(t *testing.T) {
	w := newWorkerWorld(t)
	h := newWorkerHarness(t, w, nil)
	uuids := []string{newUUID1}
	h.ex.cfg.NewUUID = func() (string, error) { u := uuids[0]; uuids = uuids[1:]; return u, nil }
	d := filepath.Join(w.root, "plain")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := make(chan createOut, 1)
	go func() {
		r, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
		ch <- createOut{r, err}
	}()
	c := h.sp.child(t, d)
	c.emit(bootstrapInit(newUUID1, d))
	w.session(t, d, newUUID1)
	c.emit(bootstrapResult(newUUID1))
	c.finish(Exit{Code: 0})
	o := await(t, ch)
	if o.err != nil || !o.res.Admitted || o.res.Profile != "read_only" {
		t.Fatalf("result %+v %v", o.res, o.err)
	}
	for _, kv := range h.onlySpec(t).Env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Fatalf("a read-only bootstrap carries %s", kv)
		}
	}
	if (claudecode.WorkerRecord{Dir: w.recDir, UID: uint32(os.Getuid())}).Has(newUUID1) || len(h.host.recordUIDs) != 0 {
		t.Fatal("a read-only create was recorded")
	}
}

func TestWorkerCreateRefusalsLeaveNoRecordAndNoExec(t *testing.T) {
	for name, tc := range map[string]struct {
		dir  func(*workerWorld) string
		mod  func(*workerHarness)
		code string
	}{
		"charset":          {func(w *workerWorld) string { return filepath.Join(w.rootB, "a b") }, nil, "INVALID_INPUT"},
		"pin fails":        {func(w *workerWorld) string { return filepath.Join(w.rootB, "p") }, func(h *workerHarness) { h.host.pinErr = errors.New("x") }, "FORBIDDEN"},
		"record fails":     {func(w *workerWorld) string { return filepath.Join(w.rootB, "p") }, func(h *workerHarness) { h.host.recordErr = errors.New("x") }, "UPSTREAM_FAILURE"},
		"OpenCode unknown": {func(w *workerWorld) string { return filepath.Join(w.rootB, "p") }, func(h *workerHarness) { h.ex.cfg.SingleUser.Worker.Policy.OpenCode = nil }, "FORBIDDEN"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorkerWorld(t)
			h := newWorkerHarness(t, w, nil)
			h.ex.cfg.NewUUID = func() (string, error) { return newUUID1, nil }
			if tc.mod != nil {
				tc.mod(h)
			}
			d := tc.dir(w)
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := h.ex.CreateSession(context.Background(), claudecode.CreateParams{Dir: d, Principal: "tester", KeyHash: "0123456789abcdef"})
			if errCode(err) != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
			if h.sp.count() != 0 {
				t.Fatal("a refused create started a child")
			}
			if tc.code != "UPSTREAM_FAILURE" && len(h.host.recordUIDs) != 0 {
				t.Fatal("a refused create was recorded")
			}
		})
	}
}

// #1055 P3: an entry under the lifecycle root whose name cannot be rendered refuses the start (fail closed) and the refusal names
// the entry, quoted, never a path; with the entry gone the same session starts.
func TestWorkerStartNamesTheUnrenderableEntry(t *testing.T) {
	for _, tc := range []struct{ entry, gh, want string }{
		{entry: "notes (old)", want: `"notes (old)" under the lifecycle root`},
		{entry: "lost+found", want: `"lost+found" under the lifecycle root`},
		{gh: "x y", want: `"x y" under the credential directory .gh`},
		{entry: "evil\x1b[2Jname", want: `"evil\x1b[2Jname"`},
	} {
		w := newWorkerWorld(t)
		d := filepath.Join(w.rootB, "repo")
		w.workerSession(t, "wb", d, workerUUID)
		w.record(t, workerUUID)
		h := newWorkerHarness(t, w, nil)
		if tc.entry != "" {
			h.host.lifecycle = append(h.host.lifecycle, tc.entry)
		}
		if tc.gh != "" {
			h.host.gh = append(h.host.gh, tc.gh)
		}
		_, _, err := h.send(workerUUID, "p", "key-worker-00031")
		if errCode(err) != "FORBIDDEN" || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), w.root) {
			t.Fatalf("entry %q/%q: %v, want a FORBIDDEN naming %s and no path", tc.entry, tc.gh, err, tc.want)
		}
		if h.sp.count() != 0 {
			t.Fatal("exec after a start refusal")
		}
	}
}

// Task #1307: the child of a worker run carries the umbrella CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC only when harness.claude.worker_account_extensions
// is off; with it on the umbrella is absent and the individual switches are set (otherwise the D81 opt-in never takes effect).
func TestWorkerRunEnvironmentFollowsTheAccountExtensionsOptIn(t *testing.T) {
	for _, account := range []bool{false, true} {
		w := newWorkerWorld(t)
		d := filepath.Join(w.rootB, "repo")
		w.workerSession(t, "wb", d, workerUUID)
		w.record(t, workerUUID)
		h := newWorkerHarness(t, w, func(rt *claudecode.WorkerRuntime) {
			rt.Policy.AccountExtensions = account
			if account {
				rt.Extensions = &memExtStore{}
			}
		})
		x, _, err := h.send(workerUUID, "work", "key-worker-env-opt1")
		if err != nil {
			t.Fatalf("account=%v: %v", account, err)
		}
		finishWith(h.dynHarness, d, workerInit(workerUUID, d), workerResult(workerUUID))
		if y := h.wait(x.ID); y.State != "completed" {
			t.Fatalf("account=%v: final view %+v", account, y)
		}
		env := h.onlySpec(t).Env
		umbrella := slices.Contains(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
		telemetry := slices.Contains(env, "DISABLE_TELEMETRY=1")
		if umbrella == account || telemetry { // D88: DISABLE_TELEMETRY=1 is in no worker or create environment
			t.Errorf("account=%v: umbrella=%v telemetry-switch=%v in %q", account, umbrella, telemetry, env)
		}
		if !slices.Contains(env, "DISABLE_AUTOUPDATER=1") || !slices.Contains(env, "DISABLE_UPDATES=1") {
			t.Errorf("account=%v: updater switches missing in %q", account, env)
		}
	}
}
