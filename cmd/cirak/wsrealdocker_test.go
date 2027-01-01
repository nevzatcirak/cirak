//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// REAL-DOCKER (task #1931): the whole path of a workspace against a REAL Docker daemon. Two defects reached a real host in rc.21 (workspace_session_held, workspace_storage for a
// project) that no fake could show, because every other test of the workspace plane talks to dockerfake. This test runs only in GitHub Actions (GITHUB_ACTIONS=true) when the runner's
// daemon answers; on any other machine it is skipped with a line that says so, and it never touches this host's daemon or /run/cirak-ws-sock. No workflow file is changed: the
// `Go checks` job runs it in its plain `go test ./...` (not under -race: the same path would run twice).
//
// What is real: the daemon (the runner's), the production provider and its engine calls, the ensurer, the router, the lifecycle spawner, the real wrapper (cirak-ws-run) and agent
// (cirak-ws-agent) built from this tree as static programs, the egress proxy built from this tree, an image with git, bubblewrap and socat and a numeric user, the real file system
// with real POSIX access lists and the real uid of the container user on the files.
//
// What is NOT real, and why (the list the task asks for; see also the issue's report):
//   - Claude Code is a small static stand-in (testdata/realclaude), no login, no model;
//   - the daemon is the runner's ROOTFUL daemon, not a rootless one: the provider refuses a daemon whose /info does not say name=rootless, so a small proxy in front of the real socket
//     adds that one word to GET /info and passes everything else through byte for byte. Rootless itself (user namespaces, the subuid map) is therefore NOT covered;
//   - no user-namespace map: the container user is 70000 and the daemon maps it to host uid 70000 (the identity), which is what the uid map the test gives the provider says;
//   - the daemon's own user is not another user (the socket check's owner and ACL answers are the test's: realFS.Lstat), and the peer check answers that user: the runner's
//     socket is root's and the Bridge never accepts that;
//   - the project quota (a project-quota file system) is not there: the disk watermark is the real free space of the runner;
//   - the Bridge's own process is the test binary;
//   - the root admission (CheckRoot) is a stub that admits every root: the real check of a root's path against the configured roots is not exercised here.
//
// Not covered at all (listed plainly): Delete (W6 is off in the production Bridge), the onboarding clone over https from the forge (no network, no credential), the egress proxy's
// allow list against real traffic (the proxy container is made and runs; nothing is fetched through it), OpenCode and code-server, a restart of the Bridge in the middle (the e2e rig has
// that against the fake), the bubblewrap sandbox as the maintainer's kernel builds it (here the runner's: the probe passes in the image, the CLI's own sandbox is the stand-in's no-op),
// the quota of a project-quota file system, and the negative step of a READ template (no write through the real access lists: only the fake rehearsal has it).
//
// Known real-host defects the test has found are recorded with knownDefect: the step runs, the failure is logged, and the day it passes the test fails and says to make it an ordinary
// assertion. None today: RD-DQ-2 (git refusing the seeded tree as "dubious ownership") was fixed by #1965 and is an ordinary assertion now.
const (
	realBridge    = "bridge-realdocker"
	realDaemonUID = 1005  // the daemon user the provider is told (the runner's socket is root's: see above)
	realCtrUID    = 70000 // the numeric user of the test image; the identity map gives the same host uid
	realLabel     = "cirak.bridge=" + realBridge
)

// The tests run only when GITHUB_ACTIONS=true AND RUNNER_ENVIRONMENT=github-hosted; with the first and not the second they fail before any socket is opened (REAL-DOCKER-3).
//
// realDockerStrict is true where the test must not skip for a missing daemon: GitHub Actions, linux, the plain (not -race) run, and no explicit escape. There a missing daemon, a
// moved socket or a missing docker command is a FAILURE: a runner image that loses its daemon must not turn the whole check into a green skip (review #1960 P2-1, FIX-1940). The one
// escape is CIRAK_REAL_DOCKER_OPTIONAL=1 (for a runner that is known to have no daemon); it is read nowhere else.
func realDockerStrict() bool {
	return os.Getenv("GITHUB_ACTIONS") == "true" && runtime.GOOS == "linux" && !realDockerRace && os.Getenv("CIRAK_REAL_DOCKER_OPTIONAL") != "1"
}

// realDockerMissing ends the test for a daemon (or the docker command) that is not there: a failure when realDockerStrict, a skip otherwise.
func realDockerMissing(t *testing.T, format string, args ...any) {
	t.Helper()
	if realDockerStrict() {
		t.Fatalf("REAL-DOCKER: "+format+" (GITHUB_ACTIONS=true on linux: this must not skip; CIRAK_REAL_DOCKER_OPTIONAL=1 is the explicit escape)", args...)
	}
	t.Skipf("REAL-DOCKER: skipped: "+format, args...)
}

// realDockerSocket is the runner's daemon socket; a daemon that is not there is a failure in CI (realDockerStrict) and a skip elsewhere. CIRAK_REAL_DOCKER_SOCKET names another socket path
// (the gate's own test points it at nothing).
func realDockerSocket(t *testing.T) string {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("REAL-DOCKER: skipped: it runs only in GitHub Actions (GITHUB_ACTIONS=true); this machine's Docker daemon is never used")
	}
	// the guard for a worker's host (REAL-DOCKER-3): GITHUB_ACTIONS=true alone is not enough to touch a Docker socket; the runner must say it is GitHub-hosted. This comes before the
	// race skip, before the escape and before any socket is looked at: a host that sets GITHUB_ACTIONS by mistake gets a failure with a clear line, never a connection.
	if os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Fatalf("REAL-DOCKER: GITHUB_ACTIONS=true but RUNNER_ENVIRONMENT=%q: this is not a GitHub-hosted runner, so no Docker socket is opened (a worker's host must not set GITHUB_ACTIONS)", os.Getenv("RUNNER_ENVIRONMENT"))
	}
	if realDockerRace {
		t.Skip("REAL-DOCKER: skipped under -race: the same path runs in the plain test run")
	}
	sock := "/var/run/docker.sock"
	if v := os.Getenv("CIRAK_REAL_DOCKER_SOCKET"); v != "" { // a test of this gate points it at nothing, so that no daemon of the machine is ever asked
		sock = v
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", sock)
	}}, Timeout: 5 * time.Second}
	resp, err := c.Get("http://docker/_ping")
	if err != nil {
		realDockerMissing(t, "no Docker daemon answers at %s (%v)", sock, err)
	}
	_ = resp.Body.Close()
	if _, err := exec.LookPath("docker"); err != nil {
		realDockerMissing(t, "no docker command to prepare the test image")
	}
	return sock
}

// dockerCLI runs the docker command for FIXTURES only (images, the local registry, cleanup); the provider under test never uses it.
func dockerCLI(t *testing.T, in string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "docker", args...)
	if in != "" {
		c.Stdin = strings.NewReader(in)
	}
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out.String())
	}
	return out.String()
}

func dockerQuiet(args ...string) string {
	out, _ := exec.Command("docker", args...).CombinedOutput()
	return strings.TrimSpace(string(out))
}

// goStatic puts one program of this tree, built as a static binary (the parts volume and the images need static programs), at out. CI-TIME (#3079): the real-Docker tests asked for the same four
// programs again in every rig (three link steps of the whole cirak program among them); a program is now built ONCE in a run of the tests and copied, and the directory that holds the builds is
// removed when the tests end (TestMain). The tree does not change while the tests run, so a copy is what a build would make.
func goStatic(t *testing.T, out, pkg string) {
	t.Helper()
	built := staticBuilt(t, pkg)
	b, err := os.ReadFile(built)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

var staticBuilds = struct {
	sync.Mutex
	dir   string
	done  map[string]string
	count int // the builds that ran (a test reads it)
}{done: map[string]string{}}

// staticBuilt returns the path of pkg's static build, making it if this run of the tests has not yet.
func staticBuilt(t *testing.T, pkg string) string {
	t.Helper()
	staticBuilds.Lock()
	defer staticBuilds.Unlock()
	if p, ok := staticBuilds.done[pkg]; ok {
		return p
	}
	if staticBuilds.dir == "" {
		d, err := os.MkdirTemp("", "cirak-static-")
		if err != nil {
			t.Fatal(err)
		}
		staticBuilds.dir = d
	}
	out := filepath.Join(staticBuilds.dir, strconv.Itoa(len(staticBuilds.done))+"-"+filepath.Base(pkg))
	c := exec.Command("go", "build", "-trimpath", "-o", out, pkg)
	c.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if o, err := c.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, o)
	}
	staticBuilds.count++
	staticBuilds.done[pkg] = out
	return out
}

// removeStaticBuilds is TestMain's: the builds are the run's and go with it.
func removeStaticBuilds() {
	staticBuilds.Lock()
	defer staticBuilds.Unlock()
	if staticBuilds.dir != "" {
		_ = os.RemoveAll(staticBuilds.dir)
	}
}

var digestLine = regexp.MustCompile(`digest: (sha256:[0-9a-f]{64})`)

// realImages builds the workspace image (alpine with git, bubblewrap, socat and the numeric user 70000) and the egress proxy image (the program on scratch, user 65532), pushes both to
// a throwaway registry on 127.0.0.1 and returns their digest-pinned names, which is the only form a template accepts.
func realImages(t *testing.T, tmp, proxyBin string) (ws, px string) {
	t.Helper()
	dockerQuiet("rm", "-f", "cirak-rd-registry")
	dockerCLI(t, "", "run", "-d", "--name", "cirak-rd-registry", "-p", "127.0.0.1:5000:5000", "registry:2")
	t.Cleanup(func() { dockerQuiet("rm", "-f", "cirak-rd-registry") })
	for i := 0; i < 60; i++ {
		if r, err := http.Get("http://127.0.0.1:5000/v2/"); err == nil {
			_ = r.Body.Close()
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	wsDir := filepath.Join(tmp, "img-ws")
	pxDir := filepath.Join(tmp, "img-px")
	for _, d := range []string{wsDir, pxDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wsDir, "Dockerfile"), []byte("FROM alpine:3.20\nRUN apk add --no-cache git bubblewrap socat && mkdir -p /home/ws /work && chown 70000:70000 /home/ws /work\nUSER 70000:70000\nWORKDIR /work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(proxyBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pxDir, "cirak-egress-proxy"), b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pxDir, "Dockerfile"), []byte("FROM scratch\nCOPY cirak-egress-proxy /cirak-egress-proxy\nUSER 65532:65532\nENTRYPOINT [\"/cirak-egress-proxy\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	push := func(name, dir string) string {
		ref := "127.0.0.1:5000/" + name + ":t"
		dockerCLI(t, "", "build", "-q", "-t", ref, dir)
		out := dockerCLI(t, "", "push", ref)
		m := digestLine.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no digest in the push of %s:\n%s", name, out)
		}
		t.Cleanup(func() { dockerQuiet("rmi", "-f", ref) })
		return "127.0.0.1:5000/" + name + "@" + m[1]
	}
	return push("cirak-rd-ws", wsDir), push("cirak-rd-px", pxDir)
}

// rootlessProxy listens on a socket of its own and relays every connection to the runner's daemon byte for byte, except one request: GET /<version>/info, whose answer gets the one
// security option the provider insists on (name=rootless). The Engine opens one connection per call and upgrades (hijacks) some of them: after the first request line the proxy is a
// plain pipe, so nothing else is changed.
func rootlessProxy(t *testing.T, upstream, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serveRootless(c, upstream)
		}
	}()
}

func serveRootless(c net.Conn, upstream string) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.Peek(1)
	_ = line
	if err != nil {
		return
	}
	// read the request head without consuming the body
	var head []byte
	for {
		b, err := br.ReadByte()
		if err != nil {
			return
		}
		head = append(head, b)
		if bytes.HasSuffix(head, []byte("\r\n\r\n")) {
			break
		}
		if len(head) > 1<<16 {
			return
		}
	}
	up, err := net.Dial("unix", upstream)
	if err != nil {
		return
	}
	defer up.Close()
	first, _, _ := strings.Cut(string(head), "\r\n")
	if strings.HasPrefix(first, "GET /") && strings.Contains(first, "/info ") {
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(head)))
		if err != nil {
			return
		}
		req.Header.Set("Connection", "close")
		if err := req.Write(up); err != nil {
			return
		}
		resp, err := http.ReadResponse(bufio.NewReader(up), req)
		if err != nil {
			return
		}
		body, _ := io.ReadAll(resp.Body)
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			so, _ := m["SecurityOptions"].([]any)
			m["SecurityOptions"] = append(so, "name=rootless")
			body, _ = json.Marshal(m)
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.TransferEncoding = nil
		resp.Header.Set("Content-Length", fmt.Sprint(len(body)))
		resp.Header.Set("Connection", "close")
		_ = resp.Write(c)
		return
	}
	if _, err := up.Write(head); err != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(up, br)
		if u, ok := up.(*net.UnixConn); ok {
			_ = u.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(c, up)
		if u, ok := c.(*net.UnixConn); ok {
			_ = u.CloseWrite()
		}
	}()
	wg.Wait()
}

// realFS is the real file system (real access lists, real owners) with the three answers a test machine cannot give the way 7.1 wants them: the daemon's socket and the directories
// above it (the proxy's socket stands for a daemon that belongs to its own user and lets the Bridge in through one named entry).
type realFS struct {
	docker.FS
	sock string
}

// ClearDir is the real file system's optional facility, passed through (the embedded interface hides it from the provider's type assertion, which would
// otherwise make ClearCache answer workspace_storage without ever reaching the cleaner).
func (f realFS) ClearDir(p string) error {
	return f.FS.(docker.CacheClearer).ClearDir(p)
}

func (f realFS) Lstat(p string) (docker.FileInfo, error) {
	switch {
	case p == f.sock:
		return docker.FileInfo{Mode: os.ModeSocket | 0o660, UID: realDaemonUID, GID: realDaemonUID, Access: docker.SocketACL(uint32(os.Getuid()))}, nil
	case p == filepath.Dir(f.sock):
		return docker.FileInfo{Mode: os.ModeDir | 0o710, UID: realDaemonUID, GID: realDaemonUID, Access: docker.SocketDirACL(uint32(os.Getuid()))}, nil
	case strings.HasPrefix(f.sock, strings.TrimSuffix(p, "/")+"/"):
		return docker.FileInfo{Mode: os.ModeDir | 0o755}, nil
	}
	return f.FS.Lstat(p)
}

func realUIDMap(string, uint32) ([]docker.IDRange, error) {
	return []docker.IDRange{{Inside: 65536, Outside: 65536, Count: 65536}}, nil
}

// realRig is the Bridge's side over the runner's daemon, assembled as boot() of the e2e rig does it but with the real file system and no fake daemon.
// realThroughFilter makes the rig's provider talk to the production filter (DOCKER-1) and realFilter is that filter, for the test to ask what it refused.
var (
	realThroughFilter bool
	realFilter        *docker.Filter
)

func newRealRig(t *testing.T) *e2eRig { return newRealRigApps(t, "apps") }

// newRealRigApps is newRealRig with the parts directory named appsName (a sibling of the others in the rig's base, as an installation names them: apps-rc22). r.rebuild(dir) makes the
// Bridge's provider again over another parts directory with the same tree, as an upgrade does (WS-UPGRADE-REAL, #2034).
func newRealRigApps(t *testing.T, appsName string) *e2eRig {
	t.Helper()
	upstream := realDockerSocket(t)
	t.Setenv("DOCKER_HOST", "unix://"+upstream)
	base, err := os.MkdirTemp("", "cirak-rd-")
	if err != nil {
		t.Fatal(err)
	}
	base, _ = filepath.EvalSymlinks(base)
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // files made by the container user are the Bridge's through their access lists; whatever is left is removed by a container, as root
		_ = os.RemoveAll(base)
		if _, err := os.Stat(base); err == nil {
			dockerQuiet("run", "--rm", "-v", base+":/x", "alpine:3.20", "sh", "-c", "rm -rf /x/* /x/.[!.]*")
			_ = os.RemoveAll(base)
		}
	})
	r := &e2eRig{state: filepath.Join(base, "state"), root: filepath.Join(base, "srv", "go"), apps: filepath.Join(base, appsName), store: &keepStore{recs: map[workspace.ID]workspace.Record{}},
		host: &hostSpy{}, bridge: realBridge, rights: "work"}
	for _, d := range []string{r.state, r.root, r.apps, filepath.Join(r.apps, "bin"), filepath.Join(base, "dsock")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{r.apps, filepath.Join(r.apps, "bin")} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools := filepath.Join(base, "tools")
	if err := os.Mkdir(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	goStatic(t, filepath.Join(r.apps, "bin", "cirak-ws-run"), "github.com/nevzatcirak/cirak/cmd/cirak-ws-run")
	goStatic(t, filepath.Join(r.apps, "bin", "cirak-ws-agent"), "github.com/nevzatcirak/cirak/cmd/cirak-ws-agent")
	goStatic(t, filepath.Join(r.apps, "bin", "claude"), "github.com/nevzatcirak/cirak/cmd/cirak/testdata/realclaude")
	goStatic(t, filepath.Join(tools, "cirak-egress-proxy"), "github.com/nevzatcirak/cirak/cmd/cirak-egress-proxy")
	for _, n := range []string{"cirak-ws-run", "cirak-ws-agent", "claude"} {
		if err := os.Chmod(filepath.Join(r.apps, "bin", n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wsImg, pxImg := realImages(t, base, filepath.Join(tools, "cirak-egress-proxy"))
	t.Cleanup(func() { // everything of this Bridge on the daemon
		for _, args := range [][]string{{"ps", "-aq", "--filter", "label=" + realLabel}} {
			if ids := strings.Fields(dockerQuiet(args...)); len(ids) > 0 {
				dockerQuiet(append([]string{"rm", "-f", "-v"}, ids...)...)
			}
		}
		if ids := strings.Fields(dockerQuiet("network", "ls", "-q", "--filter", "label="+realLabel)); len(ids) > 0 {
			dockerQuiet(append([]string{"network", "rm"}, ids...)...)
		}
	})
	sock := filepath.Join(base, "dsock", "docker.sock")
	if realThroughFilter { // DOCKER-1: the provider's socket is the production filter's, in front of the (rootless-saying) proxy in front of the runner's daemon
		inner := filepath.Join(base, "dsock", "inner.sock")
		rootlessProxy(t, upstream, inner)
		realFilter = docker.NewFilter(r.state, r.apps, r.state)
		fl, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		fsrv := &http.Server{Handler: realFilter.Handler(inner)}
		go func() { _ = fsrv.Serve(fl) }()
		t.Cleanup(func() { _ = fsrv.Close() })
	} else {
		rootlessProxy(t, upstream, sock)
	}

	tree := os.DirFS(r.apps)
	pin, err := docker.VolumeDigest(tree)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"` + wsImg + `","harnesses":["claudecode"],"limits":{"cpus":1,"memory_mib":512,"pids":256,"disk_gib":1,"max_runs":2},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"},"rights":"work"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.sock = sock
	r.templates = ts
	fsx := realFS{FS: docker.OSFS(), sock: sock}
	if err := fsx.SetACL(r.state, false, docker.TraverseACL(realDaemonUID)); err != nil {
		t.Fatalf("the state directory cannot hold an access list on this runner: %v", err)
	}
	build := func(appsDir string) {
		tr := os.DirFS(appsDir)
		var err error
		r.p, err = docker.New(docker.Config{UIDMap: realUIDMap, Socket: sock, BridgeID: realBridge, StateDir: r.state, BridgeUID: uint32(os.Getuid()),
			Templates: ts, Registry: workspace.NewRegistry(r.store), MaxWorkspaces: 4, FS: fsx,
			Peer: func(net.Conn) (uint32, error) { return realDaemonUID, nil }, CheckRoot: func(context.Context, string) error { return nil },
			AppsDir: appsDir, AppsFS: func(string) fs.FS { return tr }, ClaudeRunMax: 60 * time.Second,
			Egress:          &docker.EgressConfig{ProxyImage: pxImg},
			Delete:          deleteOfRig(r.artifacts),
			HostMemoryMiB:   r.hostMemoryMiB,
			HostMemoryRead:  docker.ReadHostMemory, // MEMORY-GATE: as production builds it; the second agent's run needs its share (256 MiB) of the 512 MiB workspace free
			ReapFromOutside: true,                  // as production builds it: the daemon's own process list is the witness of a run's end
		})
		if err != nil {
			t.Fatalf("the provider over the runner's daemon: %v", err)
		}
		r.apps = appsDir
		r.ens = newWorkspaceEnsurer(r.p, realBridge, r.state, r.templated())
		r.ens.useACL(uint32(os.Getuid()), r.p.ContainerUID)
		r.ens.useTools(r.p.PrepareTools) // as workspaceruntime.go wires it (FIX-2057)
		r.router = newWorkspaceRouter(r.state, r.host, r.p.ClaudeSpawner)
	}
	build(r.apps)
	r.rebuild = build
	t.Cleanup(func() { realDiagnose(t, r) })
	return r
}

// realDiagnose prints what a person would look at when the test failed: the Bridge's containers, their logs, and the workspace directory as the files really are (owner, mode, list).
// It runs only on failure and prints nothing that is a secret (there is none in this test).
func realDiagnose(t *testing.T, r *e2eRig) {
	if !t.Failed() {
		return
	}
	t.Logf("docker events of the last ten minutes (create, start, die with the exit code, destroy; the Bridge's short-lived containers are gone by now):\n%s",
		dockerQuiet("events", "--since", "10m", "--until", "1s", "--filter", "type=container", "--filter", "label="+realLabel, "--format", "{{.Time}} {{.Action}} {{index .Actor.Attributes \"name\"}} exit={{index .Actor.Attributes \"exitCode\"}}"))
	t.Logf("docker ps -a:\n%s", dockerQuiet("ps", "-a", "--filter", "label="+realLabel, "--format", "{{.Names}} {{.Status}} {{.Image}}"))
	for _, id := range strings.Fields(dockerQuiet("ps", "-aq", "--filter", "label="+realLabel)) {
		t.Logf("logs of %s:\n%s", id, dockerQuiet("logs", "--tail", "40", id))
	}
	out, _ := exec.Command("ls", "-lanR", filepath.Join(r.state)).CombinedOutput()
	if len(out) > 6000 {
		out = out[:6000]
	}
	t.Logf("state tree:\n%s", out)
	if o, err := exec.Command("getfacl", "-p", "-R", filepath.Join(r.state)).CombinedOutput(); err == nil && len(o) < 8000 {
		t.Logf("access lists:\n%s", o)
	}
}

func TestRealDockerTheWholePathOfAWorkspace(t *testing.T) {
	r := newRealRig(t)
	cs := rehearsalBridge(t, r)
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "root": r.root, "subdirectory": "proj", "idempotency_key": "realdocker-create-0001"})
	sid, _ := created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") {
		t.Fatalf("create_session = %v", created)
	}
	prompt := func(key, text string) map[string]any {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		done := rawait(t, cs, sent["execution_id"].(string))
		if done["state"] != "completed" {
			t.Fatalf("the execution of %q ended %v", text, done)
		}
		return done
	}
	prompt("realdocker-send-0001", "first prompt")
	prompt("realdocker-send-0002", "second prompt")

	// FIX-2022-2: a daemon whose kernel has no swap accounting stores -1; the swap is the memory (no swap above the limit) only where `docker info` says SwapLimit true
	wantSwap := "536870912"
	if dockerQuiet("info", "-f", "{{.SwapLimit}}") != "true" {
		wantSwap = "-1"
	}
	// LIMITS-1 (ADR-022 A2 section 5, D139 DQ-8): the limits the daemon reports are the recorded ones, and the swap is the memory (no swap above the limit). The raise and the lowering of a
	// stopped or running container belong to PR 2 (the update call), which adds their cases here.
	if got := strings.Fields(dockerQuiet("inspect", "-f", "{{.HostConfig.Memory}} {{.HostConfig.MemorySwap}} {{.HostConfig.NanoCpus}} {{.HostConfig.PidsLimit}}", docker.ContainerName(r.id()))); len(got) != 4 ||
		got[0] != "536870912" || got[1] != wantSwap || got[2] != "1000000000" || got[3] != "256" {
		t.Errorf("the container's limits (memory, swap, cpus, pids) = %v, want 512 MiB, swap %s, one CPU and 256 processes", got, wantSwap)
	}
	// LIMITS-2 (ADR-022 A2 5.2, D139 DQ-8): one raise of the running workspace, applied at once through the update call, and one lowering, which waits for the stop and is applied by the next
	// start. The record carries what is applied after each.
	{
		ctx := context.Background()
		recorded := func() workspace.Limits {
			recs, _ := r.store.Records(ctx)
			for _, x := range recs {
				if x.ID == r.id() {
					return x.Limits
				}
			}
			return workspace.Limits{}
		}
		wanted := workspace.Limits{MemoryMiB: 768, CPUs: 1, PIDs: 320, DiskGiB: 1}
		r.p.SetWantedLimits(func(context.Context, workspace.Record) (workspace.Limits, bool) { return wanted, true })
		limits := func() []string {
			return strings.Fields(dockerQuiet("inspect", "-f", "{{.HostConfig.Memory}} {{.HostConfig.MemorySwap}} {{.HostConfig.NanoCpus}} {{.HostConfig.PidsLimit}}", docker.ContainerName(r.id())))
		}
		swapOf := func(mib int) string {
			if wantSwap == "-1" {
				return "-1"
			}
			return strconv.FormatInt(int64(mib)<<20, 10)
		}
		if eff, err := r.p.ApplyWanted(ctx, r.id()); err != nil || eff != docker.LimitsApplied {
			t.Fatalf("the raise of a running workspace: %v %v", eff, err)
		}
		if got := limits(); len(got) != 4 || got[0] != "805306368" || got[1] != swapOf(768) || got[2] != "1000000000" || got[3] != "320" {
			t.Errorf("after the raise (memory, swap, cpus, pids) = %v, want 768 MiB, swap %s, one CPU and 320 processes", got, swapOf(768))
		}
		if l := recorded(); l.MemoryMiB != 768 || l.PIDs != 320 {
			t.Errorf("the record after the raise: %+v", l)
		}
		wanted.MemoryMiB = 640
		if eff, err := r.p.ApplyWanted(ctx, r.id()); err != nil || eff != docker.LimitsWaits {
			t.Fatalf("the lowering of a running workspace: %v %v", eff, err)
		}
		if got := limits(); len(got) != 4 || got[0] != "805306368" {
			t.Errorf("a lowering under a running container changed it: %v", got)
		}
		if err := r.p.Stop(ctx, r.id()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if err := r.p.Start(ctx, r.id()); err != nil {
			t.Fatalf("Start after the lowering: %v", err)
		}
		if got := limits(); len(got) != 4 || got[0] != "671088640" || got[1] != swapOf(640) || got[3] != "320" {
			t.Errorf("after the next start (memory, swap, cpus, pids) = %v, want 640 MiB, swap %s and 320 processes", got, swapOf(640))
		}
		if l := recorded(); l.MemoryMiB != 640 {
			t.Errorf("the record after the start: %+v", l)
		}
	}
	transcript := filepath.Join(r.state, string(r.id()), "claude", "projects", "-work-proj", strings.TrimPrefix(sid, "claudecode:")+".jsonl")
	last := func() string {
		t.Helper()
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("the transcript: %v", err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return ls[len(ls)-1]
	}
	if l := last(); !strings.Contains(l, "seen 2 earlier turn(s) in /work/proj") { // the create's bootstrap and the first prompt are the two turns before it
		t.Fatalf("the second prompt did not continue the session: %s", l)
	}
	wsDir := filepath.Join(r.state, string(r.id()))
	work := filepath.Join(wsDir, "work", "proj")

	// a work run writes a file and runs a command: the files are the container user's (uid 70000 on the real disk), and the Bridge reads and removes them through the access lists
	prompt("realdocker-send-0003", "write a file and run a command")
	if l := last(); !strings.Contains(l, "wrote=true ran=true") {
		t.Fatalf("the work run: %s", l)
	}
	for _, f := range []string{"made.txt", "ran.txt"} {
		fi, err := os.Stat(filepath.Join(work, f))
		if err != nil {
			t.Fatalf("%s of the run: %v", f, err)
		}
		if uid := fi.Sys().(*syscall.Stat_t).Uid; uid != realCtrUID {
			t.Errorf("%s belongs to uid %d, want the container user's %d", f, uid, realCtrUID)
		}
	}
	if b, err := os.ReadFile(filepath.Join(work, "made.txt")); err != nil || string(b) != "written by the run\n" {
		t.Errorf("the Bridge cannot read what the run wrote: %q %v", b, err)
	}
	// and the other way: a file the Bridge writes is read by the container user
	if err := os.WriteFile(filepath.Join(work, "from-bridge.txt"), []byte("hello from the Bridge\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prompt("realdocker-send-0004", "read from-bridge.txt")
	if l := last(); !strings.Contains(l, "file says: hello from the Bridge") {
		t.Errorf("the container user does not read the Bridge's file: %s", l)
	}

	// a run leaves a server behind (D122): the next run reaches it
	prompt("realdocker-send-0005", "start a server")
	if l := last(); !strings.Contains(l, "server started=true") {
		t.Fatalf("the run that starts a server: %s", l)
	}
	prompt("realdocker-send-0006", "reach the server")
	if l := last(); !strings.Contains(l, "server says alive") {
		t.Errorf("the next run does not reach the server the earlier run left: %s", l)
	}

	// D127 item 2: a program can be run from /tmp (it is mounted without noexec)
	prompt("realdocker-send-0006b", "run from tmp")
	if l := last(); !strings.Contains(l, "tmprun=ok") {
		t.Errorf("a program could not be run from /tmp: %s", l)
	}

	// the cache (D124) is written by a run into the workspace's cache directory, and is kept across a stop and a start; a process left behind is not
	prompt("realdocker-send-0007", "download a module")
	if l := last(); !strings.Contains(l, "downloaded=true") {
		t.Fatalf("the run could not write the workspace's cache: %s", l)
	}
	mod := filepath.Join(docker.CacheDir(r.state, r.id()), "go-mod", "example.com", "m@v1.0.0", "go.mod")
	if _, err := os.Stat(mod); err != nil {
		t.Fatalf("the module is not in the workspace's cache directory: %v", err)
	}
	ctx := context.Background()
	if err := r.p.Stop(ctx, r.id()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := r.p.Start(ctx, r.id()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	prompt("realdocker-send-0008", "use the module")
	if l := last(); !strings.Contains(l, "found=true") {
		t.Errorf("the cache did not survive a stop and a start: %s", l)
	}
	prompt("realdocker-send-0009", "reach the server")
	if l := last(); !strings.Contains(l, "no server") {
		t.Errorf("a server left behind survived the stop: %s", l)
	}
	if b, err := os.ReadFile(filepath.Join(work, "made.txt")); err != nil || string(b) != "written by the run\n" {
		t.Errorf("the work directory after a stop and a start: %q %v", b, err)
	}

	// WS-CLEAN (ADR-038 A12, #1918): a Go-shaped module cache (0555 directories of the container user) which the Bridge's uid cannot remove is emptied through the cleaner container
	prompt("realdocker-send-0010", "make a read-only module cache")
	if l := last(); !strings.Contains(l, "readonly cache=true") {
		t.Fatalf("the run could not make a read-only cache: %s", l)
	}
	if err := r.p.Stop(ctx, r.id()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	cache := docker.CacheDir(r.state, r.id())
	if err := os.RemoveAll(filepath.Join(cache, "go-mod", "ro.example")); err == nil {
		t.Logf("note: the Bridge's own removal of the 0555 tree worked here, so the cleaner is not what is proven below")
	}
	if err := r.p.ClearCache(ctx, r.id()); err != nil {
		// what a person would run to see why: the same cleaner by hand, its output and exit code (no secret is in this test)
		img := strings.TrimSpace(dockerQuiet("inspect", "-f", "{{.Config.Image}}", docker.ContainerName(r.id())))
		co, cerr := exec.Command("docker", "run", "--rm", "--network", "none", "--cap-drop", "ALL", "--read-only", "--security-opt", "no-new-privileges", "-u", "70000:70000",
			"--entrypoint", "", "-v", r.apps+":"+docker.AppsMount+":ro", "-v", cache+":/clean/cache", img, docker.WrapperPath, "clean", "cache").CombinedOutput()
		t.Logf("the cleaner by hand: err=%v output=%q", cerr, co)
		t.Fatalf("ClearCache (the cleaner of a 0555 module cache): %v", err)
	}
	if es, err := os.ReadDir(cache); err != nil || len(es) != 0 {
		t.Errorf("the cache after the clear: %v %v", es, err)
	}
}

// TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt is the same path one level down: no MCP, one run through the router and the real wrapper, with what the wrapper's end looked like
// when it did not end well (the closed fields of the exit, never the daemon's text).
func TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt(t *testing.T) {
	r := newRealRig(t)
	dir, _, err := r.workDir(context.Background(), "proj")
	if err != nil {
		t.Fatalf("the workspace: %v", err)
	}
	out, err := r.run(t, dir, r.transcriptOf("/work/proj"), "first prompt")
	if err != nil {
		t.Fatalf("one run: %v\nstdout: %s", err, out)
	}
	if !strings.Contains(out, `"cwd":"/work/proj"`) && !strings.Contains(out, `"cwd": "/work/proj"`) {
		t.Errorf("the stand-in did not run in the container's /work/proj: %s", out)
	}
	// HOTFIX-RC23-INIT (#2006): the stand-in reports what the real CLI does, four builtin plugins as objects, so a container run that refuses plugins fails here, not on a live Bridge.
	if n := strings.Count(out, `@builtin"`); n != 4 || !strings.Contains(out, `"claude_code_version":"2.1.325"`) {
		t.Errorf("the stand-in's init does not carry the four builtin plugins and the pinned version: %s", out)
	}
}

// realProjectBridge is the rig of the project tests: a bound project (a clone the Bridge holds, made as the rehearsal makes it), the Bridge with the project wiring and the production seeder
// and audit line, and the id and host directory of the project's workspace.
func realProjectBridge(t *testing.T) (r *e2eRig, project string, cs *sdk.ClientSession, id workspace.ID, wsDir string) {
	t.Helper()
	r, project, cs, id, wsDir, _ = realProjectBridgeApps(t, "apps")
	return r, project, cs, id, wsDir
}

// realProjectBridgeApps is realProjectBridge over a parts directory named appsName (an upgrade makes the Bridge again over another one: r.rebuild), and gives the wiring so that the
// Bridge made again is wired the same way.
func realProjectBridgeApps(t *testing.T, appsName string) (r *e2eRig, project string, cs *sdk.ClientSession, id workspace.ID, wsDir string, wire func(*lifecycleWiring, *workspaceRuntime, *claudewire.Harness, *security.Policy)) {
	t.Helper()
	r = newRealRigApps(t, appsName)
	cloneRoot := filepath.Join(realDir(t), "clones")
	project = filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("the api project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "add", "-A")
	gitHere(t, project, "commit", "-q", "-m", "init")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	// the project may have two workspaces (D136, SPLIT-1): what the console sets; a case that opens only `main` is not changed by it
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned, Limits: &projects.Limits{MaxWorkspaces: 2}}}
	wire = func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
		rt.defaultTemplate = "go-worker"
		b := wsbind.New(cloneRoot, []string{"acme"}, reg, rt.Registry(), nil)
		git, _ := exec.LookPath("git")
		cfg := &projects.Config{CloneRoot: cloneRoot, RegistryDir: githome, CloneMaxBytes: 1 << 30}
		lc.setBindings(rt, b, 4, projectSeeder(rt, cfg, git, os.Getuid()))
		rt.Ensurer().useBindings(b, rt.defaultTemplate, 4, "chat", bindAuditLine) // the production audit line, not a stub
		rt.Ensurer().setProjectMaxWorkspaces(registryMaxWorkspaces(reg))          // as wireProjectBindings
		if harness.RootAdmission() {
			harness.SetWorkspaceRootCheck(boundWorkspaceCheck(policy, admitsBound(b)))
		}
	}
	cs = rehearsalBridgeWith(t, r, wire)
	id = workspaceIDFor(realBridge, project)
	wsDir = filepath.Join(r.state, string(id))
	return r, project, cs, id, wsDir, wire
}

// TestRealDockerAProjectIsSeededAndTheRunCommitsInIt is the project half of the path (ADR-022 A1): a bound project (a clone the Bridge holds), create_session{project}, the seed that
// fills the work directory before the container ever runs, the access lists on the seeded tree as the container user meets them, a read of the repository and a commit by a run.
// Onboarding itself (the clone over https from the forge) is not here: it needs the network and the forge's credential; the clone is made as the rehearsal makes it.
func TestRealDockerAProjectIsSeededAndTheRunCommitsInIt(t *testing.T) {
	r, project, cs, id, wsDir := realProjectBridge(t)

	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-proj-0001"})
	sid, _ := created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") {
		t.Fatalf("create_session = %v", created)
	}
	if w, _ := created["workspace"].(map[string]any); w == nil || w["seeded"] != true || w["branch"] != "cirak/main" || w["created"] != true {
		t.Errorf("the workspace of the answer: %v", created["workspace"])
	}
	if b, _ := os.ReadFile(filepath.Join(wsDir, "seed")); strings.TrimSpace(string(b)) != "done" {
		t.Fatalf("the seed marker is %q", b)
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "main", "src", "main.go")); err != nil || string(b) != "package main\n" {
		t.Fatalf("work/src/main.go: %q %v", b, err)
	}
	uuid := strings.TrimPrefix(sid, "claudecode:")
	transcript := filepath.Join(wsDir, "claude", "projects", "-work-main", uuid+".jsonl")
	last := func() string {
		t.Helper()
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("the transcript: %v", err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return ls[len(ls)-1]
	}
	prompt := func(key, text string) {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		if done := rawait(t, cs, sent["execution_id"].(string)); done["state"] != "completed" {
			t.Fatalf("the execution of %q ended %v", text, done)
		}
	}
	prompt("realdocker-proj-0002", "read src/main.go")
	if l := last(); !strings.Contains(l, "seen 1 earlier turn(s) in /work/main") || !strings.Contains(l, "file says: package main") {
		t.Fatalf("the container user does not read the seeded repository: %s", l)
	}
	// D133 (HOTFIX-GIT, #1965): the tree is the Bridge's (the seed ran as the Bridge) and the container user is another uid. Plain git works there with no -c safe.directory and no
	// -c user.*: the workspace's own global configuration trusts /work and gives the fallback author. (This was the known defect RD-DQ-2 and is now a hard assertion.)
	prompt("realdocker-proj-0002b", "git first")
	l := last()
	for _, w := range []string{"status=ok", "log=ok", "add=ok", "commit=ok", "author=cirak-agent@workspace.invalid", "switch=ok", "branch=agent-branch", "cfg=" + docker.GitConfigPath} {
		if !strings.Contains(l, w) {
			t.Errorf("git in the seeded workspace: want %q in: %s", w, l)
		}
	}
	// Stop and Start, then a second commit on the branch the first run made
	ctx := context.Background()
	if err := r.p.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := r.p.Start(ctx, id); err != nil {
		t.Fatalf("Start: %v", err)
	}
	prompt("realdocker-proj-0003", "git again")
	if l := last(); !strings.Contains(l, "commit=ok") || !strings.Contains(l, "branch=agent-branch") || !strings.Contains(l, "a second change after the restart | a change by the run") {
		t.Errorf("the second commit after a stop and a start: %s", l)
	}
	// a repository's own author wins over the fallback
	prompt("realdocker-proj-0003b", "git own author")
	if l := last(); !strings.Contains(l, "commit=ok") || !strings.Contains(l, "author=owner@example.invalid") {
		t.Errorf("the repository's own author does not win: %s", l)
	}
	prompt("realdocker-proj-0004", "last commit")
	if l := last(); !strings.Contains(l, "last commit: a change under the repository author") {
		t.Fatalf("the next run does not see the commit: %s", l)
	}
	if b, _ := os.ReadFile(filepath.Join(project, "README.md")); string(b) != "the api project\n" {
		t.Errorf("the project's own clone changed: %q", b)
	}
	// the Bridge still reads what the run committed (a ref and the working tree, no git of the host on the container's tree) and can delete the tree it seeded
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "main", ".git", "refs", "heads", "agent-branch")); err != nil || len(strings.TrimSpace(string(b))) != 40 {
		t.Errorf("the Bridge cannot read the run's branch: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "main", "README.md")); err != nil || !strings.Contains(string(b), "changed by the run") {
		t.Errorf("the Bridge cannot read the run's change: %q %v", b, err)
	}
	if err := os.RemoveAll(filepath.Join(wsDir, "work", "main", ".git")); err != nil {
		t.Errorf("the Bridge cannot delete the repository the run wrote: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(wsDir, "work", "main", "src")); err != nil {
		t.Errorf("the Bridge cannot delete the tree it seeded: %v", err)
	}
}

// TestRealDockerTwoAgentsOfAProjectShareOneContainer is SHARE-1 (task #2012, ADR-022 A2 slice 3, D128, D139): create_session{project} twice puts two agents into the project's one container, each
// with its own copy of the repository and its own branch; both write, neither sees the other's change, and both run at the same time. This case runs in CI only (a daemon is needed).
func TestRealDockerTwoAgentsOfAProjectShareOneContainer(t *testing.T) {
	r, project, cs, id, wsDir := realProjectBridge(t)
	create := func(key string, extra map[string]any) map[string]any {
		t.Helper()
		a := map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": key}
		for k, v := range extra {
			a[k] = v
		}
		return rcall(t, cs, "create_session", a)
	}
	s1 := create("realdocker-share-0001", nil)
	s2 := create("realdocker-share-0002", nil) // no name: a new agent in the same container
	for i, c := range []map[string]any{s1, s2} {
		w, _ := c["workspace"].(map[string]any)
		want := []string{"main", "nightingale"}[i]
		if w == nil || w["agent"] != want || w["directory"] != "/work/"+want || w["branch"] != "cirak/"+want || w["id"] != string(id) || w["seeded"] != true {
			t.Errorf("session %d: the workspace of the answer is %v, want agent %s of workspace %s", i+1, c["workspace"], want, id)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(wsDir, "layout")); strings.TrimSpace(string(b)) != "2" {
		t.Errorf("the layout file is %q", b)
	}
	for _, ag := range []string{"main", "nightingale"} {
		if b, err := os.ReadFile(filepath.Join(wsDir, "work", ag, ".git", "HEAD")); err != nil || strings.TrimSpace(string(b)) != "ref: refs/heads/cirak/"+ag {
			t.Errorf("the HEAD of %s: %q %v", ag, b, err)
		}
		if b, err := os.ReadFile(filepath.Join(wsDir, "work", ag, "src", "main.go")); err != nil || string(b) != "package main\n" {
			t.Errorf("work/%s/src/main.go: %q %v", ag, b, err)
		}
	}
	if es, err := os.ReadDir(filepath.Join(wsDir, "stage")); err == nil && len(es) != 0 {
		t.Errorf("the stage holds %d entries after the copy", len(es))
	}
	// one container: the daemon lists one workspace container for the project, not two
	if out := dockerQuiet("ps", "-a", "--filter", "name="+docker.ContainerName(id), "--format", "{{.Names}}"); strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.Contains(out, docker.ContainerName(id)) {
		t.Errorf("the project's containers: %q", out)
	}
	sid := func(c map[string]any) string { return c["session_id"].(string) }
	// both can run at once: the first agent's run hangs, the second writes a file and runs a command meanwhile
	hang := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid(s1), "prompt": "hang", "idempotency_key": "realdocker-share-0003"})
	hid := hang["execution_id"].(string)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) && rcall(t, cs, "get_execution_status", map[string]any{"execution_id": hid})["state"] != "running" {
		time.Sleep(100 * time.Millisecond)
	}
	w2 := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid(s2), "prompt": "write a file and run a command", "idempotency_key": "realdocker-share-0004"})
	if done := rawait(t, cs, w2["execution_id"].(string)); done["state"] != "completed" {
		t.Fatalf("the second agent's run while the first runs: %v", done)
	}
	if st := rcall(t, cs, "get_execution_status", map[string]any{"execution_id": hid})["state"]; st != "running" {
		t.Errorf("the first agent's run is %v while the second wrote: not at once", st)
	}
	// the provider's run slots (what list_catalog's agents read; the catalog itself needs a native upstream this rig does not have): the first agent runs, the second does not
	if !r.p.AgentRunning(id, "/work/main") || r.p.AgentRunning(id, "/work/nightingale") || r.p.RunsOf(id) != 1 {
		t.Errorf("run slots: main running %v, nightingale running %v, runs %d; want true, false, 1", r.p.AgentRunning(id, "/work/main"), r.p.AgentRunning(id, "/work/nightingale"), r.p.RunsOf(id))
	}
	rcall(t, cs, "interrupt_execution", map[string]any{"execution_id": hid})
	rawait(t, cs, hid)
	// the second agent's change is in its own copy only
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "nightingale", "made.txt")); err != nil || string(b) != "written by the run\n" {
		t.Errorf("work/nightingale/made.txt: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "work", "main", "made.txt")); err == nil {
		t.Error("the first agent sees the second agent's file")
	}
	// and the first agent writes its own: the second does not see it either
	w1 := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid(s1), "prompt": "git first", "idempotency_key": "realdocker-share-0005"})
	if done := rawait(t, cs, w1["execution_id"].(string)); done["state"] != "completed" {
		t.Fatalf("the first agent's git run: %v", done)
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "main", "README.md")); err != nil || !strings.Contains(string(b), "changed by the run") {
		t.Errorf("work/main/README.md: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "nightingale", "README.md")); err != nil || strings.Contains(string(b), "changed by the run") {
		t.Errorf("the second agent's README follows the first's change: %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(project, "README.md")); string(b) != "the api project\n" {
		t.Errorf("the project's own clone changed: %q", b)
	}
}

// TestRealDockerTwoWorkspacesOfAProjectWithTwoAgentsEach is SPLIT-1 (task #2047, ADR-022 A2 slice 2, D128, D136): the 2+2 split. create_session{project, workspace} makes a second
// container of the project (`b`, the v2 id) next to `main`; two agents in each; all four write, each in its own copy, and no workspace sees another's files. A third name is refused at
// the project's number (2, set as the console sets it). This case runs in CI only (a daemon is needed).
func TestRealDockerTwoWorkspacesOfAProjectWithTwoAgentsEach(t *testing.T) {
	r, project, cs, id, wsDir := realProjectBridge(t)
	idB := namedWorkspaceIDForGen(realBridge, project, "b", 1)
	dirOf := map[workspace.ID]string{id: wsDir, idB: filepath.Join(r.state, string(idB))}
	type sess struct {
		ws    workspace.ID
		agent string
		sid   string
	}
	var all []sess
	for i, name := range []string{"main", "main", "b", "b"} {
		c := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "workspace": name, "idempotency_key": fmt.Sprintf("realdocker-split-%04d", i+1)})
		w, _ := c["workspace"].(map[string]any)
		wantID, wantAgent := id, []string{"main", "nightingale"}[i%2]
		if name == "b" {
			wantID = idB
		}
		if w == nil || w["name"] != name || w["id"] != string(wantID) || w["agent"] != wantAgent || w["directory"] != "/work/"+wantAgent || w["seeded"] != true {
			t.Fatalf("session %d: the workspace of the answer is %v, want %s agent %s of %s", i+1, c["workspace"], name, wantAgent, wantID)
		}
		all = append(all, sess{ws: wantID, agent: wantAgent, sid: c["session_id"].(string)})
	}
	if idB == id {
		t.Fatal("b has main's id")
	}
	// two containers of one project, each with the project's limits
	for _, w := range []workspace.ID{id, idB} {
		if out := dockerQuiet("ps", "-a", "--filter", "name="+docker.ContainerName(w), "--format", "{{.Names}}"); strings.TrimSpace(out) != docker.ContainerName(w) {
			t.Errorf("the container of %s: %q", w, out)
		}
		if b, _ := os.ReadFile(filepath.Join(dirOf[w], "layout")); strings.TrimSpace(string(b)) != "2" {
			t.Errorf("the layout of %s is %q", w, b)
		}
		if got := dockerQuiet("inspect", "-f", "{{.HostConfig.Memory}}", docker.ContainerName(w)); strings.TrimSpace(got) != "536870912" {
			t.Errorf("the memory of %s: %q", w, got)
		}
	}
	// all four write: each run writes made.txt in its own agent's copy
	for i, s := range all {
		x := rcall(t, cs, "send_prompt", map[string]any{"session_id": s.sid, "prompt": "write a file and run a command", "idempotency_key": fmt.Sprintf("realdocker-split-w%03d", i+1)})
		if done := rawait(t, cs, x["execution_id"].(string)); done["state"] != "completed" {
			t.Fatalf("the run of %s/%s: %v", s.ws, s.agent, done)
		}
		if b, err := os.ReadFile(filepath.Join(dirOf[s.ws], "work", s.agent, "made.txt")); err != nil || string(b) != "written by the run\n" {
			t.Errorf("%s work/%s/made.txt: %q %v", s.ws, s.agent, b, err)
		}
		for _, o := range all[i+1:] { // nobody after this one has written yet: its file is in no other copy
			if _, err := os.Stat(filepath.Join(dirOf[o.ws], "work", o.agent, "made.txt")); err == nil {
				t.Errorf("the write of %s/%s shows in %s/%s", s.ws, s.agent, o.ws, o.agent)
			}
		}
	}
	if b, _ := os.ReadFile(filepath.Join(project, "README.md")); string(b) != "the api project\n" {
		t.Errorf("the project's own clone changed: %q", b)
	}
	// a third name is over the project's number: refused with the number and where it is set, and no container is made
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "create_session", Arguments: map[string]any{"harness": "claudecode", "project": "api", "workspace": "c", "idempotency_key": "realdocker-split-0099"}})
	var said []string
	if res != nil {
		for _, c := range res.Content {
			if tc, ok := c.(*sdk.TextContent); ok {
				said = append(said, tc.Text)
			}
		}
	}
	if txt := strings.Join(said, " "); err != nil || res == nil || !res.IsError || !strings.Contains(txt, "workspace_names_full") || !strings.Contains(txt, "2 workspaces") {
		t.Errorf("a third name: %v %q", err, txt)
	}
	idC := namedWorkspaceIDForGen(realBridge, project, "c", 1)
	if out := dockerQuiet("ps", "-a", "--filter", "name="+docker.ContainerName(idC), "--format", "{{.Names}}"); strings.TrimSpace(out) != "" {
		t.Errorf("a refused name made a container: %q", out)
	}
}

// knownDefect runs a step that is known to fail today because of a defect only a real host shows. While it fails the test logs the defect and goes on; the day the step passes the test
// FAILS, so that the marker is removed and the step becomes an ordinary assertion.
func knownDefect(t *testing.T, what string, step func() bool) {
	t.Helper()
	if step() {
		t.Errorf("the known defect is fixed (%s): make this step an ordinary assertion", what)
		return
	}
	t.Logf("KNOWN DEFECT (not fixed by this test): %s", what)
}

// TestRealDockerGateFailsInCIWhenNoDaemonAnswers runs this very test binary with GITHUB_ACTIONS=true and a socket path that leads nowhere (no daemon of the machine is asked): the REAL-DOCKER
// tests must FAIL, and with the named escape they skip (review #1960 P2-1).
func TestRealDockerGateFailsInCIWhenNoDaemonAnswers(t *testing.T) {
	if realDockerRace || runtime.GOOS != "linux" {
		t.Skip("the gate is for the plain run on linux")
	}
	run := func(extra ...string) (string, error) {
		c := exec.Command(os.Args[0], "-test.run", "^TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt$", "-test.v")
		c.Env = append(os.Environ(), append([]string{"GITHUB_ACTIONS=true", "RUNNER_ENVIRONMENT=github-hosted", "CIRAK_REAL_DOCKER_SOCKET=" + filepath.Join(t.TempDir(), "none.sock")}, extra...)...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	out, err := run("CIRAK_REAL_DOCKER_OPTIONAL=")
	if err == nil || !strings.Contains(out, "--- FAIL: TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt") || !strings.Contains(out, "must not skip") {
		t.Errorf("with no daemon in CI the test did not fail (err=%v): %s", err, out)
	}
	out, err = run("CIRAK_REAL_DOCKER_OPTIONAL=1")
	if err != nil || !strings.Contains(out, "--- SKIP: TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt") {
		t.Errorf("with the named escape the test did not skip (err=%v): %s", err, out)
	}
}

// TestRealDockerRefusesARunnerThatIsNotGithubHosted is the guard for a worker's host (REAL-DOCKER-3): GITHUB_ACTIONS=true alone (a host that sets it by mistake, a self-hosted runner) is not
// enough to touch a Docker socket. Without RUNNER_ENVIRONMENT=github-hosted the REAL-DOCKER tests FAIL with a clear line before any socket is opened, whatever CIRAK_REAL_DOCKER_OPTIONAL says.
// The test points the socket at nothing and also proves that no connection was tried (the line says so).
func TestRealDockerRefusesARunnerThatIsNotGithubHosted(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	for _, env := range []string{"RUNNER_ENVIRONMENT=", "RUNNER_ENVIRONMENT=self-hosted"} {
		c := exec.Command(os.Args[0], "-test.run", "^TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt$", "-test.v")
		c.Env = append(os.Environ(), "GITHUB_ACTIONS=true", env, "CIRAK_REAL_DOCKER_OPTIONAL=1", "CIRAK_REAL_DOCKER_SOCKET="+filepath.Join(t.TempDir(), "none.sock"))
		out, err := c.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "--- FAIL: TestRealDockerOneRunOfTheWrapperAsTheRunnerMakesIt") || !strings.Contains(string(out), "not a GitHub-hosted runner") ||
			strings.Contains(string(out), "no Docker daemon answers") {
			t.Errorf("%s: the guard did not fail before the socket (err=%v): %s", env, err, out)
		}
	}
}

// copyTree copies a directory tree (files, directories and modes; the rig's parts have no links).
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(to, info.Mode().Perm())
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("copying the parts: %v", err)
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		t.Fatal(err)
	}
}

// WS-UPGRADE-REAL (task #2034, D140: slice 2 is not mergeable without it): a workspace survives an upgrade of Cirak's parts. The container is made under one parts directory (apps-rc22), the
// Bridge's provider is made again over a second, identical one (apps-rc23, as an upgrade does) and the workspace is started again: the old container is replaced by one made like a create,
// with the new parts, and what the person made is where it was: the uncommitted change in /work, a file in the cache, the session (a second prompt sees the first), and a run works.
func TestRealDockerAWorkspaceSurvivesAnUpgradeOfTheParts(t *testing.T) {
	r := newRealRigApps(t, "apps-rc22")
	oldApps := r.apps
	cloneRoot := filepath.Join(realDir(t), "clones")
	project := filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("the api project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "add", "-A")
	gitHere(t, project, "commit", "-q", "-m", "init")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned}}
	wire := func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
		rt.defaultTemplate = "go-worker"
		b := wsbind.New(cloneRoot, []string{"acme"}, reg, rt.Registry(), nil)
		git, _ := exec.LookPath("git")
		cfg := &projects.Config{CloneRoot: cloneRoot, RegistryDir: githome, CloneMaxBytes: 1 << 30}
		lc.setBindings(rt, b, 4, projectSeeder(rt, cfg, git, os.Getuid()))
		rt.Ensurer().useBindings(b, rt.defaultTemplate, 4, "chat", bindAuditLine)
		if harness.RootAdmission() {
			harness.SetWorkspaceRootCheck(boundWorkspaceCheck(policy, admitsBound(b)))
		}
	}
	cs := rehearsalBridgeWith(t, r, wire)
	id := workspaceIDFor(realBridge, project)
	wsDir := filepath.Join(r.state, string(id))
	name := docker.ContainerName(id)

	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-up-0001"})
	sid, _ := created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") {
		t.Fatalf("create_session = %v", created)
	}
	transcript := filepath.Join(wsDir, "claude", "projects", "-work-main", strings.TrimPrefix(sid, "claudecode:")+".jsonl") // a new project workspace is layout 2: the session runs in /work/main
	last := func() string {
		t.Helper()
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("the transcript: %v", err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return ls[len(ls)-1]
	}
	prompt := func(c *sdk.ClientSession, key, text string) {
		t.Helper()
		sent := rcall(t, c, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		if done := rawait(t, c, sent["execution_id"].(string)); done["state"] != "completed" {
			t.Fatalf("the execution of %q ended %v", text, done)
		}
	}
	prompt(cs, "realdocker-up-0002", "read src/main.go")
	if l := last(); !strings.Contains(l, "seen 1 earlier turn(s)") {
		t.Fatalf("the first run: %s", l)
	}
	// what the person made: an uncommitted change in /work and a file in the cache
	change := filepath.Join(wsDir, "work", "UNCOMMITTED.txt")
	if err := os.WriteFile(change, []byte("not committed\n"), 0o644); err != nil {
		t.Fatalf("the change in /work: %v", err)
	}
	cacheFile := filepath.Join(wsDir, "cache", "upgrade-canary")
	if err := os.WriteFile(cacheFile, []byte("cached\n"), 0o644); err != nil {
		t.Fatalf("the file in the cache: %v", err)
	}
	mounts := func() string {
		t.Helper()
		return dockerCLI(t, "", "inspect", "-f", `{{range .Mounts}}{{.Destination}}={{.Source}}{{"\n"}}{{end}}`, name)
	}
	if m := mounts(); !strings.Contains(m, "/opt/cirak="+oldApps+"\n") {
		t.Fatalf("the container is not made over %s:\n%s", oldApps, m)
	}
	ctx := context.Background()
	if err := r.p.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// review #2018 P3-3: the first run of this case was refused with workspace_ownership by a full PinDirs on a workspace that had lived; which of its checks refused was not read. It is read now and
	// written to the job's log (a closed word, never a path); an empty word means every check of PinDirs passes on the runner's real daemon and directories.
	if cuid, err := r.p.ContainerUID(ctx, id); err != nil {
		t.Logf("pin check of the lived workspace: no container uid: %v", err)
	} else {
		t.Logf("pin check of the lived workspace: %q (empty: every check passes)", docker.PinCheck(realFS{FS: docker.OSFS(), sock: r.sock}, r.state, id, realDaemonUID, uint32(os.Getuid()), cuid))
		if i, err := (realFS{FS: docker.OSFS(), sock: r.sock}).Lstat(filepath.Join(wsDir, "work")); err == nil { // entries and ids only, never a path
			t.Logf("work/: mode %v uid %d access %+v default %+v; expected access %+v default %+v", i.Mode, i.UID, i.Access, i.Default, docker.WorkACL(realDaemonUID, cuid), docker.WorkDefaultACL(uint32(os.Getuid()), cuid))
		}
	}

	// P1-1 of #2043 (task #2051): rc.22 made the container with Memory and no MemorySwap, which a daemon that accounts swap stores as 2 x Memory. Make this one look so (docker update on the
	// stopped container: the daemon stores the value as it does for a create), so that the re-make has the swap of rc.22 to undo besides the old parts folder: without the swap row of
	// madeByAnotherRelease the start below answers workspace_work_body.
	swapAccounted := strings.TrimSpace(dockerCLI(t, "", "info", "--format", "{{.SwapLimit}}")) == "true"
	if swapAccounted {
		mem := strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.Memory}}", name))
		var memN int64
		if _, err := fmt.Sscan(mem, &memN); err != nil || memN <= 0 {
			t.Fatalf("the memory of the container: %q %v", mem, err)
		}
		dockerCLI(t, "", "update", "--memory", mem, "--memory-swap", fmt.Sprint(2*memN), name)
		if got := strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.MemorySwap}}", name)); got != fmt.Sprint(2*memN) {
			t.Fatalf("the container does not carry the swap of rc.22: %s, want %d", got, 2*memN)
		}
	} else {
		t.Log("the daemon does not account swap: the swap of rc.22 is not part of this case")
	}

	// the upgrade: a second parts directory, the same tree; the Bridge's provider is made again over it
	newApps := filepath.Join(filepath.Dir(oldApps), "apps-rc23")
	copyTree(t, oldApps, newApps)
	r.rebuild(newApps)
	cs2 := rehearsalBridgeWith(t, r, wire)
	if err := r.p.Start(ctx, id); err != nil {
		t.Fatalf("Start over the new parts: %v", err)
	}

	// one container under the workspace's name, none under the transitional ones, the new parts
	if names := strings.Fields(dockerCLI(t, "", "ps", "-a", "--filter", "name=^"+name, "--format", "{{.Names}}")); len(names) != 1 || names[0] != name {
		t.Errorf("the harness containers of the workspace: %v", names)
	}
	m := mounts()
	if !strings.Contains(m, "/opt/cirak="+newApps+"\n") || strings.Contains(m, oldApps) {
		t.Errorf("the parts of the re-made container:\n%s", m)
	}
	if got := strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", `{{index .Config.Labels "`+docker.LabelBody+`"}}`, name)); got != "3" {
		t.Errorf("the body label of the re-made container: %q", got)
	}
	if swapAccounted { // the re-made container has the swap of a create: the memory itself
		mem := strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.Memory}}", name))
		if got := strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.MemorySwap}}", name)); got != mem {
			t.Errorf("the swap of the re-made container: %s, want its memory %s", got, mem)
		}
	}
	if b, err := os.ReadFile(change); err != nil || string(b) != "not committed\n" {
		t.Errorf("the uncommitted change in /work: %q %v", b, err)
	}
	if b, err := os.ReadFile(cacheFile); err != nil || string(b) != "cached\n" {
		t.Errorf("the file in the cache: %q %v", b, err)
	}
	// the session: a second prompt sees the first, and a run works in the re-made container
	prompt(cs2, "realdocker-up-0003", "read src/main.go")
	if l := last(); !strings.Contains(l, "seen 2 earlier turn(s)") || !strings.Contains(l, "file says: package main") {
		t.Errorf("the run after the upgrade does not see the earlier turns: %s", l)
	}
}

// task #2044 (D140): the re-make keeps layout 2. Two agents in one container, an upgrade of the parts (the Bridge made again over a second, identical parts directory, the workspace started
// again: the old container is replaced by one made like a create), and a second prompt to each session: both see their earlier turn, in their own directory, and what each wrote is where it was.
func TestRealDockerTwoAgentsSurviveAnUpgradeOfTheParts(t *testing.T) {
	r, _, cs, id, wsDir, wire := realProjectBridgeApps(t, "apps-rc22")
	oldApps := r.apps
	name := docker.ContainerName(id)
	s1 := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-agup-0001"})
	s2 := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-agup-0002"})
	sids := map[string]string{"main": s1["session_id"].(string), "nightingale": s2["session_id"].(string)}
	for ag, sid := range sids {
		if !strings.HasPrefix(sid, "claudecode:") {
			t.Fatalf("session of %s: %v", ag, sid)
		}
	}
	last := func(ag string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(wsDir, "claude", "projects", "-work-"+ag, strings.TrimPrefix(sids[ag], "claudecode:")+".jsonl"))
		if err != nil {
			t.Fatalf("the transcript of %s: %v", ag, err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return ls[len(ls)-1]
	}
	prompt := func(c *sdk.ClientSession, ag, key string) {
		t.Helper()
		sent := rcall(t, c, "send_prompt", map[string]any{"session_id": sids[ag], "prompt": "read src/main.go", "idempotency_key": key})
		if done := rawait(t, c, sent["execution_id"].(string)); done["state"] != "completed" {
			t.Fatalf("the execution of %s ended %v", ag, done)
		}
	}
	for i, ag := range []string{"main", "nightingale"} {
		prompt(cs, ag, "realdocker-agup-01"+string(rune('0'+i)))
		if l := last(ag); !strings.Contains(l, "seen 1 earlier turn(s) in /work/"+ag) {
			t.Fatalf("the first run of %s: %s", ag, l)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "work", ag, "UNCOMMITTED-"+ag+".txt"), []byte("mine\n"), 0o644); err != nil {
			t.Fatalf("the change of %s: %v", ag, err)
		}
	}
	ctx := context.Background()
	if err := r.p.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	newApps := filepath.Join(filepath.Dir(oldApps), "apps-rc23")
	copyTree(t, oldApps, newApps)
	r.rebuild(newApps)
	cs2 := rehearsalBridgeWith(t, r, wire)
	if err := r.p.Start(ctx, id); err != nil {
		t.Fatalf("Start over the new parts: %v", err)
	}
	if names := strings.Fields(dockerCLI(t, "", "ps", "-a", "--filter", "name=^"+name, "--format", "{{.Names}}")); len(names) != 1 || names[0] != name {
		t.Errorf("the harness containers of the workspace: %v", names)
	}
	if m := dockerCLI(t, "", "inspect", "-f", `{{range .Mounts}}{{.Destination}}={{.Source}}{{"\n"}}{{end}}`, name); !strings.Contains(m, "/opt/cirak="+newApps+"\n") || strings.Contains(m, oldApps) {
		t.Errorf("the parts of the re-made container:\n%s", m)
	}
	// layout 2 is still there: the file, the two agents, their branches, what each wrote
	if b, _ := os.ReadFile(filepath.Join(wsDir, "layout")); strings.TrimSpace(string(b)) != "2" {
		t.Errorf("the layout file after the re-make: %q", b)
	}
	for _, ag := range []string{"main", "nightingale"} {
		if b, err := os.ReadFile(filepath.Join(wsDir, "work", ag, ".git", "HEAD")); err != nil || strings.TrimSpace(string(b)) != "ref: refs/heads/cirak/"+ag {
			t.Errorf("the HEAD of %s after the re-make: %q %v", ag, b, err)
		}
		if b, err := os.ReadFile(filepath.Join(wsDir, "work", ag, "UNCOMMITTED-"+ag+".txt")); err != nil || string(b) != "mine\n" {
			t.Errorf("the change of %s after the re-make: %q %v", ag, b, err)
		}
	}
	// a second prompt to each: it sees its first turn, in its own directory, in the re-made container
	for i, ag := range []string{"main", "nightingale"} {
		prompt(cs2, ag, "realdocker-agup-02"+string(rune('0'+i)))
		if l := last(ag); !strings.Contains(l, "seen 2 earlier turn(s) in /work/"+ag) || !strings.Contains(l, "file says: package main") {
			t.Errorf("the second run of %s after the upgrade: %s", ag, l)
		}
	}
}

// FIX-2057 (task #2060): in a layout 2 workspace the installer is asked about the agent's own directory. The clone names Node 99.99.99 for the first agent; before the second agent is copied it
// names Node 98.98.98. Each answer says the version of ITS OWN agent's version file (no vendor lists either, or none is reachable from the workspace: a closed problem sentence either way),
// so the step ran in /work/<agent>, not in /work (where there is no version file at all). The vendor itself is not stood in for here (the wrapper takes the vendors' own addresses); the proof
// is the sentence with the agent's own version, from a real wrapper in a real container.
func TestRealDockerTheInstallerReadsTheVersionFileOfTheAgentsOwnDirectory(t *testing.T) {
	_, project, cs, _, _ := realProjectBridge(t)
	setVersion := func(v string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, ".nvmrc"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitHere(t, project, "add", "-A")
		gitHere(t, project, "commit", "-q", "-m", "node "+v)
	}
	sentence := func(c map[string]any) string {
		t.Helper()
		w, _ := c["workspace"].(map[string]any)
		ps, _ := w["tool_problems"].([]any)
		if len(ps) != 1 {
			t.Fatalf("tool_problems of %v: %v", c["workspace"], ps)
		}
		s, _ := ps[0].(string)
		return s
	}
	setVersion("99.99.99")
	s1 := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-tools-0001"})
	if s := sentence(s1); !strings.HasPrefix(s, "Node 99.99.99 was not installed: ") {
		t.Errorf("the first agent: %q", s)
	}
	setVersion("98.98.98")
	s2 := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-tools-0002"}) // a new agent in the running workspace
	if s := sentence(s2); !strings.HasPrefix(s, "Node 98.98.98 was not installed: ") {
		t.Errorf("the second agent: %q", s)
	}
}

// WALK-23 (task #2087): the whole way of rc.23 in one case, as the maintainer goes through it, through the Bridge's own paths (create_session, send_prompt, the console's projects socket).
//  1. a project workspace as rc.22 made it (layout 1: /work is the repository, no layout file; the old parts directory; the swap value of rc.22; no limits in its record) with a session and an
//     uncommitted change; the new Bridge starts, the workspace is re-made at its next start, the session goes on, the change is there;
//  2. in that layout 1 workspace another agent name is refused in plain words;
//  3. the number of workspaces of the project is set to 2 through the projects socket (the body the form sends, projects.EncodeLimits); a second workspace is made from Chat with two agents,
//     both run at once and both write;
//  4. the memory of the project is raised in place through the same socket while the workspaces run; the daemon and the record agree; a run after it works;
//  5. the Bridge is restarted: both workspaces and all sessions are still there and go on.
func TestRealDockerTheWholeWayOfRc23(t *testing.T) {
	r := newRealRigApps(t, "apps-rc22")
	oldApps := r.apps
	ctx := context.Background()
	cloneRoot := filepath.Join(realDir(t), "clones")
	project := filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("the api project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "add", "-A")
	gitHere(t, project, "commit", "-q", "-m", "init")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	// the project registry is the real one (the file the console's socket writes), not a map: the form's POST changes what the Bridge reads at its next create and run
	pcfg := &projects.Config{RemoteAllow: []string{"acme"}, CloneRoot: cloneRoot, RegistryDir: githome, DefaultHarnesses: []string{projects.HarnessClaude}, MaxProjects: 4, CloneMaxBytes: 1 << 30, OnboardPerHour: 10}
	preg, err := projects.Open(pcfg, map[string]bool{projects.HarnessClaude: true}, true)
	if err != nil {
		t.Fatalf("the project registry: %v", err)
	}
	t.Cleanup(preg.Close)
	if _, err := preg.Add("api", "acme/api", []string{projects.HarnessClaude}, false); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := preg.SetState("api", projects.StateRegistered, projects.StateCloned); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	pw := &projectsWiring{cfg: pcfg, reg: preg}
	sockPath := filepath.Join(sockDir(t), "projects.sock")
	var psock *projectsSocket
	t.Cleanup(func() { psock.Close() })
	wire := func(rc22 bool) func(*lifecycleWiring, *workspaceRuntime, *claudewire.Harness, *security.Policy) {
		return func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
			rt.defaultTemplate = "go-worker"
			rt.templates = r.templates
			rt.hostMemoryMiB = 8192
			wireProjectBindings(lc, rt, pw, harness, policy) // the production wiring of a project's workspaces and of the console's limits
			if rc22 {
				rt.Ensurer().seeder.layout2 = false // the seeder of rc.22: no sharing, /work is the repository
			}
			psock.Close()
			s, err := openProjectsSocketWith(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": sockPath}), pw, false, projectLimitsCheck(rt), limitsApplier(rt))
			if err != nil || s == nil {
				t.Fatalf("the projects socket: %v %v", s, err)
			}
			psock = s
		}
	}
	// the console's POST: the body the form sends (the six fields, projects.EncodeLimits), over the socket
	post := func(l projects.Limits) (int, string) {
		t.Helper()
		c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		}}, Timeout: 60 * time.Second}
		req, _ := http.NewRequest(http.MethodPost, "http://projects.invalid/projects/api/limits", bytes.NewReader(projects.EncodeLimits(l)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Cirak-Operator", "nevzatcirak")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("the limits POST: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	// a call that may be refused: the plain words of the refusal, not a failure of the test
	try := func(c *sdk.ClientSession, tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		res, err := c.CallTool(cctx, &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return nil, err.Error()
		}
		if res.IsError {
			var txt []string
			for _, ct := range res.Content {
				if tc, ok := ct.(*sdk.TextContent); ok {
					txt = append(txt, tc.Text)
				}
			}
			return nil, strings.Join(txt, " ")
		}
		var m map[string]any
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &m)
		return m, ""
	}
	seenRe := regexp.MustCompile(`seen (\d+) earlier turn`)
	lastSeen := func(transcript string) int { // the number the run says it has seen: the transcript's last line
		t.Helper()
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("the transcript %s: %v", transcript, err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		m := seenRe.FindStringSubmatch(ls[len(ls)-1])
		if m == nil {
			t.Fatalf("the last line of %s says no number of turns: %s", transcript, ls[len(ls)-1])
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	runIn := func(c *sdk.ClientSession, sid, key, text string) {
		t.Helper()
		sent := rcall(t, c, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		if done := rawait(t, c, sent["execution_id"].(string)); done["state"] != "completed" {
			t.Fatalf("the run %q (%s) ended %v", text, key, done)
		}
	}
	memOf := func(name string) string {
		return strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.Memory}}", name))
	}

	// ---- step 1: a workspace as rc.22 made it
	cs := rehearsalBridgeWith(t, r, wire(true))
	id := workspaceIDFor(realBridge, project)
	wsDir := filepath.Join(r.state, string(id))
	name := docker.ContainerName(id)
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-walk-0001"})
	sid, _ := created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") {
		t.Fatalf("create_session = %v", created)
	}
	t.Logf("step 1: the answer of the rc.22 style create_session: %v", created["workspace"])
	if _, err := os.Stat(filepath.Join(wsDir, "layout")); err == nil {
		t.Fatal("the workspace of the rc.22 style Bridge has a layout file: it is not layout 1")
	}
	if _, err := os.Stat(filepath.Join(wsDir, "work", ".git")); err != nil {
		t.Fatalf("/work is not the repository itself in the rc.22 style workspace: %v", err)
	}
	transcript1 := filepath.Join(wsDir, "claude", "projects", "-work", strings.TrimPrefix(sid, "claudecode:")+".jsonl")
	runIn(cs, sid, "realdocker-walk-0002", "read src/main.go")
	if n := lastSeen(transcript1); n != 1 {
		t.Fatalf("the first run saw %d turns, want 1", n)
	}
	change := filepath.Join(wsDir, "work", "UNCOMMITTED.txt")
	if err := os.WriteFile(change, []byte("not committed\n"), 0o644); err != nil {
		t.Fatalf("the change in /work: %v", err)
	}
	if err := r.p.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// what rc.22 left: the swap value (2 x memory, as a daemon that accounts swap stores a create without one) and a record with no limits
	if strings.TrimSpace(dockerCLI(t, "", "info", "--format", "{{.SwapLimit}}")) == "true" {
		mem := memOf(name)
		var memN int64
		if _, err := fmt.Sscan(mem, &memN); err != nil || memN <= 0 {
			t.Fatalf("the memory of the container: %q %v", mem, err)
		}
		dockerCLI(t, "", "update", "--memory", mem, "--memory-swap", fmt.Sprint(2*memN), name)
	}
	r.store.mu.Lock()
	rec := r.store.recs[id]
	t.Logf("step 1: the record the new code made: limits %+v", rec.Limits)
	rec.Limits = workspace.Limits{}
	r.store.recs[id] = rec
	r.store.mu.Unlock()
	// the new Bridge: a second parts directory, the same tree; the provider made again over it
	newApps := filepath.Join(filepath.Dir(oldApps), "apps-rc23")
	copyTree(t, oldApps, newApps)
	r.rebuild(newApps)
	cs2 := rehearsalBridgeWith(t, r, wire(false))
	if err := r.p.Start(ctx, id); err != nil {
		t.Fatalf("step 1: Start over the new parts: %v", err)
	}
	if m := dockerCLI(t, "", "inspect", "-f", `{{range .Mounts}}{{.Destination}}={{.Source}}{{"\n"}}{{end}}`, name); !strings.Contains(m, "/opt/cirak="+newApps+"\n") || strings.Contains(m, oldApps) {
		t.Errorf("step 1: the re-made container is not over the new parts:\n%s", m)
	}
	if b, err := os.ReadFile(change); err != nil || string(b) != "not committed\n" {
		t.Errorf("step 1: the uncommitted change: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "layout")); err == nil {
		t.Error("step 1: the re-make gave the layout 1 workspace a layout file")
	}
	runIn(cs2, sid, "realdocker-walk-0003", "read src/main.go")
	if n := lastSeen(transcript1); n != 2 {
		t.Errorf("step 1: the run after the re-make saw %d turns, want 2 (the session goes on)", n)
	}

	// ---- step 2: another agent name in that workspace is refused in plain words
	_, said := try(cs2, "create_session", map[string]any{"harness": "claudecode", "project": "api", "agent": "second", "idempotency_key": "realdocker-walk-0004"})
	t.Logf("step 2: the refusal of another agent in a layout 1 workspace: %q", said)
	if said == "" || !strings.Contains(said, "workspace_agent_layout") {
		t.Errorf("step 2: another agent name in a layout 1 workspace: %q, want a refusal with workspace_agent_layout", said)
	}
	for _, w := range []string{"made before", "the one agent main", "without an agent name", "second workspace"} { // plain words: why, and the ways on (WALK-23)
		if !strings.Contains(said, w) {
			t.Errorf("step 2: the refusal lacks %q: %q", w, said)
		}
	}
	if strings.Contains(said, "/work") && strings.Contains(said, string(id)) || strings.Contains(said, r.state) {
		t.Errorf("step 2: the refusal tells a path or the state directory: %q", said)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "work", "second")); err == nil {
		t.Error("step 2: a refused agent got a directory")
	}

	// ---- step 3: two workspaces, two agents in the second
	idB := namedWorkspaceIDForGen(realBridge, project, "b", 1)
	if _, said := try(cs2, "create_session", map[string]any{"harness": "claudecode", "project": "api", "workspace": "b", "idempotency_key": "realdocker-walk-0005"}); !strings.Contains(said, "workspace_names_full") {
		t.Errorf("step 3: a second workspace before the number is raised: %q, want workspace_names_full", said)
	}
	if code, body := post(projects.Limits{MaxWorkspaces: 2}); code != http.StatusOK {
		t.Fatalf("step 3: the number of workspaces POST: %d %s", code, body)
	} else {
		t.Logf("step 3: the answer of the console to the number of workspaces: %s", body)
	}
	var bSess []string
	for i, agent := range []string{"main", "nightingale"} {
		c := rcall(t, cs2, "create_session", map[string]any{"harness": "claudecode", "project": "api", "workspace": "b", "idempotency_key": fmt.Sprintf("realdocker-walk-001%d", i)})
		w, _ := c["workspace"].(map[string]any)
		if w == nil || w["name"] != "b" || w["id"] != string(idB) || w["agent"] != agent || w["directory"] != "/work/"+agent {
			t.Fatalf("step 3: session %d of b: the workspace of the answer is %v, want b agent %s", i+1, c["workspace"], agent)
		}
		bSess = append(bSess, c["session_id"].(string))
	}
	dirB := filepath.Join(r.state, string(idB))
	// both run at once: both hang, both are running together, both are interrupted
	var hung []string
	for i, s := range bSess {
		h := rcall(t, cs2, "send_prompt", map[string]any{"session_id": s, "prompt": "hang", "idempotency_key": fmt.Sprintf("realdocker-walk-002%d", i)})
		hung = append(hung, h["execution_id"].(string))
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if rcall(t, cs2, "get_execution_status", map[string]any{"execution_id": hung[0]})["state"] == "running" && rcall(t, cs2, "get_execution_status", map[string]any{"execution_id": hung[1]})["state"] == "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for i, h := range hung {
		if st := rcall(t, cs2, "get_execution_status", map[string]any{"execution_id": h})["state"]; st != "running" {
			t.Errorf("step 3: the run %d of workspace b is %v, want both running at once", i+1, st)
		}
	}
	if n := r.p.RunsOf(idB); n != 2 {
		t.Errorf("step 3: the provider counts %d runs in workspace b, want 2", n)
	}
	for _, h := range hung {
		rcall(t, cs2, "interrupt_execution", map[string]any{"execution_id": h})
		rawait(t, cs2, h)
	}
	for i, s := range bSess {
		runIn(cs2, s, fmt.Sprintf("realdocker-walk-003%d", i), "write a file and run a command")
	}
	for _, ag := range []string{"main", "nightingale"} {
		if b, err := os.ReadFile(filepath.Join(dirB, "work", ag, "made.txt")); err != nil || string(b) != "written by the run\n" {
			t.Errorf("step 3: b work/%s/made.txt: %q %v", ag, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(wsDir, "work", "made.txt")); err == nil {
		t.Error("step 3: a write in b shows in the first workspace")
	}

	// ---- step 4: the memory of the project is raised in place while both run
	const raised = 768
	for _, n := range []string{name, docker.ContainerName(idB)} {
		if got := memOf(n); got != fmt.Sprint(512<<20) {
			t.Errorf("step 4: the memory of %s before the raise: %s", n, got)
		}
	}
	code, body := post(projects.Limits{MemoryMiB: raised, MaxWorkspaces: 2})
	t.Logf("step 4: the answer of the console to the raise: %d %s", code, body)
	if code != http.StatusOK {
		t.Fatalf("step 4: the memory POST: %d %s", code, body)
	}
	for _, w := range []workspace.ID{id, idB} {
		n := docker.ContainerName(w)
		if got := memOf(n); got != fmt.Sprint(int64(raised)<<20) {
			t.Errorf("step 4: the daemon's memory of %s after the raise: %s, want %d", w, got, int64(raised)<<20)
		}
		if sw := strings.TrimSpace(dockerCLI(t, "", "inspect", "-f", "{{.HostConfig.MemorySwap}}", n)); sw != memOf(n) {
			t.Logf("step 4: the swap of %s is %s with the memory %s", n, sw, memOf(n))
		}
		r.store.mu.Lock()
		got := r.store.recs[w].Limits.MemoryMiB
		r.store.mu.Unlock()
		if got != raised {
			t.Errorf("step 4: the record of %s says %d MiB, the daemon %s", w, got, memOf(n))
		}
	}
	runIn(cs2, sid, "realdocker-walk-0040", "read src/main.go")
	if n := lastSeen(transcript1); n != 3 {
		t.Errorf("step 4: the run after the raise saw %d turns, want 3", n)
	}
	runIn(cs2, bSess[0], "realdocker-walk-0041", "read src/main.go")

	// ---- step 5: the Bridge is restarted
	seenB := []int{lastSeen(filepath.Join(dirB, "claude", "projects", "-work-main", strings.TrimPrefix(bSess[0], "claudecode:")+".jsonl")),
		lastSeen(filepath.Join(dirB, "claude", "projects", "-work-nightingale", strings.TrimPrefix(bSess[1], "claudecode:")+".jsonl"))}
	r.rebuild(r.apps)
	cs3 := rehearsalBridgeWith(t, r, wire(false))
	for _, w := range []workspace.ID{id, idB} {
		if out := strings.Fields(dockerQuiet("ps", "-a", "--filter", "name=^"+docker.ContainerName(w), "--format", "{{.Names}}")); len(out) != 1 {
			t.Errorf("step 5: the containers of %s after the restart: %v", w, out)
		}
	}
	runIn(cs3, sid, "realdocker-walk-0050", "read src/main.go")
	if n := lastSeen(transcript1); n != 4 {
		t.Errorf("step 5: the first workspace's session saw %d turns after the restart, want 4", n)
	}
	for i, s := range bSess {
		runIn(cs3, s, fmt.Sprintf("realdocker-walk-006%d", i), "read src/main.go")
	}
	after := []int{lastSeen(filepath.Join(dirB, "claude", "projects", "-work-main", strings.TrimPrefix(bSess[0], "claudecode:")+".jsonl")),
		lastSeen(filepath.Join(dirB, "claude", "projects", "-work-nightingale", strings.TrimPrefix(bSess[1], "claudecode:")+".jsonl"))}
	for i := range after {
		if after[i] <= seenB[i] {
			t.Errorf("step 5: session %d of b saw %d turns after the restart, %d before: the session did not go on", i+1, after[i], seenB[i])
		}
	}
	if b, err := os.ReadFile(change); err != nil || string(b) != "not committed\n" {
		t.Errorf("step 5: the uncommitted change after the restart: %q %v", b, err)
	}
	for _, ag := range []string{"main", "nightingale"} {
		if b, err := os.ReadFile(filepath.Join(dirB, "work", ag, "made.txt")); err != nil || string(b) != "written by the run\n" {
			t.Errorf("step 5: b work/%s/made.txt after the restart: %q %v", ag, b, err)
		}
	}
	_ = created
}
