package docker

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeConnectDaemon is a small Engine API over a Unix socket for the login helper: it records every request and body, keeps the containers it was asked for, and answers an exec start
// with an upgraded connection on which `script` runs (the fake CLI) and whose input it records.
type fakeConnectDaemon struct {
	t        *testing.T
	sock     string
	mu       sync.Mutex
	reqs     []string
	creates  []string // raw create bodies
	execs    []string // raw exec create bodies
	starts   []string // raw exec start bodies
	conts    map[string]map[string]string
	input    []byte
	script   func(conn net.Conn, in func() []byte)
	failOn   string
	srv      *http.Server
	deleted  map[string]time.Time
	execOnce int
}

func newFakeConnectDaemon(t *testing.T) *fakeConnectDaemon {
	t.Helper()
	dir, err := os.MkdirTemp("", "cn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d := &fakeConnectDaemon{t: t, sock: filepath.Join(dir, "d.sock"), conts: map[string]map[string]string{}, deleted: map[string]time.Time{}}
	l, err := net.Listen("unix", d.sock)
	if err != nil {
		t.Fatal(err)
	}
	d.srv = &http.Server{Handler: http.HandlerFunc(d.serve)}
	go func() { _ = d.srv.Serve(l) }()
	t.Cleanup(func() { _ = d.srv.Close() })
	return d
}

func (d *fakeConnectDaemon) engine() *Engine {
	return NewEngine(d.sock, func(net.Conn) error { return nil })
}

var (
	reFakeName = regexp.MustCompile(`^/containers/(cirak-[a-z]+-[a-z0-9_]+)(/(start|stop|json|exec))?$`)
	reFakeExec = regexp.MustCompile(`^/exec/([0-9a-f]{64})/(start|json)$`)
)

func (d *fakeConnectDaemon) serve(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/"+APIVersion)
	b, _ := io.ReadAll(r.Body)
	d.mu.Lock()
	d.reqs = append(d.reqs, r.Method+" "+p)
	fail := d.failOn != "" && d.failOn == fakeKind(r.Method, p)
	d.mu.Unlock()
	if fail {
		w.WriteHeader(500)
		return
	}
	switch {
	case r.Method == "POST" && p == "/containers/create":
		var body struct{ Labels map[string]string }
		_ = json.Unmarshal(b, &body)
		d.mu.Lock()
		d.creates = append(d.creates, string(b))
		d.conts[r.URL.Query().Get("name")] = body.Labels
		d.mu.Unlock()
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"Id":"` + strings.Repeat("a", 64) + `"}`))
	case r.Method == "GET" && p == "/containers/json":
		var out []map[string]any
		d.mu.Lock()
		for n, l := range d.conts {
			if l["cirak.connect"] == "1" {
				out = append(out, map[string]any{"Names": []string{"/" + n}, "Labels": l, "State": "running"})
			}
		}
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == "DELETE" && reFakeName.MatchString(p):
		n := reFakeName.FindStringSubmatch(p)[1]
		d.mu.Lock()
		_, ok := d.conts[n]
		delete(d.conts, n)
		d.deleted[n] = time.Now()
		d.mu.Unlock()
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(204)
	case r.Method == "POST" && reFakeName.MatchString(p) && strings.HasSuffix(p, "/exec"):
		d.mu.Lock()
		d.execs = append(d.execs, string(b))
		d.execOnce++
		d.mu.Unlock()
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"Id":"` + hex.EncodeToString([]byte(strings.Repeat("e", 32))) + `"}`))
	case r.Method == "POST" && reFakeName.MatchString(p):
		w.WriteHeader(204)
	case r.Method == "POST" && reFakeExec.MatchString(p):
		d.mu.Lock()
		d.starts = append(d.starts, string(b))
		d.mu.Unlock()
		hj, _ := w.(http.Hijacker)
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = rw.Flush()
		go d.runScript(conn, rw.Reader)
	case r.Method == "GET" && reFakeExec.MatchString(p):
		_, _ = w.Write([]byte(`{"Running":false,"ExitCode":0}`))
	default:
		w.WriteHeader(404)
	}
}

// fakeKind names the four calls a test may make fail: create, start (the container's), exec (the exec create) and execstart.
func fakeKind(method, p string) string {
	switch {
	case method == "POST" && p == "/containers/create":
		return "create"
	case method == "POST" && reFakeExec.MatchString(p) && strings.HasSuffix(p, "/start"):
		return "execstart"
	case method == "POST" && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
		return "start"
	case method == "POST" && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/exec"):
		return "exec"
	}
	return ""
}

func (d *fakeConnectDaemon) runScript(conn net.Conn, br *bufio.Reader) {
	go func() { // record the input
		buf := make([]byte, 512)
		for {
			n, err := br.Read(buf)
			if n > 0 {
				d.mu.Lock()
				d.input = append(d.input, buf[:n]...)
				d.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	if d.script != nil {
		d.script(conn, func() []byte { d.mu.Lock(); defer d.mu.Unlock(); return append([]byte(nil), d.input...) })
	}
}

func (d *fakeConnectDaemon) has(prefix string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, r := range d.reqs {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func (d *fakeConnectDaemon) containers() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.conts)
}

func (d *fakeConnectDaemon) inputText() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return string(d.input)
}

func eventually(t *testing.T, within time.Duration, what string, f func() bool) {
	t.Helper()
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("not within %v: %s", within, what)
}

var _ = context.Background
