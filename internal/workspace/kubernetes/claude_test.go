package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

const (
	okStatus = `{"metadata":{},"status":"Success"}`
	wsClaude = workspace.ID("ws_cccccccccccccccccccccccccc")
)

func claudeTemplates(t *testing.T) *workspace.Templates {
	t.Helper()
	pin := "sha256:" + strings.Repeat("3", 64)
	lim := `"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}`
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{` +
		`"claude-ws":{"version":1,"image":"` + testImage + `","harnesses":["claudecode"],` + lim + `,"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"}},` +
		`"plain":{"version":1,"image":"` + testImage + `","harnesses":["claudecode"],` + lim + `,"toolchain":{"source":"image"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// fakeWrapper plays cirak-ws-run in the pod: it reads the wrapper's frames, echoes the child's data on stdout, and on the EOF frame (or an interrupt) writes its marker.
type fakeWrapper struct {
	mu     sync.Mutex
	argv   []string
	frames []byte
	marker string // "" is the honest marker of exit 0 (130 after an interrupt)
	status string // "" is Success
	extra  string // more stderr after the marker
}

func (w *fakeWrapper) serve(_ string, argv []string, stdin io.Reader, stdout, stderr io.Writer) string {
	w.mu.Lock()
	w.argv = argv
	w.mu.Unlock()
	res := wsrun.Result{GroupEmpty: true}
	for {
		typ, p, err := wsrun.ReadFrame(stdin)
		if err != nil {
			return `{"status":"Failure","reason":"InternalError"}`
		}
		w.mu.Lock()
		w.frames = append(w.frames, typ)
		w.mu.Unlock()
		if typ == wsrun.FrameData {
			_, _ = stdout.Write(p)
			continue
		}
		if typ == wsrun.FrameInt {
			res.Code, res.Signal = 130, 2
		}
		break
	}
	w.mu.Lock()
	m, st, extra := w.marker, w.status, w.extra
	w.mu.Unlock()
	if m == "" {
		m = wsrun.Marker(res)
	}
	_, _ = io.WriteString(stderr, "child said\n"+m+extra)
	if st == "" {
		st = okStatus
	}
	return st
}

func claudeRig(t *testing.T, mod func(*Config)) (*rig, *fakeWrapper) {
	t.Helper()
	r := newRig(t, func(c *Config) {
		c.Templates, c.ClaudeRunMax = claudeTemplates(t), 30*time.Minute
		c.ReapWitness = func(context.Context, workspace.ID) (bool, error) { return true, nil }
		if mod != nil {
			mod(c)
		}
	})
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsClaude, "claude-ws")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsClaude); err != nil {
		t.Fatal(err)
	}
	w := &fakeWrapper{}
	r.f.stream = w.serve
	return r, w
}

func userSpec(dir string) runner.Spec {
	return runner.Spec{Path: "/usr/bin/claude", Dir: dir, Argv: []string{"--permission-mode", "default", "-p"},
		Env: []string{"HOME=/home/someone", "CLAUDE_CONFIG_DIR=" + ClaudeDir, "PATH=/usr/bin", "LANG=C.UTF-8", "TERM=dumb"}}
}

// K8S-5 (task #2640): a Claude run in the pod is the wrapper by pods/exec: the closed environment by `env -i` (nothing of the host's: HOME, CLAUDE_CONFIG_DIR and the git
// configuration are the pod's own, PATH is dropped), the directory by --dir, the deadline; the input and its end go as the wrapper's frames, the output comes back as it is.
// The run is proven ended by the marker, the exec's status and the witness, and only then is its group empty.
func TestAClaudeRunInThePodIsTheWrapperByExecAndItsEndIsProven(t *testing.T) {
	r, w := claudeRig(t, nil)
	sp, err := r.p.ClaudeSpawner(wsClaude)
	if err != nil {
		t.Fatal(err)
	}
	c, err := sp.Start(userSpec("/work/sub"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteStdin(bytes.Repeat([]byte("a"), wsrun.MaxFrame+5)); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseStdin(); err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(c.Stdout())
	x := c.Wait()
	empty, _ := c.GroupEmpty()
	if x.Unknown || x.Code != 0 || !empty || len(out) != wsrun.MaxFrame+5 {
		t.Fatalf("exit %+v, empty %v, %d bytes out", x, empty, len(out))
	}
	want := "/usr/bin/env -i GIT_CONFIG_GLOBAL=" + docker.GitConfigPath + " HOME=" + HomeDir + " CLAUDE_CONFIG_DIR=" + ClaudeDir + " LANG=C.UTF-8 TERM=dumb " +
		docker.WrapperPath + " run --deadline-seconds 1800 --dir /work/sub -- " + docker.ClaudePath + " --permission-mode default -p"
	if got := strings.Join(w.argv, " "); got != want {
		t.Errorf("argv\n got %s\nwant %s", got, want)
	}
	if string(w.frames) != "DDE" {
		t.Errorf("frames %q", w.frames)
	}
	if err := c.Signal(runner.SigInt); err == nil {
		t.Error("a signal after the proven reap")
	}
	// the slot was given back: the next run starts
	c2, err := sp.Start(userSpec(WorkDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.Signal(runner.SigInt); err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(c2.Stdout())
	if x := c2.Wait(); x.Unknown || x.Code != 130 || x.Signal != "interrupt" || string(w.frames[3:]) != "I" {
		t.Errorf("the interrupted run: %+v, frames %q", x, w.frames)
	}
}

// Anything short of the whole proof is Exit{Unknown}: the run's guard stays held, its group is not empty and the slot is still given back.
func TestAClaudeRunThatIsNotProvenEndedIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mod     func(*Config)
		wrapper func(*fakeWrapper)
	}{
		{"no witness", func(c *Config) { c.ReapWitness = nil }, nil},
		{"the witness sees a leftover", func(c *Config) {
			c.ReapWitness = func(context.Context, workspace.ID) (bool, error) { return false, nil }
		}, nil},
		{"the witness cannot say", func(c *Config) {
			c.ReapWitness = func(context.Context, workspace.ID) (bool, error) { return true, errors.New("x") }
		}, nil},
		{"the wrapper did not end normally", nil, func(w *fakeWrapper) {
			w.status = `{"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"137"}]}}`
		}},
		{"the group is busy", nil, func(w *fakeWrapper) { w.marker = wsrun.Marker(wsrun.Result{}) }},
		{"a second separator", nil, func(w *fakeWrapper) { w.extra = "\x1e" }},
		{"bytes after the marker", nil, func(w *fakeWrapper) { w.extra = "x" }},
		{"no marker", nil, func(w *fakeWrapper) { w.marker = "plain\n" }},
		{"a marker without its newline", nil, func(w *fakeWrapper) {
			w.marker = strings.TrimSuffix(wsrun.Marker(wsrun.Result{GroupEmpty: true}), "\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, w := claudeRig(t, tc.mod)
			if tc.wrapper != nil {
				tc.wrapper(w)
			}
			sp, err := r.p.ClaudeSpawner(wsClaude)
			if err != nil {
				t.Fatal(err)
			}
			c, err := sp.Start(userSpec(WorkDir))
			if err != nil {
				t.Fatal(err)
			}
			_ = c.CloseStdin()
			_, _ = io.ReadAll(c.Stdout())
			if x := c.Wait(); !x.Unknown {
				t.Errorf("proven: %+v", x)
			}
			if empty, _ := c.GroupEmpty(); empty {
				t.Error("the group is empty")
			}
			if x := c.Wait(); !x.Unknown { // a second Wait is the first one's answer
				t.Errorf("the second wait: %+v", x)
			}
			if _, err := sp.Start(userSpec(WorkDir)); err != nil {
				t.Errorf("the slot was not given back: %v", err)
			}
		})
	}
}

// Every refusal comes before any exec of the run: a provider with no run deadline, a template without the Claude CLI, a pod that does not run, a directory that is not /work or
// below it, an environment outside the allowlist, a work run (WS-WRITE is not built here), a second run while one runs, and a worker profile whose sandbox probe fails.
func TestAClaudeRunIsRefusedBeforeAnyExec(t *testing.T) {
	ctx := context.Background()
	word := func(err error) string {
		var sr runner.StartRefusal
		if errors.As(err, &sr) {
			return sr.StartRefusedWord()
		}
		return reason(err)
	}
	r, _ := claudeRig(t, func(c *Config) { c.ClaudeRunMax = 0 })
	if _, err := r.p.ClaudeSpawner(wsClaude); reason(err) != workspace.ReasonNotBuilt {
		t.Errorf("no deadline: %v", err)
	}
	r, _ = claudeRig(t, nil)
	if _, err := r.p.Create(ctx, spec(wsA, "plain")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.ClaudeSpawner(wsA); reason(err) != workspace.ReasonAppsVolume {
		t.Errorf("no Claude CLI: %v", err)
	}
	if _, err := r.p.ClaudeSpawner(workspace.ID("ws_dddddddddddddddddddddddddd")); reason(err) != workspace.ReasonUnknown {
		t.Errorf("unknown: %v", err)
	}
	if err := r.p.Stop(ctx, wsClaude); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.ClaudeSpawner(wsClaude); reason(err) != workspace.ReasonUnavailable {
		t.Errorf("stopped: %v", err)
	}
	if err := r.p.Start(ctx, wsClaude); err != nil {
		t.Fatal(err)
	}
	sp, err := r.p.ClaudeSpawner(wsClaude)
	if err != nil {
		t.Fatal(err)
	}
	execs := func() int { return r.f.count("GET", "/exec") }
	before := execs()
	for name, s := range map[string]runner.Spec{
		"outside /work":   userSpec("/workx"),
		"not clean":       userSpec("/work/a/../../etc"),
		"relative path":   {Path: "claude", Dir: WorkDir, Argv: []string{"-p"}},
		"unknown env":     {Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"-p"}, Env: []string{"SECRET=x"}},
		"another config":  {Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"-p"}, Env: []string{"CLAUDE_CONFIG_DIR=/srv/state/x/claude"}},
		"the token":       {Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"-p"}, Env: []string{wsrun.ClaudeTokenEnv + "=x"}},
		"a work run":      {Path: "/usr/bin/claude", Dir: WorkDir, Argv: workArgv(t)},
		"the sandbox":     {Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"--permission-mode", "dontAsk", "-p"}},
		"a missing value": {Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"--permission-mode"}},
	} {
		if c, err := sp.Start(s); err == nil || c != nil {
			t.Errorf("%s: started", name)
		}
	}
	if n := execs(); n != before+2 { // the two worker-profile runs asked the probe, and nothing else ran
		t.Errorf("%d execs before the refusals' end", n-before)
	}
	if _, err := sp.Start(runner.Spec{Path: "/usr/bin/claude", Dir: WorkDir, Argv: workArgv(t)}); word(err) != workspace.ReasonNotBuilt {
		t.Errorf("a work run: %v", err)
	}
	if _, err := sp.Start(runner.Spec{Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"--permission-mode", "dontAsk", "-p"}}); word(err) != "workspace_sandbox" {
		t.Errorf("no sandbox: %v", err)
	}
	r.f.exec = func(_ string, argv []string) (string, string, string) {
		if strings.Join(argv, " ") == docker.WrapperPath+" probe-sandbox" {
			return wsrun.SandboxActive + "\n", "", okStatus
		}
		return "", "", okStatus
	}
	c, err := sp.Start(runner.Spec{Path: "/usr/bin/claude", Dir: WorkDir, Argv: []string{"--permission-mode", "dontAsk", "-p"}})
	if err != nil {
		t.Fatalf("with the sandbox: %v", err)
	}
	_, err = sp.Start(userSpec(WorkDir))
	var lim runner.StartRefusalLimit
	if word(err) != workspace.ReasonRunsFull || !errors.As(err, &lim) || lim.StartRefusedLimit() != 1 {
		t.Errorf("a second run: %v", err)
	}
	_ = c.CloseStdin()
	_, _ = io.ReadAll(c.Stdout())
	_ = c.Wait()
}

func workArgv(t *testing.T) []string {
	t.Helper()
	const uuid = "0f8fad5b-d9cb-469f-a165-70867728950e"
	argv, err := claudecode.BuildContainerWorkArgv(claudecode.ContainerWorkArgvConfig{UUID: uuid, MaxTurns: 5, Root: "/work/sub",
		Transcript: claudecode.ContainerClaude + "/projects/-work-sub/" + uuid + ".jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	return argv
}

func TestTheProviderRefusesPartPathsThatAreNotAbsoluteAndClean(t *testing.T) {
	for _, bad := range []Config{{WrapperPath: "bin/w"}, {ClaudePath: "/opt/../claude"}} {
		bad.BridgeID, bad.Templates = testBridge, claudeTemplates(t)
		if _, err := New(newFakeAPI(t).client(func() (string, error) { return "t", nil }), bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}
