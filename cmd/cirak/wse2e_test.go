package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// WIRE-1e-2 (task #1621 item 4): the create path of Claude Code in a Docker workspace end to end, with the real pieces between create_session and the CLI: the ensurer over the
// real Docker provider talking to the fake daemon (dockerfake), the router, the provider's Claude spawner, the real wrapper (wsrun) in the fake's exec, and a fake in-image
// CLI (this test binary in helper mode, e2eClaude) that sees only the container's view: its cwd is the mapped work directory and it is told container paths only. What is
// live-only (a real daemon, image, CLI and kernel sandbox) is the W7 runbook's (docs/runbooks/ADR-038-W7-live-check.md 3.1 and 3.2).

const (
	e2eBridge = "bridge-e2e"
	e2eUUID   = "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"
)

// e2eClaude is the fake in-image CLI. It maps the container paths it is given back through CLAUDE_CONFIG_DIR (which the fake's exec maps to the host, as the bind mount does),
// appends its prompt to the transcript --resume names, and answers one result line naming the cwd it saw in the container's terms.
func e2eClaude(mode string) int {
	switch mode {
	case "rehearsal": // the whole-path rehearsal of task #1842 (wsrehearsal_test.go)
		return rehearsalClaude()
	case "rehearsal-server": // D122: the dev server a work run leaves behind (wsrehearsal_leftover_test.go)
		return rehearsalServer()
	case "true": // the fake daemon's sandbox probe: bubblewrap and socat of the image answer yes (dockerfake ProbeMode, as in internal/workspace/docker's helper)
		return 0
	case "false":
		return 1
	}
	if mode == "e2e-sleeper" { // the dev server a run leaves behind (reapwitness_test.go)
		time.Sleep(60 * time.Second)
		return 0
	}
	in, _ := io.ReadAll(os.Stdin)
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	resume := ""
	for i, a := range os.Args {
		if a == "--resume" && i+1 < len(os.Args) {
			resume = os.Args[i+1]
		}
	}
	if resume == "" { // the create bootstrap (--session-id, no transcript yet): the CLI makes the session's transcript under its cwd, in the container's terms
		for i, a := range os.Args {
			if a == "--session-id" && i+1 < len(os.Args) {
				wd, _ := os.Getwd()
				resume = claudecode.ContainerClaude + "/projects/" + e2eEncode("/work"+strings.TrimPrefix(wd, filepath.Join(filepath.Dir(cfg), "work"))) + "/" + os.Args[i+1] + ".jsonl"
			}
		}
	}
	if !strings.HasPrefix(resume, claudecode.ContainerClaude+"/projects/") || cfg == "" {
		_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"error","why":"not a container transcript"}` + "\n")
		return 3
	}
	host := cfg + strings.TrimPrefix(resume, claudecode.ContainerClaude)
	if err := os.MkdirAll(filepath.Dir(host), 0o700); err != nil {
		return 2
	}
	f, err := os.OpenFile(host, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 2
	}
	_, _ = f.Write(append(in, '\n'))
	_ = f.Close()
	cwd, _ := os.Getwd()
	work := filepath.Join(filepath.Dir(cfg), "work")
	ccwd := "/work" + strings.TrimPrefix(cwd, work)
	// the root of the run's settings (its CLAUDE.md patterns in the argv) must be the directory the CLI runs in, in the container's terms
	rootOK := strings.Contains(strings.Join(os.Args, " "), `"`+ccwd+`/CLAUDE.md"`)
	_, _ = os.Stdout.WriteString(`{"type":"result","subtype":"success","cwd":"` + ccwd + `","root_ok":` + fmt.Sprint(rootOK) + `,"mode":"` + mode + `"}` + "\n")
	if mode == "e2e-leftover" { // a child in a session of its own, which outlives the run
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "DOCKER_HELPER=e2e-sleeper")
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString(fmt.Sprintf("{\"leftover_pid\":%d}\n", c.Process.Pid))
	}
	if mode == "e2e-hang" {
		time.Sleep(30 * time.Second)
	}
	return 0
}

// e2eFS is osACLFS with plenty of free space (the quota watermark is the provider's own test's; here it is set by the rig).
type e2eFS struct {
	osACLFS
	free *uint64
	mu   *sync.Mutex
}

func (f e2eFS) FreeBytes(string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.free, nil
}
func (f e2eFS) SetACL(p string, def bool, a docker.ACL) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.osACLFS.SetACL(p, def, a)
}
func (f e2eFS) Lstat(p string) (docker.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.osACLFS.Lstat(p)
}

// keepStore is a state store that keeps what it is told (a Bridge restart reads it back).
type keepStore struct {
	mu   sync.Mutex
	recs map[workspace.ID]workspace.Record
}

func (k *keepStore) Records(context.Context) ([]workspace.Record, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []workspace.Record
	for _, r := range k.recs {
		out = append(out, r)
	}
	return out, nil
}
func (k *keepStore) Put(_ context.Context, r workspace.Record) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.recs[r.ID] = r
	return nil
}
func (k *keepStore) Remove(_ context.Context, id workspace.ID) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.recs, id)
	return nil
}

type hostSpy struct {
	mu   sync.Mutex
	dirs []string
}

func (h *hostSpy) Start(sp runner.Spec) (runner.Child, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dirs = append(h.dirs, sp.Dir)
	return nil, errors.New("the host spawner of the e2e rig starts nothing")
}

func (h *hostSpy) n() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.dirs) }

type e2eRig struct {
	d         *dockerfake.Daemon
	bridge    string // when the rig was built through openWorkspaceRuntime: the Bridge identity the runtime made (reapwitness_test.go)
	state     string
	sock      string // the real-Docker rig: the proxy socket its provider talks through
	artifacts string // the real-Docker rig: the artifact directory of a removal (WS-DELETE-2); empty leaves delete off
	// hostMemoryMiB is workspace.host_memory_mib for the real-Docker rig's provider (LIMITS-1): 0 leaves the sum of the running workspaces' memory unbounded (WALK-24 sets it)
	hostMemoryMiB int
	root          string
	store         *keepStore
	free          *uint64
	fsmu          *sync.Mutex
	apps          string
	tree          fstest.MapFS
	p             *docker.Provider
	// templates, in the real-Docker rig, is the template set the provider was made over (the console's limits are checked against it)
	templates *workspace.Templates
	// rebuild, in the real-Docker rig, makes the provider, the ensurer and the router again over another parts directory (an upgrade); nil elsewhere
	rebuild func(appsDir string)
	ens     *workspaceEnsurer
	host    *hostSpy
	acl     osACLFS // the lists the provider set: kept across a restart, as the disk keeps them
	router  *workspaceRouter
	// sp, when set, is the spawner the runs go through instead of the bare router (the Bridge's own, with the lifecycle manager: withLife)
	sp e2eSpawner
	// witness, when set, is the reap witness (the daemon's view after the wrapper ended); nil sees nothing left
	witness func(context.Context, workspace.ID) (bool, error)
	// rights is the rights key of the template go-worker ("" none), egress gives the provider its egress proxy, readRoot is a second templated root made from the template go-read
	// (no rights key) in the same Bridge (WS-WRITE, task #1858)
	rights   string
	archive  bool // WP4: the lifecycle root grants archive and an overlay directory is configured, so the archive tools exist
	egress   bool
	readRoot string
}

func e2eTree() fstest.MapFS {
	f := func(d string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(d), Mode: 0o755} }
	return fstest.MapFS{"bin": {Mode: fs.ModeDir | 0o755}, "bin/cirak-ws-run": f("w"), "bin/claude": f("c"), "bin/cirak-ws-agent": f("a")}
}

func newE2ERig(t *testing.T, pre ...func(*e2eRig)) *e2eRig {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wrapper runs real processes: Linux only")
	}
	base := realDir(t)
	r := &e2eRig{state: filepath.Join(base, "state"), root: filepath.Join(base, "srv", "go"), apps: filepath.Join(base, "apps"), store: &keepStore{recs: map[workspace.ID]workspace.Record{}},
		free: new(uint64), fsmu: &sync.Mutex{}, tree: e2eTree(), host: &hostSpy{}}
	*r.free = 1 << 50
	for _, d := range []string{r.state, r.root, r.apps} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(r.apps, 0o755); err != nil {
		t.Fatal(err)
	}
	r.d = dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
	r.d.ClaudeMode = "e2e"
	r.acl = newOSACLFS(r.d.Socket, r.state)
	for _, f := range pre {
		f(r)
	}
	r.boot(t)
	return r
}

// boot builds the Bridge's side over the rig's daemon, state directory and store: called again, it is a Bridge restart.
func (r *e2eRig) boot(t *testing.T) {
	t.Helper()
	pin, err := docker.VolumeDigest(r.tree)
	if err != nil {
		t.Fatal(err)
	}
	rightsKey := ""
	if r.rights != "" {
		rightsKey = `,"rights":"` + r.rights + `"`
	}
	img := "registry.example/cirak-ws-go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"` + img + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"}` + rightsKey + `},` +
		`"go-read":{"version":1,"image":"` + img + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	tree := r.tree
	cfg := docker.Config{UIDMap: wp1UIDMap, Socket: r.d.Socket, BridgeID: e2eBridge, StateDir: r.state, BridgeUID: uint32(os.Getuid()),
		Templates: ts, Registry: workspace.NewRegistry(r.store), MaxWorkspaces: 8,
		FS:   e2eFS{osACLFS: r.acl, free: r.free, mu: r.fsmu},
		Peer: func(net.Conn) (uint32, error) { return 1005, nil }, CheckRoot: func(context.Context, string) error { return nil },
		AppsDir: r.apps, AppsFS: func(string) fs.FS { return tree }, ClaudeRunMax: 30 * time.Second,
		Delete:          deleteOfRig(r.artifacts),
		ReapFromOutside: r.witness == nil, // as production builds it: the daemon's own process list (review #1769 P3-4)
	}
	if r.egress {
		cfg.Egress = &docker.EgressConfig{ProxyImage: testEgressProxyImage}
	}
	if r.witness != nil { // a test that wants its own witness sets it before the Bridge is built
		cfg.ClaudeReapWitness = r.witness
	}
	r.p, err = docker.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.ens = newWorkspaceEnsurer(r.p, e2eBridge, r.state, r.templated())
	r.ens.verify = func(*os.File, docker.ACL) error { return nil } // the lists live in the rig's overlay, not on the real directory: what the real ensurer checks is TestASubdirectoryMustInheritExactlyTheWorkDirectorysList
	r.router = newWorkspaceRouter(r.state, r.host, r.p.ClaudeSpawner)
}

func (r *e2eRig) id() workspace.ID {
	if r.bridge != "" {
		return workspaceIDFor(r.bridge, r.root)
	}
	return workspaceIDFor(e2eBridge, r.root)
}

func (r *e2eRig) creates() int { return r.d.Count("POST", "/containers/create") }

// run is one prompt of a container run as the runner makes it: the view the router gives, the container argv and its pre-exec check, the scrubbed environment, then the
// router's spawn. It returns the child's stdout.
func (r *e2eRig) run(t *testing.T, dir, transcript, prompt string) (string, error) {
	t.Helper()
	view, ok := r.spawner().ContainerView(dir)
	if !ok {
		return "", errors.New("no container view")
	}
	ctr, ok := claudecode.ContainerTranscript(view.ClaudeHost, transcript)
	if !ok {
		return "", fmt.Errorf("the transcript %s is not this workspace's", transcript)
	}
	argv, err := claudecode.BuildContainerArgv(claudecode.ContainerArgvConfig{UUID: e2eUUID, MaxTurns: 3, Root: view.Dir, Tools: []string{"Read", "Glob", "Grep"}, Transcript: ctr})
	if err != nil {
		return "", err
	}
	if err := claudecode.CheckArgvContainer(argv); err != nil {
		return "", err
	}
	env := []string{"PATH=/usr/bin:/bin", "HOME=/home/ws", "LANG=C.UTF-8", "TERM=dumb", "CLAUDE_CONFIG_DIR=" + view.ClaudeHost}
	ch, err := r.spawner().Start(runner.Spec{Path: "/opt/claude/bin/claude", Argv: argv, Env: env, Dir: dir})
	if err != nil {
		return "", err
	}
	if _, err := ch.WriteStdin([]byte(prompt)); err != nil {
		return "", err
	}
	_ = ch.CloseStdin()
	out, _ := io.ReadAll(ch.Stdout())
	ex := ch.Wait()
	if ex.Unknown || ex.Signal != "" || ex.Code != 0 {
		return string(out), fmt.Errorf("exit %+v", ex)
	}
	return string(out), nil
}

// transcriptOf is the host path of a session's transcript in the workspace, under the container's encoding of its cwd.
func (r *e2eRig) transcriptOf(ccwd string) string {
	return filepath.Join(r.state, string(r.id()), "claude", "projects", e2eEncode(ccwd), e2eUUID+".jsonl")
}

func TestE2EACreateMakesTheWorkspaceAndTwoPromptsContinueOneSessionInTheContainer(t *testing.T) {
	r := newE2ERig(t)
	dir, id, err := r.workDir(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(r.state, string(r.id()), "work", "proj"); dir != want || id != string(r.id()) {
		t.Fatalf("work dir %s %s, want %s", dir, id, want)
	}
	tr := r.transcriptOf("/work/proj")
	for i, prompt := range []string{"first prompt", "second prompt"} {
		out, err := r.run(t, dir, tr, prompt)
		if err != nil {
			t.Fatalf("prompt %d: %v (%s)", i, err, out)
		}
		if !strings.Contains(out, `"cwd":"/work/proj","root_ok":true`) {
			t.Errorf("prompt %d: the CLI did not run in the container's /work/proj: %s", i, out)
		}
	}
	b, err := os.ReadFile(tr)
	if err != nil || !strings.Contains(string(b), "first prompt") || !strings.Contains(string(b), "second prompt") {
		t.Errorf("the two prompts are not one session's transcript: %q %v", b, err)
	}
	if r.creates() != 1 {
		t.Errorf("%d container creates, want 1", r.creates())
	}
	if r.host.n() != 0 {
		t.Errorf("the host spawner was used: %v", r.host.dirs)
	}
	if _, err := os.Stat(filepath.Join(r.root, "proj")); !os.IsNotExist(err) {
		t.Errorf("the root's host directory was used: %v", err)
	}
}

// e2eEncode is the CLI's rule for an ASCII path (every byte outside [A-Za-z0-9] becomes '-'), reproduced here.
func e2eEncode(p string) string {
	b := []byte(p)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

// discovery is the workspace's discovery as claudewire builds it (workspacesessions.go): the container's names, walked on the host work directory.
func (r *e2eRig) discovery(id workspace.ID) *claudecode.Discovery {
	ws := filepath.Join(r.state, string(id))
	return &claudecode.Discovery{FS: claudecode.OSTree{}, Home: filepath.Dir(r.state), Roots: []string{ws + "/work"}, ConfigRoot: ws + "/claude",
		Mount: &claudecode.DiscoveryMount{Container: "/work", Host: ws + "/work"}}
}

// After a Bridge restart the same root finds the same workspace (no second container), the session is found again by the discovery in the HOST directory, and the next
// prompt continues the same transcript.
func TestE2EABridgeRestartFindsTheSameWorkspaceAndTheSessionGoesOn(t *testing.T) {
	r := newE2ERig(t)
	ctx := context.Background()
	dir, _, err := r.workDir(ctx, "proj")
	if err != nil {
		t.Fatal(err)
	}
	tr := r.transcriptOf("/work/proj")
	if out, err := r.run(t, dir, tr, "before the restart"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r.boot(t) // a new provider, ensurer and router over the same daemon, state directory and store
	dir2, _, err := r.workDir(ctx, "proj")
	if err != nil || dir2 != dir {
		t.Fatalf("after the restart: %s %v, want %s", dir2, err, dir)
	}
	if r.creates() != 1 {
		t.Errorf("%d container creates across the restart, want 1", r.creates())
	}
	adm, err := r.discovery(r.id()).Resolve(ctx, e2eUUID)
	if err != nil || adm.Dir != dir || adm.Transcript != tr {
		t.Fatalf("the session after the restart: %+v %v, want the host directory %s", adm, err, dir)
	}
	if out, err := r.run(t, dir, tr, "after the restart"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if b, _ := os.ReadFile(tr); !strings.Contains(string(b), "before the restart") || !strings.Contains(string(b), "after the restart") {
		t.Errorf("the session did not go on: %q", b)
	}
}

// 32 concurrent creates of one root make one workspace (one container), and each gets the session directory it asked for.
func TestE2EThirtyTwoConcurrentCreatesMakeOneWorkspace(t *testing.T) {
	r := newE2ERig(t)
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sub := fmt.Sprintf("p%d", i%4)
			dir, _, err := r.workDir(context.Background(), sub)
			if err == nil && dir != filepath.Join(r.state, string(r.id()), "work", sub) {
				err = fmt.Errorf("dir %s", dir)
			}
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	starts := r.d.Count("POST", "/containers/cirak-ws-"+string(r.id())+"/start")
	if r.creates() != 1 || starts != 1 {
		t.Errorf("%d creates and %d starts, want 1 and 1", r.creates(), starts)
	}
}

// Under the quota watermark the create is a closed workspace_quota refusal: no container, and no daemon text.
func TestE2EAWorkspaceOverTheQuotaIsAClosedRefusalAndNoContainer(t *testing.T) {
	r := newE2ERig(t)
	r.fsmu.Lock()
	*r.free = 1 << 20
	r.fsmu.Unlock()
	_, _, err := r.workDir(context.Background(), "proj")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != "workspace_quota" {
		t.Fatalf("over the quota: %#v", err)
	}
	if r.creates() != 0 {
		t.Errorf("%d containers made over the quota", r.creates())
	}
}

// The negatives: what is not a registered workspace's own never runs in a container, and never on the host either.
func TestE2EWhatIsNotTheWorkspacesOwnNeverRuns(t *testing.T) {
	r := newE2ERig(t)
	ctx := context.Background()
	dir, _, err := r.workDir(ctx, "proj")
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(r.state, string(r.id()), "work")
	tr := r.transcriptOf("/work/proj")
	other := workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	for _, d := range []string{filepath.Join(r.state, string(other), "work"), filepath.Join(r.state, string(other), "claude")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	hostClaude := filepath.Join(filepath.Dir(r.state), "home", ".claude")
	cases := []struct{ name, dir, transcript string }{
		{"an unregistered workspace", filepath.Join(r.state, string(other), "work"), filepath.Join(r.state, string(other), "claude", "projects", "-work", e2eUUID+".jsonl")},
		{"a dotdot directory", work + "/../claude", tr},
		{"the claude directory", filepath.Join(r.state, string(r.id()), "claude"), tr},
		{"another workspace's transcript", dir, filepath.Join(r.state, string(other), "claude", "projects", "-work-proj", e2eUUID+".jsonl")},
		{"a host transcript to a container run", dir, filepath.Join(hostClaude, "projects", "-srv-go", e2eUUID+".jsonl")},
	}
	for _, c := range cases {
		out, err := r.run(t, c.dir, c.transcript, "never")
		if err == nil {
			t.Errorf("%s ran: %s", c.name, out)
		}
		t.Logf("%s: %v", c.name, err)
	}
	// a container transcript to a host run: the router says the path is the workspaces', so the runner refuses it for a host run (runner/executor.go)
	if !r.router.Inside(tr) {
		t.Error("the router does not know a workspace transcript as the workspaces'")
	}
	// a link inside work: the session directory is never made behind it
	if err := os.Symlink("../claude", filepath.Join(work, "lnk")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.workDir(ctx, "lnk/x"); err == nil {
		t.Error("a subdirectory behind a link was made")
	}
	if _, err := os.Lstat(filepath.Join(r.state, string(r.id()), "claude", "x")); !os.IsNotExist(err) {
		t.Errorf("something was made behind the link: %v", err)
	}
	// .. as a subdirectory is refused by the ensurer before anything
	if _, _, err := r.workDir(ctx, "../claude"); err == nil {
		t.Error("a dotdot subdirectory was accepted")
	}
	if r.host.n() != 0 {
		t.Errorf("the host spawner was used: %v", r.host.dirs)
	}
	if runs := r.runExecs(); len(runs) != 0 {
		t.Errorf("execs of runs that must not start: %v", runs)
	}
}

// workDir is create_session's view of the ensurer (createWorkspaces), as main wires it.
func (r *e2eRig) workDir(ctx context.Context, sub string) (string, string, error) {
	return createWorkspaces{r.ens}.WorkDir(ctx, r.root, sub)
}

// runExecs are the execs of Claude runs (the app probes of a start, `<app> --version` and `<wrapper> version`, are not).
func (r *e2eRig) runExecs() [][]string {
	var out [][]string
	for _, c := range r.d.ExecCmds() {
		if len(c) == 2 && (c[1] == "version" || c[1] == "--version") {
			continue
		}
		out = append(out, c)
	}
	return out
}

// The daemon gone while a run ends: the run's end is not proven (the reap witness cannot answer), so the child's exit is unknown and the runner keeps the guard held (ADR-020
// release extension); the error is visible to the caller and no daemon text is in it. The next run after the daemon is back is refused until the provider sees it again.
func TestE2EADaemonGoneMidRunEndsUnknownAndIsVisible(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) {
		r.witness = func(context.Context, workspace.ID) (bool, error) {
			_ = r.d.Srv.Close() // the daemon goes away while the wrapper's end is being checked
			return false, errors.New("DAEMONSECRET: connection refused")
		}
	})
	dir, _, err := r.workDir(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, dir, r.transcriptOf("/work/proj"), "a prompt")
	if err == nil {
		t.Fatalf("a run whose end the daemon could not witness ended known: %s", out)
	}
	if !strings.Contains(err.Error(), "Unknown:true") {
		t.Errorf("the exit is not unknown: %v", err)
	}
	if strings.Contains(err.Error(), "DAEMONSECRET") {
		t.Errorf("the daemon's text reached the caller: %v", err)
	}
	if _, err := r.run(t, dir, r.transcriptOf("/work/proj"), "with the daemon gone"); err == nil {
		t.Error("a run started with the daemon gone")
	}
}

// e2eSpawner is what the runner needs of the Bridge's spawner for a run in a workspace: the spawn and the container view.
type e2eSpawner interface {
	runner.Spawner
	runner.ContainerMapper
}

func (r *e2eRig) spawner() e2eSpawner {
	if r.sp != nil {
		return r.sp
	}
	return r.router
}

// withLife is the spawner main installs (workspaceRuntime.Spawner) over the rig's provider, with a lifecycle manager (WIRE-1f) and the given audit: runs go through it from
// now on. It fails the test when that spawner is not both a ContainerMapper and a ContainerPreflighter.
func (r *e2eRig) withLife(t *testing.T, aud *lifeAudit) *workspaceRuntime {
	t.Helper()
	rt := &workspaceRuntime{provider: r.p, state: r.state, configured: r.state, life: newWorkspaceLife(lifeDeps{provider: r.p, records: workspace.NewRegistry(r.store), audit: aud,
		healthWait: 10 * time.Second, healthEvery: 20 * time.Millisecond})}
	t.Cleanup(rt.life.Close)
	if r.ens != nil {
		r.ens.useStart(rt.life.autostart) // as newWorkspaceRuntime does: the start a create_session makes is the manager's
	}
	sp := rt.Spawner(r.host)
	m, ok := sp.(e2eSpawner)
	if !ok {
		t.Fatalf("the Bridge's spawner with the lifecycle manager (%T) is not a ContainerMapper", sp)
	}
	if _, ok := sp.(runner.ContainerPreflighter); !ok {
		t.Fatalf("the Bridge's spawner with the lifecycle manager (%T) is not a ContainerPreflighter", sp)
	}
	r.sp = m
	return rt
}

// Task #1657 (#1647 finding 1, #1636 P2-1): the spawner main installs once the lifecycle manager is on still gives the runner the container view, so a run in a workspace
// gets the container argv through it, and it still says which paths are the workspaces' (a host run never resumes such a transcript).
func TestE2ETheBridgesSpawnerWithTheLifecycleKeepsTheContainerView(t *testing.T) {
	r := newE2ERig(t)
	dir, _, err := r.workDir(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	r.withLife(t, &lifeAudit{})
	tr := r.transcriptOf("/work/proj")
	out, err := r.run(t, dir, tr, "through the lifecycle")
	if err != nil || !strings.Contains(out, `"cwd":"/work/proj","root_ok":true`) {
		t.Fatalf("a workspace run through the Bridge's spawner: %v %s", err, out)
	}
	if !r.sp.Inside(tr) {
		t.Error("the Bridge's spawner does not know a workspace transcript as the workspaces'")
	}
	if r.sp.Inside(filepath.Join(r.root, "x.jsonl")) {
		t.Error("a host path is called the workspaces'")
	}
	if _, ok := r.sp.ContainerView(r.root); ok {
		t.Error("a host directory got a container view")
	}
	if r.host.n() != 0 {
		t.Errorf("the host spawner was used: %v", r.host.dirs)
	}
}

// Task #1657 (closes #1588 DQ-1): a prompt to a workspace the lifecycle stopped starts it first (one autostart, audited intent and result), waits for its health, and then
// runs in it, end to end on the fake daemon.
func TestE2EAPromptToAStoppedWorkspaceStartsItFirst(t *testing.T) {
	r := newE2ERig(t)
	ctx := context.Background()
	dir, _, err := r.workDir(ctx, "proj")
	if err != nil {
		t.Fatal(err)
	}
	aud := &lifeAudit{}
	r.withLife(t, aud)
	if err := r.p.Stop(ctx, r.id()); err != nil {
		t.Fatal(err)
	}
	if st, err := r.p.Status(ctx, r.id()); err != nil || st != workspace.StatusStopped {
		t.Fatalf("the workspace is not stopped: %v %v", st, err)
	}
	name := "/containers/cirak-ws-" + string(r.id()) + "/start"
	before := r.d.Count("POST", name)
	out, err := r.run(t, dir, r.transcriptOf("/work/proj"), "wake up")
	if err != nil || !strings.Contains(out, `"cwd":"/work/proj"`) {
		t.Fatalf("a prompt to a stopped workspace: %v %s", err, out)
	}
	if n := r.d.Count("POST", name) - before; n != 1 {
		t.Errorf("%d container starts for the prompt, want 1", n)
	}
	if st, _ := r.p.Status(ctx, r.id()); st != workspace.StatusRunning {
		t.Errorf("after the prompt the workspace is %v", st)
	}
	lines := strings.Join(aud.all(), "\n")
	if !strings.Contains(lines, "autostart") || strings.Count(lines, "autostart") != 2 {
		t.Errorf("the autostart is not one intent and one result line: %s", lines)
	}
}

// A lifecycle spawner over an inner spawner that maps nothing gives no container view and calls every path the workspaces' (fail closed: the runner refuses both a container
// run and a host run's transcript then).
func TestTheLifecycleSpawnerOverASpawnerWithoutAMapperFailsClosed(t *testing.T) {
	s := &lifeSpawner{inner: &hostSpy{}}
	if _, ok := s.ContainerView("/srv/state/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/work"); ok {
		t.Error("a view from an inner spawner without one")
	}
	if !s.Inside("/home/u/.claude/projects/-x/a.jsonl") {
		t.Error("an inner spawner that cannot tell must make every path inside")
	}
}

// Task #1657 (#1647 P3-1): the harness main sets up refuses a directory under the state directory that is no registered workspace's, in either spelling, even when the host's
// check would allow it.
func TestTheInstalledHarnessRefusesAStrayDirectoryUnderTheStateDirectory(t *testing.T) {
	r := newE2ERig(t)
	rt := &workspaceRuntime{provider: r.p, registry: workspace.NewRegistry(r.store), state: r.state, configured: r.state + "/."}
	h := &claudewire.Harness{}
	h.SetRootCheck(func(context.Context, string, string) (bool, error) { return true, nil })
	rt.installInto(h)
	for _, dir := range []string{filepath.Join(r.state, "ws_cccccccccccccccccccccccccc", "work"), filepath.Join(r.state, "stray")} {
		if ok, err := h.CheckRoot(context.Background(), "claudecode:"+e2eUUID, dir); ok || err != nil {
			t.Errorf("%s: %v %v", dir, ok, err)
		}
	}
	if ok, err := h.CheckRoot(context.Background(), "claudecode:"+e2eUUID, r.root); !ok || err != nil {
		t.Errorf("a host directory: %v %v", ok, err)
	}
}

// SANDBOX-CREATE (task #1841), as live on rc.20: the sandbox probe fails in the container (bubblewrap cannot make namespaces with every capability dropped), yet a create with no
// tool succeeds, and the two prompts that follow (the read-only profile, whose argv says --permission-mode default) continue the same session. The bootstrap is never probed.
func TestE2EACreateWithNoToolIsNotProbedAndTwoPromptsFollowWhileTheProbeFails(t *testing.T) {
	r := newE2ERig(t, func(r *e2eRig) { r.d.ProbeMode = "false" })
	dir, _, err := r.workDir(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	view, ok := r.spawner().ContainerView(dir)
	if !ok {
		t.Fatal("no container view")
	}
	argv, err := claudecode.BuildCreateArgv(claudecode.CreateArgvConfig{UUID: e2eUUID, Root: view.Dir, Home: claudecode.ContainerHome})
	if err != nil {
		t.Fatal(err)
	}
	if err := claudecode.CheckArgvCreate(argv, claudecode.ContainerHome, nil); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=/usr/bin:/bin", "HOME=/home/ws", "LANG=C.UTF-8", "TERM=dumb", "CLAUDE_CONFIG_DIR=" + view.ClaudeHost}
	ch, err := r.spawner().Start(runner.Spec{Path: "/opt/claude/bin/claude", Argv: argv, Env: env, Dir: dir})
	if err != nil {
		t.Fatalf("the create bootstrap was refused with the probe failing: %v", err)
	}
	if _, err := ch.WriteStdin([]byte(claudecode.CirakBootstrapPrompt)); err != nil {
		t.Fatal(err)
	}
	_ = ch.CloseStdin()
	out, _ := io.ReadAll(ch.Stdout())
	if x := ch.Wait(); x.Unknown || x.Code != 0 || !strings.Contains(string(out), `"cwd":"/work/proj"`) {
		t.Fatalf("the bootstrap: %+v %s", x, out)
	}
	tr := r.transcriptOf("/work/proj")
	if b, err := os.ReadFile(tr); err != nil || !strings.Contains(string(b), "created by Cirak") {
		t.Fatalf("the bootstrap made no transcript: %q %v", b, err)
	}
	for i, prompt := range []string{"first prompt", "second prompt"} {
		out, err := r.run(t, dir, tr, prompt)
		if err != nil {
			t.Fatalf("prompt %d: %v (%s)", i, err, out)
		}
	}
	b, _ := os.ReadFile(tr)
	if !strings.Contains(string(b), "first prompt") || !strings.Contains(string(b), "second prompt") {
		t.Fatalf("the prompts are not the session's: %q", b)
	}
	for _, e := range r.d.ExecCmds() {
		if len(e) > 1 && e[1] == "probe-sandbox" {
			t.Fatalf("a sandbox probe ran: %v", r.d.ExecCmds())
		}
	}
}

// templated is the roots the ensurer makes workspaces for: the rig's root from go-worker and, when set, readRoot from go-read.
func (r *e2eRig) templated() map[string]string {
	m := map[string]string{r.root: "go-worker"}
	if r.readRoot != "" {
		m[r.readRoot] = "go-read"
	}
	return m
}

// deleteOfRig is the provider's delete switch of a rig that has an artifact directory (WS-DELETE-2); none leaves delete off, as every other case has it.
func deleteOfRig(artifacts string) *docker.DeleteConfig {
	if artifacts == "" {
		return nil
	}
	return &docker.DeleteConfig{ArtifactDir: artifacts}
}
