package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"io"
	"io/fs"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// Task #1757 (ADR-038 A7): the running Bridge proves the end of a Claude run from OUTSIDE the container. These tests build the provider exactly as production does, through
// openWorkspaceRuntime, over the fake daemon (whose `top` lists the real child processes of the wrapper's execs), and not with a witness of their own.

func newRuntimeRig(t *testing.T) *e2eRig {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wrapper runs real processes: Linux only")
	}
	d := dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	d.ClaudeMode = "e2e"
	tree := e2eTree()
	pin, err := docker.VolumeDigest(tree)
	if err != nil {
		t.Fatal(err)
	}
	apps := filepath.Join(realDir(t), "apps")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	tf := filepath.Join(realDir(t), "templates.json")
	tpl := `{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"` + wp1Image + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":1},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"}}}}`
	if err := os.WriteFile(tf, []byte(tpl), 0o600); err != nil {
		t.Fatal(err)
	}
	env, state, _ := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_DOCKER_HOST": "unix://" + d.Socket, "CIRAK_WORKSPACE_TEMPLATES_FILE": tf, "CIRAK_WORKSPACE_APPS_DIR": apps})
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, state)
	free, mu := new(uint64), &sync.Mutex{}
	*free = 1 << 50
	deps := workspaceDeps{fs: e2eFS{osACLFS: newOSACLFS(d.Socket, state), free: free, mu: mu}, procNet: netFor("", ""), peer: func(net.Conn) (uint32, error) { return 1005, nil },
		appsFS: func(string) fs.FS { return tree }, uidMap: wp1UIDMap}
	uid := os.Geteuid()
	s, ts, err := workspaceStartupFull(env, uid, deps)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := openWorkspaceRuntime(env, uid, s, ts, deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rt.Close)
	var root string
	for r := range rt.Ensurer().roots {
		root = r
	}
	r := &e2eRig{d: d, state: state, root: root, p: rt.Provider().(*docker.Provider), ens: rt.Ensurer(), host: &hostSpy{}, bridge: rt.BridgeID()}
	r.ens.verify = func(*os.File, docker.ACL) error { return nil }
	sp, ok := rt.Spawner(r.host).(e2eSpawner)
	if !ok {
		t.Fatal("the Bridge's spawner is not a ContainerMapper")
	}
	r.sp = sp
	return r
}

var leftoverRE = regexp.MustCompile(`"leftover_pid":(\d+)`)

func killLeftover(t *testing.T, out string) int {
	t.Helper()
	m := leftoverRE.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no leftover in %q", out)
	}
	pid, _ := strconv.Atoi(m[1])
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

// start is run() without its checks of the exit: it returns the child so the test can signal it.
func (r *e2eRig) start(t *testing.T, dir, transcript, prompt string) runner.Child {
	t.Helper()
	view, ok := r.spawner().ContainerView(dir)
	if !ok {
		t.Fatal("no container view")
	}
	ctr, ok := claudecode.ContainerTranscript(view.ClaudeHost, transcript)
	if !ok {
		t.Fatal("not this workspace's transcript")
	}
	argv, err := claudecode.BuildContainerArgv(claudecode.ContainerArgvConfig{UUID: e2eUUID, MaxTurns: 3, Root: view.Dir, Tools: []string{"Read", "Glob", "Grep"}, Transcript: ctr})
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=/usr/bin:/bin", "HOME=/home/ws", "LANG=C.UTF-8", "TERM=dumb", "CLAUDE_CONFIG_DIR=" + view.ClaudeHost}
	ch, err := r.spawner().Start(runner.Spec{Path: "/opt/claude/bin/claude", Argv: argv, Env: env, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ch.WriteStdin([]byte(prompt))
	_ = ch.CloseStdin()
	return ch
}

func waitOut(t *testing.T, ch runner.Child) (runner.Exit, string) {
	t.Helper()
	type res struct {
		x   runner.Exit
		out string
	}
	c := make(chan res, 1)
	go func() {
		b, _ := io.ReadAll(ch.Stdout())
		c <- res{ch.Wait(), string(b)}
	}()
	select {
	case v := <-c:
		return v.x, v.out
	case <-time.After(40 * time.Second):
		t.Fatal("the run did not end")
	}
	return runner.Exit{}, ""
}

func TestTheRunningRuntimeProvesARunEndedAndSessionsWork(t *testing.T) {
	r := newRuntimeRig(t)
	ctx := context.Background()
	if !r.p.HasReapWitness() {
		t.Fatal("the running Bridge's provider is built without a reap witness: no run could ever be proven ended and create_session could not succeed (task #1757)")
	}
	dir, _, err := r.workDir(ctx, "proj") // create_session: the workspace is made and answers
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	tr := r.transcriptOf("/work/proj")
	for i, prompt := range []string{"first", "second"} {
		out, err := r.run(t, dir, tr, prompt)
		if err != nil {
			t.Fatalf("prompt %d: %v %s", i, err, out)
		}
	}
	// an interrupt ends the run, known: the signal is the child's own end, and the end is proven
	r.d.Mu.Lock()
	r.d.ClaudeMode = "e2e-hang"
	r.d.Mu.Unlock()
	ch := r.start(t, dir, tr, "third")
	time.Sleep(500 * time.Millisecond)
	if err := ch.Signal(runner.SigInt); err != nil {
		t.Fatal(err)
	}
	x, _ := waitOut(t, ch)
	if x.Unknown {
		t.Fatalf("an interrupted run was not proven ended: %+v", x)
	}
}

func TestARunThatLeavesAProcessBehindHoldsTheGuardOfTheRunningRuntime(t *testing.T) {
	r := newRuntimeRig(t)
	dir, _, err := r.workDir(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	tr := r.transcriptOf("/work/proj")
	r.d.Mu.Lock()
	r.d.ClaudeMode = "e2e-leftover"
	r.d.Mu.Unlock()
	x, out := waitOut(t, r.start(t, dir, tr, "leave a dev server"))
	pid := killLeftover(t, out)
	if !x.Unknown {
		t.Fatalf("a run that left pid %d behind was proven ended: %+v", pid, x)
	}
	// the leftover is not a later run's: that run is proven on its own
	r.d.Mu.Lock()
	r.d.ClaudeMode = "e2e"
	r.d.Mu.Unlock()
	if out, err := r.run(t, dir, tr, "after"); err != nil {
		t.Fatalf("a later run next to the old leftover: %v %s", err, out)
	}
}
