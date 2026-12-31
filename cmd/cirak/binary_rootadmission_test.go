//go:build linux

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// ADR-029 A1 (D39) through the REAL process: no acl.sessions, two Bridges on one host and one lock directory.
// Admission is by the live directory, discovery lists the native sessions under the root, and a second writer can
// never mutate a session the first one owns, nor can an explicit-list writer take it at start. A fake OpenCode
// over httptest stands in for the native server: no real OpenCode, network or service manager is involved.

type nativeFake struct {
	mu       sync.Mutex
	sessions map[string]opencode.Session
	posts    map[string]int
}

func (n *nativeFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p := r.URL.Path
	switch {
	case p == "/session":
		var out []opencode.Session
		for _, s := range n.sessions {
			out = append(out, s)
		}
		_ = json.NewEncoder(w).Encode(out)
	case p == "/session/status":
		_, _ = w.Write([]byte(`{}`))
	case p == "/permission":
		_, _ = w.Write([]byte(`[]`))
	case strings.HasSuffix(p, "/prompt_async"):
		n.posts[strings.TrimSuffix(strings.TrimPrefix(p, "/session/"), "/prompt_async")]++
		w.WriteHeader(204)
	case strings.HasSuffix(p, "/message"):
		_, _ = w.Write([]byte(`[]`))
	case strings.HasPrefix(p, "/session/"):
		if s, ok := n.sessions[strings.TrimPrefix(p, "/session/")]; ok {
			_ = json.NewEncoder(w).Encode(s)
			return
		}
		w.WriteHeader(404)
	default:
		http.Error(w, "unexpected", 404)
	}
}

func startBridge(t *testing.T, bin string, env []string) (addr string, stop func()) {
	t.Helper()
	addr = onFreeAddr(t, func(addr string) (string, bool) { // FLAKY-5: a port taken before the daemon listened is tried again, see freeaddr_test.go
		c := exec.Command(bin)
		c.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "CIRAK_LISTEN=" + addr}, env...)
		var buf lockedBuffer
		c.Stdout, c.Stderr = &buf, &buf
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		stop = func() { _ = c.Process.Signal(syscall.SIGTERM); <-done }
		t.Cleanup(func() { _ = c.Process.Kill() })
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			select {
			case <-done:
				return buf.String(), true
			default:
			}
			if strings.Contains(buf.String(), "Bridge listening on "+addr+" ") { // the daemon's own word that it listens, not another program's answer on a port that was taken
				return "", false
			}
		}
		t.Fatalf("the Bridge did not listen:\n%s", buf.String())
		return "", false
	})
	return addr, stop
}

func TestBinaryRootAdmissionEndToEnd(t *testing.T) {
	bin := builtBinary(t)
	base := privDir(t)
	ws, outside, locks := filepath.Join(base, "ws"), filepath.Join(base, "outside"), filepath.Join(base, "locks")
	for _, d := range []string{ws, outside, locks} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	native := &nativeFake{posts: map[string]int{}, sessions: map[string]opencode.Session{
		"ses_in": {ID: "ses_in", Directory: ws}, "ses_out": {ID: "ses_out", Directory: outside},
	}}
	fake := httptest.NewServer(native)
	defer fake.Close()
	const token = "root-admission-test-token-0123456789-abcdefghij"
	env := []string{"CIRAK_TOKEN=" + token, "OPENCODE_URL=" + fake.URL, "CIRAK_ALLOWED_ROOTS=" + ws, "CIRAK_WRITER_LOCK_DIR=" + locks}
	first, stopFirst := startBridge(t, bin, env)
	second, stopSecond := startBridge(t, bin, env)
	defer stopSecond()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c1, err := mcpclient.Connect(ctx, "http://"+first+"/mcp", token)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := mcpclient.Connect(ctx, "http://"+second+"/mcp", token)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()

	// discovery by the native listing: only the session under the root
	list, err := mcpclient.Call[mcp.Sessions](ctx, c1, "list_sessions", mcp.EmptyInput{})
	if err != nil || len(list.Sessions) != 1 || list.Sessions[0].SessionID != "opencode:ses_in" {
		t.Fatalf("list_sessions = %+v, %v: want exactly the session under the root", list, err)
	}
	// the one outside the root is refused, per call
	if _, err := mcpclient.Call[mcp.Session](ctx, c1, "get_session", mcp.SessionInput{SessionID: "opencode:ses_out"}); err == nil {
		t.Fatal("a session outside the root was served")
	}
	// the first writer mutates: its lock is taken now, not at start
	if entries, _ := os.ReadDir(locks); len(entries) != 0 {
		t.Fatalf("a root-admission writer must take no lock at start, found %d", len(entries))
	}
	if _, err := mcpclient.Call[execution.Execution](ctx, c1, "send_prompt", mcp.PromptInput{SessionID: "opencode:ses_in", Prompt: "hello", IdempotencyKey: "binary-root-1"}); err != nil {
		t.Fatalf("the first writer was refused: %v", err)
	}
	if entries, _ := os.ReadDir(locks); len(entries) != 1 {
		t.Fatalf("the first mutation must create exactly one session lock, found %d", len(entries))
	}
	// the second writer, same host and lock directory, must be refused BEFORE any native call
	posts := func() int {
		native.mu.Lock()
		defer native.mu.Unlock()
		return native.posts["ses_in"]
	}
	for deadline := time.Now().Add(5 * time.Second); posts() < 1 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	before := posts() // the first writer's own prompt has landed (the native post is asynchronous)
	if before != 1 {
		t.Fatalf("the first writer's prompt did not reach the native session: %d posts", before)
	}
	if _, err := mcpclient.Call[execution.Execution](ctx, c2, "send_prompt", mcp.PromptInput{SessionID: "opencode:ses_in", Prompt: "hello again", IdempotencyKey: "binary-root-2"}); err == nil {
		t.Fatal("a second writer mutated a session the first one owns")
	}
	time.Sleep(300 * time.Millisecond) // a refused call must stay refused: nothing arrives later either
	if after := posts(); after != before {
		t.Fatalf("the second writer reached the native session (%d -> %d posts)", before, after)
	}
	// it can still read: ownership is a write rule
	if _, err := mcpclient.Call[mcp.Session](ctx, c2, "get_session", mcp.SessionInput{SessionID: "opencode:ses_in"}); err != nil {
		t.Fatalf("a read was refused by the lock: %v", err)
	}

	// an explicit-list writer cannot start for a session that a root-admission writer owns
	var out string
	var code int
	onFreeAddr(t, func(listAddr string) (string, bool) { // FLAKY-5: the refusal wanted is the lock's; a port taken meanwhile is tried again, see freeaddr_test.go
		out, code = run(t, bin, []string{"CIRAK_TOKEN=" + token, "OPENCODE_URL=" + fake.URL, "CIRAK_ALLOWED_ROOTS=" + ws, "CIRAK_ALLOWED_SESSIONS=ses_in", "CIRAK_WRITER_LOCK_DIR=" + locks, "CIRAK_LISTEN=" + listAddr})
		return out, code != 0 && addrTaken(out, listAddr)
	})
	if code == 0 || !strings.Contains(out, "writer ownership unavailable") {
		t.Fatalf("an explicit-list writer started over a session another writer owns (exit %d):\n%s", code, out)
	}
	stopFirst() // the lock is released with its owner
	if _, err := mcpclient.Call[execution.Execution](ctx, c2, "send_prompt", mcp.PromptInput{SessionID: "opencode:ses_in", Prompt: "now free", IdempotencyKey: "binary-root-3"}); err != nil {
		t.Fatalf("the second writer must be able to take the session once the first is gone: %v", err)
	}
}
