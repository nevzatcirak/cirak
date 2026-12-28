package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ADR-038 W4: the Claude spawner via the Engine API's exec, tested against the fake daemon (live is W7). The in-image `claude` and `bwrap` are this test binary in
// helper mode (DOCKER_HELPER), run by the real wrapper (wsrun) inside the fake's exec.

func TestMain(m *testing.M) {
	if mode := os.Getenv("DOCKER_HELPER"); mode != "" {
		os.Exit(dockerHelper(mode))
	}
	os.Exit(m.Run())
}

func dockerHelper(mode string) int {
	switch mode {
	case "claude": // reads its prompt, writes one stream-json line, and its transcript under CLAUDE_CONFIG_DIR (U3)
		in, _ := io.ReadAll(os.Stdin)
		dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-work")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return 2
		}
		uuid := "" // the transcript is named by --resume, as the CLI names it (the environment is closed: D97 item 2)
		for i, a := range os.Args {
			if a == "--resume" && i+1 < len(os.Args) {
				uuid = strings.TrimSuffix(filepath.Base(os.Args[i+1]), ".jsonl")
			}
		}
		if uuid == "" {
			return 2
		}
		if err := os.WriteFile(filepath.Join(dir, uuid+".jsonl"), in, 0o600); err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success"}` + "\n")
		return 0
	case "claude-token": // ADR-038 A2 HP3: reports what the child sees of the Claude token (one stream-json line), never writes it anywhere else
		_, _ = io.ReadAll(os.Stdin)
		n := 0
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN=") {
				n++
			}
		}
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","seen":"` + os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") + `","n":` + string(rune('0'+n)) + "}\n")
		return 0
	case "leftover": // #1757: a dev server the run leaves behind: a child in a session of its own (it escapes the wrapper's process group), then the run ends
		_, _ = io.ReadAll(os.Stdin)
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "DOCKER_HELPER=sleep")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","pid":` + strconv.Itoa(cmd.Process.Pid) + "}\n")
		return 0
	case "leftover-group": // D122: the same dev server, left in the run's own process group (`cmd &`), with no pipe of the run's
		_, _ = io.ReadAll(os.Stdin)
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "DOCKER_HELPER=sleep")
		if err := cmd.Start(); err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","pid":` + strconv.Itoa(cmd.Process.Pid) + "}\n")
		return 0
	case "cache-write", "cache-read": // HOME-CACHE: a run's tool writes (or reads) what its cache variables name, and says what the environment gave it
		_, _ = io.ReadAll(os.Stdin)
		out := map[string]any{"type": "result", "subtype": "success"}
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok {
				for _, n := range cacheEnvNames() {
					if k == n {
						out[k] = v
					}
				}
			}
		}
		f := filepath.Join(os.Getenv("GOMODCACHE"), "example.com", "m@v1.0.0", "go.mod")
		if mode == "cache-write" {
			if err := os.MkdirAll(filepath.Dir(f), 0o770); err != nil || os.WriteFile(f, []byte("module example.com/m\n"), 0o660) != nil {
				return 2
			}
		} else if b, err := os.ReadFile(f); err != nil {
			return 7
		} else {
			out["seen"] = string(b)
		}
		b, _ := json.Marshal(out)
		_, _ = os.Stdout.Write(append(b, '\n'))
		return 0
	case "sleep":
		time.Sleep(60 * time.Second)
		return 0
	case "oom": // OOM-SENTENCE: the process the kernel picks is ended by SIGKILL, as an out-of-memory kill ends it
		_, _ = io.ReadAll(os.Stdin)
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(10 * time.Second)
		return 0
	case "ignore-int":
		signal.Ignore(syscall.SIGINT)
		time.Sleep(60 * time.Second)
		return 0
	case "true":
		return 0
	case "false":
		return 1
	}
	return 99
}

const uuidT = "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"

type execRig struct {
	*rig
	dir string // the real state directory
}

// newExecRig is a rig whose state directory is real (the fake daemon maps the container's paths onto it) and whose workspace wsA is created and running.
func newExecRig(t *testing.T, mod func(*Config)) *execRig {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wrapper runs real processes: Linux only")
	}
	dir := t.TempDir()
	tree := goodTree() // VP1: the wrapper and the Claude CLI come from the read-only volume, pinned by the template
	r := newRig(t, func(c *Config) {
		c.StateDir = dir
		c.Templates = appsTemplates(t, digestOf(t, tree), `"claude_cli":true,"agent":true`) // AG1: Claude needs the agent
		c.AppsDir = appsDir
		c.AppsFS = func(string) fs.FS { return tree }
		c.FS.(*fakeFS).dirTree(appsDir, FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000})
		c.ClaudeRunMax = 60 * time.Second
		c.ClaudeReapWitness = func(context.Context, workspace.ID) (bool, error) { return true, nil } // a witness that sees nothing left (W4 fix #1173)
		if mod != nil {
			mod(c)
		}
	})
	r.fs.files[dir] = stateDirInfo()
	for _, d := range []string{"work/sub", "claude", "cache"} {
		if err := os.MkdirAll(filepath.Join(dir, string(wsA), d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if _, err := r.p.Create(ctx, workspace.Spec{ID: wsA, Template: "claude-ws", Root: "/srv/work/proj"}); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	return &execRig{rig: r, dir: dir}
}

func (r *execRig) spec(extraEnv ...string) runner.Spec {
	return runner.Spec{
		Path: "/opt/claude/bin/claude", // the host's binary: never used inside the container
		Argv: []string{"-p", "--permission-mode", "default", "--resume", "/x/projects/-work/" + uuidT + ".jsonl", "--output-format", "stream-json", "--settings", `{"permissions":{"deny":["Read(/etc/**)"]}, "a b":"c'd"}`, "--max-turns", "5"},
		Env:  append([]string{"PATH=/usr/bin:/bin", "HOME=/home/ws", "LANG=C.UTF-8", "TERM=dumb", "CLAUDE_CONFIG_DIR=" + filepath.Join(r.dir, string(wsA), "claude")}, extraEnv...),
		Dir:  filepath.Join(r.dir, string(wsA), "work", "sub"),
	}
}

func (r *execRig) execBodies() []map[string]any {
	r.d.Mu.Lock()
	defer r.d.Mu.Unlock()
	var out []map[string]any
	for _, rq := range r.d.Reqs {
		if strings.HasSuffix(rq.Path, "/exec") {
			var b map[string]any
			_ = json.Unmarshal(rq.Body, &b)
			if c := strs(b["Cmd"]); len(c) == 2 && strings.HasPrefix(c[0], AppsMount+"/bin/") && (c[1] == "version" || c[1] == "--version") {
				continue // VP1: the start-time probe of an app is not one of the run's execs
			}
			if c := strs(b["Cmd"]); len(c) >= 2 && c[0] == AgentPath && c[1] == "holders" {
				continue // AG1: the holder question before a start is not one of the run's execs (agent_test.go reads it)
			}
			out = append(out, b)
		}
	}
	return out
}

func (r *execRig) spawner(t *testing.T) runner.Spawner {
	t.Helper()
	sp, err := r.p.ClaudeSpawner(wsA)
	if err != nil {
		t.Fatalf("ClaudeSpawner: %v", err)
	}
	return sp
}

func waitExit(t *testing.T, c runner.Child, bound time.Duration) runner.Exit {
	t.Helper()
	done := make(chan runner.Exit, 1)
	go func() {
		_, _ = io.Copy(io.Discard, c.Stdout())
		done <- c.Wait()
	}()
	select {
	case x := <-done:
		return x
	case <-time.After(bound):
		t.Fatalf("the child did not end within %v", bound)
	}
	return runner.Exit{}
}

// W4 row 1: the Spec maps to the exec body exactly. The environment is the Spec's, closed (CLAUDE_CONFIG_DIR is the bind target, nothing is added), the working
// directory is the Spec's Dir mapped into the container, and the command is the wrapper around the in-image claude with the Spec's argv byte for byte (row 3: the
// worker profile's argv is unchanged).
func TestTheSpecMapsToTheExecBodyExactly(t *testing.T) {
	r := newExecRig(t, nil)
	s := r.spec()
	c, err := r.spawner(t).Start(s)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := c.WriteStdin([]byte("prompt")); err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	bodies := r.execBodies()
	if len(bodies) != 1 {
		t.Fatalf("exec bodies %d, want 1 (no sandbox probe for a profile that is not the worker's)", len(bodies))
	}
	wantEnv := []any{"HOME=/home/ws", "LANG=C.UTF-8", "TERM=dumb", "CLAUDE_CONFIG_DIR=/home/ws/.claude"} // PATH is the image's (D97 item 2)
	cmd := []any{WrapperPath, "run", "--deadline-seconds", "60", "--", ClaudePath}
	for _, a := range s.Argv {
		cmd = append(cmd, a)
	}
	want := map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": false, "Env": wantEnv, "WorkingDir": "/work/sub", "Cmd": cmd}
	if !reflect.DeepEqual(bodies[0], want) {
		g, _ := json.Marshal(bodies[0])
		w, _ := json.Marshal(want)
		t.Fatalf("exec body\n got %s\nwant %s", g, w)
	}
}

// The mapping refuses, before any exec exists, a Dir outside the workspace's work directory, a second CLAUDE_CONFIG_DIR, a relative path, and an unknown workspace.
func TestTheSpawnerRefusesWhatItCannotMapAndExecsNothing(t *testing.T) {
	r := newExecRig(t, nil)
	sp := r.spawner(t)
	for name, mod := range map[string]func(*runner.Spec){
		"a Dir outside the work directory":          func(s *runner.Spec) { s.Dir = filepath.Join(r.dir, string(wsA), "claude") },
		"a Dir that climbs out":                     func(s *runner.Spec) { s.Dir = filepath.Join(r.dir, string(wsA), "work") + "/../claude" },
		"a Dir of another root":                     func(s *runner.Spec) { s.Dir = "/srv/work/proj" },
		"a sibling of the work directory":           func(s *runner.Spec) { s.Dir = filepath.Join(r.dir, string(wsA), "work2", "sub") },
		"two CLAUDE_CONFIG_DIR":                     func(s *runner.Spec) { s.Env = append(s.Env, "CLAUDE_CONFIG_DIR=/elsewhere") },
		"an environment entry without its equals":   func(s *runner.Spec) { s.Env = append(s.Env, "NOEQUALS") },
		"a relative path":                           func(s *runner.Spec) { s.Path = "claude" },
		"a newline in an environment entry":         func(s *runner.Spec) { s.Env = append(s.Env, "X=a\nb") },
		"CLAUDE_CONFIG_DIR not the workspace's own": func(s *runner.Spec) { s.Env[4] = "CLAUDE_CONFIG_DIR=/var/lib/cirak/claude" },
	} {
		s := r.spec()
		mod(&s)
		if _, err := sp.Start(s); err == nil {
			t.Errorf("%s: started", name)
		}
	}
	if n := len(r.execBodies()); n != 0 {
		t.Fatalf("%d execs were created for refused specs", n)
	}
	if _, err := r.p.ClaudeSpawner(wsB); err == nil {
		t.Fatal("a spawner for an unknown workspace")
	}
}

// W4 row 2 (U3 against the fake): the CLI inside the container writes under CLAUDE_CONFIG_DIR=/home/ws/.claude, and the transcript appears in the HOST path the
// Bridge's readers use, <state_dir>/<id>/claude.
func TestTheTranscriptAppearsInTheHostPath(t *testing.T) {
	r := newExecRig(t, nil)
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteStdin([]byte(`{"type":"user","message":{"role":"user","content":"hello"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	out, _ := io.ReadAll(c.Stdout())
	x := c.Wait()
	if x.Unknown || x.Code != 0 || string(out) != `{"type":"result","subtype":"success"}`+"\n" {
		t.Fatalf("exit %+v, stdout %q", x, out)
	}
	b, err := os.ReadFile(filepath.Join(r.dir, string(wsA), "claude", "projects", "-work", uuidT+".jsonl"))
	if err != nil || !strings.Contains(string(b), `"content":"hello"`) {
		t.Fatalf("the transcript is not in the host path: %v %q", err, b)
	}
	if empty, err := c.GroupEmpty(); err != nil || !empty {
		t.Fatalf("a reaped child's group: %v %v", empty, err)
	}
}

// W4 row 4 (U4): an interrupt stops the child, and the wrapper's marker proves it was reaped; only then is the group empty and a signal refused.
func TestAnInterruptStopsTheChildAndProvesItReaped(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.ClaudeMode = "sleep"
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	time.Sleep(300 * time.Millisecond)
	if empty, _ := c.GroupEmpty(); empty {
		t.Fatal("a running child's group reads empty")
	}
	if err := c.Signal(runner.SigInt); err != nil {
		t.Fatal(err)
	}
	x := waitExit(t, c, 20*time.Second)
	if x.Unknown || x.Signal != syscall.SIGINT.String() || x.Code != 130 {
		t.Fatalf("exit %+v", x)
	}
	if empty, err := c.GroupEmpty(); err != nil || !empty {
		t.Fatalf("group %v %v", empty, err)
	}
	if err := c.Signal(runner.SigInt); err == nil {
		t.Fatal("a signal after the proven reap was sent")
	}
	if c.Pid() <= 900100 { // the fake daemon numbers an exec's process from 900101 on (dockerfake.ExecPidBase, task #1757): the pid is the one the daemon's exec inspect gave
		t.Fatalf("pid %d", c.Pid())
	}
}

// U4: the second step (SIGTERM) ends a child that ignores the interrupt; no other signal can be asked for.
func TestTheTermStepEndsAChildThatIgnoresTheInterrupt(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.ClaudeMode = "ignore-int"
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	time.Sleep(300 * time.Millisecond)
	if err := c.Signal(runner.Signal(9)); err == nil {
		t.Fatal("a signal other than SIGINT and SIGTERM was accepted")
	}
	_ = c.Signal(runner.SigInt)
	_ = c.Signal(runner.SigTerm)
	x := waitExit(t, c, 20*time.Second)
	if x.Unknown || x.Signal != syscall.SIGTERM.String() {
		t.Fatalf("exit %+v", x)
	}
}

// W4 row 4 (U4): the run cap stops the child without the Bridge (the wrapper's own deadline), and the reap is proved.
func TestTheRunCapStopsTheChildAndProvesItReaped(t *testing.T) {
	r := newExecRig(t, func(c *Config) { c.ClaudeRunMax = time.Second })
	r.d.ClaudeMode = "sleep"
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	x := waitExit(t, c, 20*time.Second)
	if x.Unknown || x.Signal != syscall.SIGINT.String() {
		t.Fatalf("exit %+v", x)
	}
	if empty, _ := c.GroupEmpty(); !empty {
		t.Fatal("the group")
	}
	if b := r.execBodies(); len(b) != 1 || !reflect.DeepEqual(strs(b[0]["Cmd"])[:4], []string{WrapperPath, "run", "--deadline-seconds", "1"}) {
		t.Fatalf("the deadline is not the run cap: %v", b)
	}
}

// W4 mutant "the guard released without proof of reap": without the wrapper's marker, with a busy group, or while the daemon says the exec still runs, the exit is
// unknown or the group is not empty, so nothing releases the guard.
func TestNoProofOfReapMeansUnknownAndANonEmptyGroup(t *testing.T) {
	for name, set := range map[string]func(*fakeDaemon){
		"no marker": func(d *fakeDaemon) {
			d.ExecScript = func(so, se, _ io.Writer) int { _, _ = so.Write([]byte("partial\n")); return 0 }
		},
		"a marker the child could have written (no separator)": func(d *fakeDaemon) {
			d.ExecScript = func(so, se, _ io.Writer) int {
				_, _ = se.Write([]byte("cirak-ws-run reaped exit=0 signal=0 group=empty\n"))
				return 0
			}
		},
		"a busy group": func(d *fakeDaemon) {
			d.ExecScript = func(so, se, _ io.Writer) int {
				_, _ = se.Write([]byte(wsrun.Marker(wsrun.Result{Code: 0, GroupEmpty: false})))
				return 0
			}
		},
		"the exec still runs": func(d *fakeDaemon) {
			d.ExecScript = func(so, se, _ io.Writer) int {
				_, _ = se.Write([]byte(wsrun.Marker(wsrun.Result{Code: 0, GroupEmpty: true})))
				return 0
			}
			d.ExecRunning = true
		},
	} {
		r := newExecRig(t, nil)
		set(r.d)
		c, err := r.spawner(t).Start(r.spec())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = c.CloseStdin()
		x := waitExit(t, c, 20*time.Second)
		empty, _ := c.GroupEmpty()
		if !x.Unknown && empty {
			t.Errorf("%s: exit %+v and an empty group: the reap was believed without proof", name, x)
		}
		if empty {
			t.Errorf("%s: the group reads empty", name)
		}
	}
}

// W4 row 6 (U6): the worker profile does not start when the sandbox probe does not report an active sandbox inside the container; the probe is the only exec then.
func TestTheWorkerProfileRefusesToStartWhenTheSandboxIsNotActive(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.ProbeMode = "false"
	worker := r.spec()
	worker.Argv[2] = "dontAsk" // the worker profile (and its create) run in dontAsk
	if _, err := r.spawner(t).Start(worker); err == nil {
		t.Fatal("the worker profile started without an active sandbox")
	}
	if b := r.execBodies(); len(b) != 1 || !reflect.DeepEqual(strs(b[0]["Cmd"]), []string{WrapperPath, "probe-sandbox"}) {
		t.Fatalf("execs %v", b)
	}
	// an argv that does not say "--permission-mode default" (the single-user profile) is probed too: absent, twice, or another mode
	for _, argv := range [][]string{{"-p"}, {"--permission-mode", "default", "--permission-mode", "dontAsk"}, {"--permission-mode", "bypassPermissions"}} {
		da := r.spec()
		da.Argv = argv
		if _, err := r.spawner(t).Start(da); err == nil {
			t.Fatalf("%q started without an active sandbox", argv)
		}
	}
	for _, b := range r.execBodies() {
		if strs(b["Cmd"])[1] != "probe-sandbox" {
			t.Fatalf("a run was started without an active sandbox: %v", b)
		}
	}
	if n := len(r.execBodies()); n != 4 {
		t.Fatalf("probes %d, want 4", n)
	}
	// with an active sandbox the worker starts: the probe, then the run
	ok := newExecRig(t, nil)
	ws := ok.spec()
	ws.Argv[2] = "dontAsk"
	c, err := ok.spawner(t).Start(ws)
	if err != nil {
		t.Fatalf("an active sandbox: %v", err)
	}
	_ = c.CloseStdin()
	waitExit(t, c, 20*time.Second)
	if b := ok.execBodies(); len(b) != 2 || strs(b[0]["Cmd"])[1] != "probe-sandbox" || strs(b[1]["Cmd"])[1] != "run" {
		t.Fatalf("execs %v", b)
	}
}

// W4 row 5: the pinned settings.json is mounted read-only over the config directory's own, so the CLI in the container cannot change its own settings.
func TestThePinnedSettingsFileIsReadOnlyInTheContainer(t *testing.T) {
	m := bodyJSON(t, "")["HostConfig"].(map[string]any)["Mounts"].([]any)
	want := map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/claude/settings.json", "Target": "/home/ws/.claude/settings.json", "ReadOnly": true}
	found := false
	for _, x := range m {
		if reflect.DeepEqual(x, want) {
			found = true
		}
		if mm := x.(map[string]any); strings.HasSuffix(mm["Target"].(string), "settings.json") && mm["ReadOnly"] != true {
			t.Fatalf("a writable settings.json: %v", mm)
		}
	}
	if !found {
		t.Fatalf("no read-only settings.json mount: %v", m)
	}
}

// PinDirs makes the settings file the mount needs (owned by the Bridge, 0640 with exactly the daemon's read entry: the container reads it, nobody but the Bridge writes it) and only
// verifies one that exists.
func TestPinDirsMakesAndVerifiesTheSettingsFile(t *testing.T) {
	f := newFakeFS()
	if err := PinDirs(f, state, wsA, 1005, 1000, tCont); err != nil {
		t.Fatal(err)
	}
	p := state + "/" + string(wsA) + "/claude/settings.json"
	i, ok := f.files[p]
	if !ok || !i.Mode.IsRegular() || i.Mode.Perm() != 0o640 || i.UID != 1000 || !i.Access.Equal(FileACL(tCont, false)) {
		t.Fatalf("settings file %+v %v", i, ok)
	}
	for name, bad := range map[string]FileInfo{
		"a link":          {Mode: os.ModeSymlink | 0o777, UID: 1000, GID: 2000},
		"group-writable":  {Mode: 0o660, UID: 1000, GID: 2000, Access: FileACL(tCont, false)},
		"another owner":   {Mode: 0o640, UID: 1005, GID: 2000, Access: FileACL(tCont, false)},
		"the old group":   {Mode: 0o640, UID: 1000, GID: 2000},
		"readable by all": {Mode: 0o644, UID: 1000, GID: 2000, Access: FileACL(tCont, false)},
		"a directory":     {Mode: os.ModeDir | 0o750, UID: 1000, GID: 2000},
	} {
		g := newFakeFS()
		if err := PinDirs(g, state, wsA, 1005, 1000, tCont); err != nil {
			t.Fatal(err)
		}
		g.files[p] = bad
		if err := PinDirs(g, state, wsA, 1005, 1000, tCont); err == nil {
			t.Errorf("%s settings file accepted", name)
		}
	}
}

// The engine's allowlist gains exactly the three exec calls, in the workspace's own container: never resize, never another container's exec, never an exec id that is not
// the daemon's 64 hex digits.
func TestTheAllowlistHasExactlyTheThreeExecCalls(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for _, ok := range [][2]string{{"POST", "/containers/cirak-ws-" + string(wsA) + "/exec"}, {"POST", "/exec/" + id + "/start"}, {"GET", "/exec/" + id + "/json"}} {
		if !allowed(ok[0], ok[1]) {
			t.Errorf("%s %s refused", ok[0], ok[1])
		}
	}
	for _, bad := range [][2]string{
		{"POST", "/exec/" + id + "/resize"}, {"GET", "/exec/" + id + "/start"}, {"POST", "/exec/" + id + "/json"}, {"POST", "/containers/other/exec"},
		{"POST", "/exec/" + strings.ToUpper(id) + "/start"}, {"POST", "/exec/" + id[:63] + "/start"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "/exec"},
		{"POST", "/exec/" + id + "/start/../kill"},
		// W3 added the proxy (cirak-px-) to start, stop and inspect: exec never reaches it
		{"POST", "/containers/cirak-px-" + string(wsA) + "/exec"}, {"POST", "/containers/cirak-eg-" + string(wsA) + "/exec"},
	} {
		if allowed(bad[0], bad[1]) {
			t.Errorf("%s %s allowed", bad[0], bad[1])
		}
	}
}

// A spawner without a run cap is refused: a run in a container is never uncapped.
func TestTheSpawnerIsRefusedWithoutARunCap(t *testing.T) {
	r := newExecRig(t, func(c *Config) { c.ClaudeRunMax = 0 })
	_, err := r.p.ClaudeSpawner(wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNotBuilt)
}

// ---- review #1171 (task #1173) --------------------------------------------------------------------------------------------------------------------------------------

func runScript(t *testing.T, witness func(context.Context, workspace.ID) (bool, error), script func(so, se, raw io.Writer) int) (runner.Exit, bool) {
	t.Helper()
	r := newExecRig(t, func(c *Config) { c.ClaudeReapWitness = witness })
	r.d.ExecScript = script
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	x := waitExit(t, c, 20*time.Second)
	empty, _ := c.GroupEmpty()
	return x, empty
}

func sees(empty bool) func(context.Context, workspace.ID) (bool, error) {
	return func(context.Context, workspace.ID) (bool, error) { return empty, nil }
}

// F1 (P2): A's forge. A same-uid child writes the marker to the wrapper's own stderr (/proc/<wrapper>/fd/2) and kills the wrapper with SIGKILL: the daemon then says
// "not running, 137" and the stream holds exactly one well-formed marker. Nothing is released: the wrapper did not end normally, and without a witness outside the
// container nothing ever is.
func TestAForgedMarkerAfterTheWrapperWasKilledReleasesNothing(t *testing.T) {
	forge := func(so, se, _ io.Writer) int {
		_, _ = se.Write([]byte("\x1ecirak-ws-run reaped exit=137 signal=9 group=empty\n"))
		return 137
	}
	for name, w := range map[string]func(context.Context, workspace.ID) (bool, error){"no witness": nil, "a witness that sees nothing": sees(true)} {
		x, empty := runScript(t, w, forge)
		if !x.Unknown || empty {
			t.Errorf("%s: exit %+v, group empty %v: a forged marker released the guard", name, x, empty)
		}
	}
}

// F1: the marker is the wrapper's word, written in a place the child can write too: without an independent witness (the daemon, never the container) the guard stays
// held even after a perfect run.
func TestWithoutAWitnessTheGuardIsNeverReleased(t *testing.T) {
	r := newExecRig(t, func(c *Config) { c.ClaudeReapWitness = nil })
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.WriteStdin([]byte("hi"))
	_ = c.CloseStdin()
	x := waitExit(t, c, 20*time.Second)
	if empty, _ := c.GroupEmpty(); !x.Unknown || empty {
		t.Fatalf("exit %+v, group empty %v without a witness", x, empty)
	}
	// a witness that sees something left, or fails, releases nothing either
	for name, w := range map[string]func(context.Context, workspace.ID) (bool, error){
		"busy":   sees(false),
		"failed": func(context.Context, workspace.ID) (bool, error) { return true, errors.New("no answer") },
	} {
		x, empty := runScript(t, w, func(so, se, _ io.Writer) int {
			_, _ = se.Write([]byte(wsrun.Marker(wsrun.Result{GroupEmpty: true})))
			return 0
		})
		if !x.Unknown || empty {
			t.Errorf("a %s witness: exit %+v, group empty %v", name, x, empty)
		}
	}
}

// F5: every condition of the proof, each alone (the witness sees nothing left, the rest is right).
func TestEveryConditionOfTheProofIsNeeded(t *testing.T) {
	good := wsrun.Marker(wsrun.Result{Code: 0, GroupEmpty: true})
	for name, script := range map[string]func(so, se, raw io.Writer) int{
		"the wrapper did not exit 0":   func(so, se, _ io.Writer) int { _, _ = se.Write([]byte(good)); return 3 },
		"a marker without its newline": func(so, se, _ io.Writer) int { _, _ = se.Write([]byte(strings.TrimSuffix(good, "\n"))); return 0 },
		"bytes after the marker":       func(so, se, _ io.Writer) int { _, _ = se.Write([]byte(good + "x")); return 0 },
		"a second marker":              func(so, se, _ io.Writer) int { _, _ = se.Write([]byte(good + good)); return 0 },
		"a lone separator after it":    func(so, se, _ io.Writer) int { _, _ = se.Write([]byte(good + "\x1e")); return 0 },
		"a stream that breaks": func(so, se, raw io.Writer) int {
			_, _ = se.Write([]byte(good))
			_, _ = raw.Write([]byte{9, 0, 0, 0, 0, 0, 0, 1, 'z'})
			return 0
		},
	} {
		x, empty := runScript(t, sees(true), script)
		if !x.Unknown || empty {
			t.Errorf("%s: exit %+v, group empty %v", name, x, empty)
		}
	}
	// and the positive control: all of it holds
	if x, empty := runScript(t, sees(true), func(so, se, _ io.Writer) int { _, _ = se.Write([]byte(good)); return 0 }); x.Unknown || !empty {
		t.Fatalf("the full proof: exit %+v, group empty %v", x, empty)
	}
}

// FLAKE-PROOF (#1838): the positive control above failed one run in about fifteen under load, and the cause was the fake daemon, not the proof. The client sends its stdin EOF frame
// right after Start; a script that never reads stdin leaves that frame unread in the fake's socket, and the fake used to close the hijacked connection like that: the kernel then
// answers the client's next read with "connection reset by peer" after the marker, the stream is "not understood" and the proof is (correctly, fail closed) not given. A real daemon
// ends a stream with a FIN after it has read what the client sent. This test makes the old interleaving certain instead of rare: the frame is written first and only then does the
// script finish. It must hold the full proof on every run.
func TestAFullProofSurvivesAClientFrameTheFakeNeverReads(t *testing.T) {
	good := wsrun.Marker(wsrun.Result{Code: 0, GroupEmpty: true})
	frameSent := make(chan struct{})
	r := newExecRig(t, func(c *Config) { c.ClaudeReapWitness = sees(true) })
	r.d.ExecScript = func(so, se, _ io.Writer) int {
		<-frameSent // the script ends only after the client's EOF frame is in the socket, unread
		_, _ = se.Write([]byte(good))
		return 0
	}
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CloseStdin(); err != nil {
		t.Fatal(err)
	}
	close(frameSent)
	x := waitExit(t, c, 20*time.Second)
	if empty, _ := c.GroupEmpty(); x.Unknown || !empty {
		t.Fatalf("the full proof with an unread client frame: exit %+v, group empty %v", x, empty)
	}
}

// F7: the spawner asserts the rootless daemon (/info) before its first exec, like every other call.
func TestTheSpawnerAssertsTheRootlessDaemonFirst(t *testing.T) {
	r := newExecRig(t, nil)
	r.d.Mu.Lock()
	r.d.Rootless = false
	r.d.Mu.Unlock()
	p2, err := New(r.p.cfg) // a fresh provider: it has not asked the daemon yet
	if err != nil {
		t.Fatal(err)
	}
	_, err = p2.ClaudeSpawner(wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonNotRootless)
	if n := len(r.execBodies()); n != 0 {
		t.Fatalf("%d execs", n)
	}
}
