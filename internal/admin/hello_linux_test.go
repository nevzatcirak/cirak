//go:build linux

package admin

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-032 S2 (items 1, 2a): the versioned admin handshake `hello` and the bound-listener report in `status`.

func TestHelloAnswersProtocolVersionAndOpsAndWritesNoAuditLine(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	h.srv.Version = "v0.4.0"
	got, err := CallHello(context.Background(), h.socket)
	if err != nil {
		t.Fatal(err)
	}
	if got.Protocol != 1 || got.Version != "v0.4.0" || strings.Join(got.Ops, ",") != "hello,status,release_guard,workspace_cache_clear,workspace_remove" {
		t.Fatalf("hello = %+v", got)
	}
	if n := len(h.logs.lines(t)); n != 0 {
		t.Fatalf("hello wrote %d audit line(s): %s", n, h.logs.String())
	}
	if h.stub.count() != 0 {
		t.Fatal("hello reached the release path")
	}
}

func TestStatusCarriesTheBoundListenerProtocolAndVersion(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	h.srv.Status = stubStatus{n: 1}
	h.srv.Version = "v0.4.0"
	st, err := CallStatusDetail(context.Background(), h.socket)
	if err != nil {
		t.Fatal(err)
	}
	if st.Protocol != 1 || st.Version != "v0.4.0" || st.Listen == nil || st.Listen.Bound != ListenUnknown {
		t.Fatalf("status before the bind: %+v listen=%+v", st, st.Listen)
	}
	h.srv.SetListen(Listener{Bound: "172.18.0.1:8444", TLS: true, StartedAt: "2026-12-08T13:00:00Z"})
	st, err = CallStatusDetail(context.Background(), h.socket)
	if err != nil || st.InFlight != 1 || st.Listen == nil || *st.Listen != (Listener{Bound: "172.18.0.1:8444", TLS: true, StartedAt: "2026-12-08T13:00:00Z"}) {
		t.Fatalf("status after the bind: %+v listen=%+v, %v", st, st.Listen, err)
	}
	if n := len(h.logs.lines(t)); n != 0 {
		t.Fatalf("status wrote %d audit line(s)", n)
	}
}

func TestProbeAgainstAV1ServerSendsHelloThenStatus(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	h.srv.Status = stubStatus{n: 0}
	h.srv.Version = "v0.4.0"
	h.srv.SetListen(Listener{Bound: "127.0.0.1:8080", TLS: false})
	r, err := Probe(context.Background(), h.socket)
	if err != nil {
		t.Fatal(err)
	}
	if r.Protocol != 1 || r.Version != "v0.4.0" || r.Status.Listen == nil || r.Status.Listen.Bound != "127.0.0.1:8080" {
		t.Fatalf("probe = %+v", r)
	}
}

// fakeServer answers the canned responses in order and records every request line.
type fakeServer struct {
	path    string
	mu      sync.Mutex
	lines   []string
	answers map[string]string // op prefix of the request line -> response line
}

func newFakeServer(t *testing.T, answers map[string]string) *fakeServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "adm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeServer{path: filepath.Join(dir, "s"), answers: answers}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimSuffix(line, "\n")
				f.mu.Lock()
				f.lines = append(f.lines, line)
				f.mu.Unlock()
				for prefix, answer := range f.answers {
					if strings.HasPrefix(line, prefix) {
						_, _ = c.Write([]byte(answer + "\n"))
						return
					}
				}
			}(c)
		}
	}()
	return f
}

func (f *fakeServer) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}

const (
	legacyRefusal  = `{"outcome":"refused","error":{"code":"INVALID_INPUT","message":"unsupported operation"}}`
	legacyStatusOK = `{"outcome":"ok","status":{"in_flight":2}}`
	helloLine      = `{"op":"hello"}`
	// statusLine is the byte-exact request an rc.2..rc.6 client sends: a new client must send exactly this, never a new field.
	statusLine = `{"op":"status","session_id":"","execution_id":"","ticket":""}`
)

func TestProbeAgainstALegacyServerFallsBackToStatusWithProtocolZero(t *testing.T) {
	f := newFakeServer(t, map[string]string{`{"op":"hello"`: legacyRefusal, `{"op":"status"`: legacyStatusOK})
	r, err := Probe(context.Background(), f.path)
	if err != nil {
		t.Fatal(err)
	}
	if r.Protocol != 0 || r.Status.InFlight != 2 || r.Status.Listen != nil {
		t.Fatalf("legacy probe = %+v", r)
	}
	reqs := f.requests()
	if len(reqs) != 2 || reqs[0] != helloLine || reqs[1] != statusLine {
		t.Fatalf("requests to a legacy server: %q", reqs)
	}
}

func TestALegacyServerGetsExactlyOneHello(t *testing.T) {
	// a server that refuses hello writes one refused audit line per hello: the client must send it once, never retry it
	f := newFakeServer(t, map[string]string{`{"op":"hello"`: legacyRefusal, `{"op":"status"`: legacyStatusOK})
	if _, err := Probe(context.Background(), f.path); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range f.requests() {
		if strings.Contains(r, `"hello"`) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d hello requests to one legacy server", n)
	}
}

func TestProbeTreatsAStatusRefusalAsUnknownNeverZero(t *testing.T) {
	f := newFakeServer(t, map[string]string{`{"op":"hello"`: legacyRefusal, `{"op":"status"`: legacyRefusal})
	if r, err := Probe(context.Background(), f.path); err == nil {
		t.Fatalf("a server without status answered %+v", r)
	}
}

func TestProbeRefusesAV1ServerThatDoesNotAdvertiseStatus(t *testing.T) {
	f := newFakeServer(t, map[string]string{`{"op":"hello"`: `{"outcome":"ok","protocol":1,"version":"v9","ops":["hello"]}`, `{"op":"status"`: legacyStatusOK})
	if r, err := Probe(context.Background(), f.path); err == nil {
		t.Fatalf("an op the server does not list was used: %+v", r)
	}
	for _, r := range f.requests() {
		if strings.Contains(r, `"status"`) {
			t.Fatal("status was sent although hello did not list it")
		}
	}
}

func TestProbeOfAMissingSocketIsAnError(t *testing.T) {
	if _, err := Probe(context.Background(), filepath.Join(t.TempDir(), "none.sock")); err == nil {
		t.Fatal("a missing socket answered")
	}
}
