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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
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
//   - the Bridge's own process is the test binary.
const (
	realBridge    = "bridge-realdocker"
	realDaemonUID = 1005  // the daemon user the provider is told (the runner's socket is root's: see above)
	realCtrUID    = 70000 // the numeric user of the test image; the identity map gives the same host uid
	realLabel     = "cirak.bridge=" + realBridge
)

// realDockerSocket is the runner's daemon socket, or "" with the reason the test is skipped.
func realDockerSocket(t *testing.T) string {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("REAL-DOCKER: skipped: it runs only in GitHub Actions (GITHUB_ACTIONS=true); this machine's Docker daemon is never used")
	}
	if realDockerRace {
		t.Skip("REAL-DOCKER: skipped under -race: the same path runs in the plain test run")
	}
	const sock = "/var/run/docker.sock"
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", sock)
	}}, Timeout: 5 * time.Second}
	resp, err := c.Get("http://docker/_ping")
	if err != nil {
		t.Skipf("REAL-DOCKER: skipped: no Docker daemon answers at %s (%v)", sock, err)
	}
	_ = resp.Body.Close()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("REAL-DOCKER: skipped: no docker command to prepare the test image")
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

// goStatic builds one program of this tree as a static binary (the parts volume and the images need static programs).
func goStatic(t *testing.T, out, pkg string) {
	t.Helper()
	c := exec.Command("go", "build", "-trimpath", "-o", out, pkg)
	c.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if o, err := c.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, o)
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
func newRealRig(t *testing.T) *e2eRig {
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
	r := &e2eRig{state: filepath.Join(base, "state"), root: filepath.Join(base, "srv", "go"), apps: filepath.Join(base, "apps"), store: &keepStore{recs: map[workspace.ID]workspace.Record{}},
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
	rootlessProxy(t, upstream, sock)

	tree := os.DirFS(r.apps)
	pin, err := docker.VolumeDigest(tree)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"` + wsImg + `","harnesses":["claudecode"],"limits":{"cpus":1,"memory_mib":512,"pids":256,"disk_gib":1},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"},"rights":"work"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	fsx := realFS{FS: docker.OSFS(), sock: sock}
	if err := fsx.SetACL(r.state, false, docker.TraverseACL(realDaemonUID)); err != nil {
		t.Fatalf("the state directory cannot hold an access list on this runner: %v", err)
	}
	r.p, err = docker.New(docker.Config{UIDMap: realUIDMap, Socket: sock, BridgeID: realBridge, StateDir: r.state, BridgeUID: uint32(os.Getuid()),
		Templates: ts, Registry: workspace.NewRegistry(r.store), MaxWorkspaces: 4, FS: fsx,
		Peer: func(net.Conn) (uint32, error) { return realDaemonUID, nil }, CheckRoot: func(context.Context, string) error { return nil },
		AppsDir: r.apps, AppsFS: func(string) fs.FS { return tree }, ClaudeRunMax: 60 * time.Second,
		Egress:          &docker.EgressConfig{ProxyImage: pxImg},
		ReapFromOutside: true, // as production builds it: the daemon's own process list is the witness of a run's end
	})
	if err != nil {
		t.Fatalf("the provider over the runner's daemon: %v", err)
	}
	r.ens = newWorkspaceEnsurer(r.p, realBridge, r.state, r.templated())
	r.ens.useACL(uint32(os.Getuid()), r.p.ContainerUID)
	r.router = newWorkspaceRouter(r.state, r.host, r.p.ClaudeSpawner)
	t.Cleanup(func() { realDiagnose(t, r) })
	return r
}

// realDiagnose prints what a person would look at when the test failed: the Bridge's containers, their logs, and the workspace directory as the files really are (owner, mode, list).
// It runs only on failure and prints nothing that is a secret (there is none in this test).
func realDiagnose(t *testing.T, r *e2eRig) {
	if !t.Failed() {
		return
	}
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
	transcript := filepath.Join(r.state, string(r.id()), "claude", "projects", "-work-proj", strings.TrimPrefix(sid, "claudecode:")+".jsonl")
	b, err := os.ReadFile(transcript)
	if err != nil || !strings.Contains(string(b), "seen 1 earlier turn(s) in /work/proj") {
		t.Fatalf("the second prompt did not continue the session: %v %s", err, b)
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
}
