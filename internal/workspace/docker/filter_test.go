package docker

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// DOCKER-1 / DF-1 (task #2418): what the production filter does that the proof of the record could not show: the exec upgrade passed both ways, the bounded body, the second look at a
// container's bind sources at START, and the socket the filter listens on.

const (
	filterTestWs   = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	filterTestExec = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// rawFilterCall sends a raw HTTP request to the filter's socket and returns the status line's code and the reader after the headers.
func rawFilterCall(t *testing.T, sock, req string) (int, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: "POST"})
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, c, br
}

// an upgrading stand-in for the daemon: POST /exec/{id}/start answers 101 and then echoes every byte it is sent.
func upgradingUpstream(t *testing.T) (string, func() int) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "up.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	starts := 0
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/start") || r.Header.Get("Upgrade") != "tcp" {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body) // the daemon reads the request's own body before it upgrades
		mu.Lock()
		starts++
		mu.Unlock()
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_, _ = io.Copy(conn, brw)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock, func() int { mu.Lock(); defer mu.Unlock(); return starts }
}

func startFilter(t *testing.T, f *Filter, upstream string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "filter.sock")
	serveProofFilter(t, sock, upstream, f)
	return sock
}

func execStartReq(id, body string) string {
	return "POST /" + APIVersion + "/exec/" + id + "/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n" +
		fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

// The exec stream is a raw connection after a 101: the filter passes what is written both ways, and admits only the provider's own body.
func TestTheExecUpgradePassesThroughTheFilterBothWays(t *testing.T) {
	up, starts := upgradingUpstream(t)
	sock := startFilter(t, NewFilter(state, "", ""), up)
	code, c, br := rawFilterCall(t, sock, execStartReq(filterTestExec, `{"Detach":false,"Tty":false}`))
	defer c.Close()
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("the exec start answered %d, want 101", code)
	}
	if _, err := io.WriteString(c, "ping\n"); err != nil {
		t.Fatal(err)
	}
	line, err := br.ReadString('\n')
	if err != nil || line != "ping\n" {
		t.Fatalf("the stream did not come back through the filter: %q %v", line, err)
	}
	if starts() != 1 {
		t.Errorf("the daemon saw %d starts", starts())
	}
}

func TestAnExecStartThatIsNotTheProvidersIsRefusedAndNeverReachesTheDaemon(t *testing.T) {
	up, starts := upgradingUpstream(t)
	f := NewFilter(state, "", "")
	sock := startFilter(t, f, up)
	for _, body := range []string{`{"Detach":true,"Tty":false}`, `{"Detach":false,"Tty":false,"ConsoleSize":[1,1]}`, `{"Detach":false}x`, ``} {
		code, c, _ := rawFilterCall(t, sock, execStartReq(filterTestExec, body))
		c.Close()
		if code != http.StatusForbidden {
			t.Errorf("exec start with body %q answered %d, want 403", body, code)
		}
	}
	if starts() != 0 {
		t.Errorf("a refused exec start reached the daemon %d times", starts())
	}
	for _, r := range f.rules {
		if r != "exec-start-body" {
			t.Errorf("refused by %q, want exec-start-body", r)
		}
	}
}

// A body above the bound is refused before it is looked at, and the daemon never sees it.
func TestABodyAboveTheBoundIsRefusedByTheFilter(t *testing.T) {
	up, n := countingUpstream(t)
	f := NewFilter(state, "", "")
	sock := startFilter(t, f, up)
	big := `{"Image":"` + strings.Repeat("a", filterBodyMax+10) + `"}`
	if code := proofCall(t, sock, "POST", "/v1.52/containers/create?name=cirak-ws-"+filterTestWs, big); code != http.StatusForbidden {
		t.Fatalf("answered %d", code)
	}
	if *n != 0 || len(f.rules) != 1 || f.rules[0] != "body-size" {
		t.Errorf("the daemon saw %d calls; rules %v", *n, f.rules)
	}
}

// the start of a container: the daemon resolves a bind source then, so the filter reads the container's own mounts and looks at the files again.
// startRig is a stand-in daemon that answers the container's inspect with `mounts` (status `inspect`) and counts the starts it is sent.
func startRig(t *testing.T, stateDir, root, mounts string, inspect int) (string, *int, *Filter) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "up.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	starts := 0
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/json"):
			w.WriteHeader(inspect)
			_, _ = io.WriteString(w, `{"Mounts":`+mounts+`}`)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/start"):
			mu.Lock()
			starts++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "no", http.StatusBadRequest)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock, &starts, NewFilter(stateDir, "", root)
}

func bindMount(src string) string {
	return `[{"Type":"bind","Source":"` + src + `","Destination":"/work"}]`
}

func startPath() string { return "/v1.52/containers/cirak-ws-" + filterTestWs + "/start" }

func TestAContainerWhoseBindSourceBecameASymlinkIsNotStarted(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "ws", "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	up, starts, f := startRig(t, root, root, bindMount(dir), 200)
	fsock := startFilter(t, f, up)
	if code := proofCall(t, fsock, "POST", startPath(), ""); code != http.StatusNoContent {
		t.Fatalf("a start with a plain tree answered %d", code)
	}
	// the tree Cirak writes is changed after the create: the directory becomes a link to somewhere else
	if err := os.RemoveAll(filepath.Join(root, "ws")); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(root, "ws")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := proofCall(t, fsock, "POST", startPath(), ""); code != http.StatusForbidden {
		t.Fatalf("a start through a symlink answered %d, want 403", code)
	}
	if *starts != 1 {
		t.Errorf("the daemon saw %d starts, want 1 (the plain one)", *starts)
	}
	if n := len(f.rules); n != 1 || f.rules[0] != "start-link" {
		t.Errorf("rules %v, want [start-link]", f.rules)
	}
}

// Each of the other ways a start is refused is the only thing that refuses it: a plain directory inside the tree root but outside the state directory, a mount that is not a bind, and a
// container the daemon cannot show.
func TestAStartIsRefusedForAMountOutsideTheStateAMountThatIsNotABindAndAContainerTheDaemonCannotShow(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	outside := filepath.Join(root, "other", "work")
	for _, d := range []string{filepath.Join(state, "ws", "work"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		mounts  string
		inspect int
	}{
		"outside the state directory": {bindMount(outside), 200},
		"not a bind":                  {`[{"Type":"volume","Source":"` + filepath.Join(state, "ws", "work") + `","Destination":"/work"}]`, 200},
		"the daemon cannot show it":   {bindMount(filepath.Join(state, "ws", "work")), 404},
	} {
		up, starts, f := startRig(t, state, root, c.mounts, c.inspect)
		fsock := startFilter(t, f, up)
		if code := proofCall(t, fsock, "POST", startPath(), ""); code != http.StatusForbidden {
			t.Errorf("%s: answered %d, want 403", name, code)
		}
		if *starts != 0 {
			t.Errorf("%s: the daemon saw %d starts", name, *starts)
		}
	}
	// and the same tree with a plain bind inside the state directory starts
	up, starts, f := startRig(t, state, root, bindMount(filepath.Join(state, "ws", "work")), 200)
	if code := proofCall(t, startFilter(t, f, up), "POST", startPath(), ""); code != http.StatusNoContent || *starts != 1 {
		t.Errorf("a plain bind inside the state directory: %d, starts %d", code, *starts)
	}
}

// The socket the filter listens on is the filter's own user's alone, and two equal sockets are refused (the filter would forward to itself).
func TestTheFilterSocketIsPrivateAndTheTwoSocketsDiffer(t *testing.T) {
	dir := t.TempDir()
	up, _ := countingUpstream(t)
	listen := filepath.Join(dir, "f.sock")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeFilter(ctx, listen, up, NewFilter(state, "", "")) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(listen); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the filter's socket never appeared")
		}
		time.Sleep(5 * time.Millisecond)
	}
	fi, err := os.Stat(listen)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("the filter's socket is %v, want 0600", fi.Mode().Perm())
	}
	if code := proofCall(t, listen, "GET", "/v1.52/containers/json", ""); code != http.StatusOK {
		t.Errorf("a plain list answered %d", code)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve ended with %v", err)
	}
	if err := ServeFilter(context.Background(), up, up, NewFilter(state, "", "")); err == nil {
		t.Error("the same socket twice was accepted")
	}
	if err := ServeFilter(context.Background(), "", up, NewFilter(state, "", "")); err == nil {
		t.Error("no socket was accepted")
	}
}
