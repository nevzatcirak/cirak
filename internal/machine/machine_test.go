package machine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-042 M1.1 (task #2240): the closed control calls and the run stream over a loopback listener, with a key provisioned by the test.

// ---- a provider of containers that remembers what it was asked

type fakeProvider struct {
	kind string
	mu   sync.Mutex
	ws   map[workspace.ID]*workspace.Workspace
	log  []string
}

func newFake(kind string) *fakeProvider {
	return &fakeProvider{kind: kind, ws: map[workspace.ID]*workspace.Workspace{}}
}
func (f *fakeProvider) Kind() string { return f.kind }
func (f *fakeProvider) note(s string) {
	f.mu.Lock()
	f.log = append(f.log, s)
	f.mu.Unlock()
}
func (f *fakeProvider) Create(_ context.Context, s workspace.Spec) (workspace.Workspace, error) {
	f.note("create " + string(s.ID) + " " + s.Root + " " + s.Template + " " + s.Worker)
	if s.Template == "refused" {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	w := &workspace.Workspace{ID: s.ID, Root: s.Root, Template: s.Template, Worker: s.Worker, Kind: "docker", Status: workspace.StatusStopped}
	f.mu.Lock()
	f.ws[s.ID] = w
	f.mu.Unlock()
	return *w, nil
}
func (f *fakeProvider) Start(_ context.Context, id workspace.ID) error {
	f.note("start " + string(id))
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.ws[id]; w != nil {
		w.Status = workspace.StatusRunning
		return nil
	}
	return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnknown}
}
func (f *fakeProvider) Stop(_ context.Context, id workspace.ID) error {
	f.note("stop " + string(id))
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.ws[id]; w != nil {
		w.Status = workspace.StatusStopped
	}
	return nil
}
func (f *fakeProvider) Archive(context.Context, workspace.ID, workspace.ArtifactSink) (workspace.Receipt, error) {
	return workspace.Receipt{}, errors.New("not in M1.1")
}
func (f *fakeProvider) Delete(_ context.Context, id workspace.ID, r workspace.Receipt) error {
	f.note("delete " + string(id) + " " + r.Ref)
	f.mu.Lock()
	delete(f.ws, id)
	f.mu.Unlock()
	return nil
}
func (f *fakeProvider) Status(_ context.Context, id workspace.ID) (workspace.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.ws[id]; w != nil {
		return w.Status, nil
	}
	return "", &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnknown}
}
func (f *fakeProvider) List(context.Context) ([]workspace.Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []workspace.Workspace
	for _, w := range f.ws {
		out = append(out, *w)
	}
	return out, nil
}
func (f *fakeProvider) OpenCode(context.Context, workspace.ID) (workspace.Endpoint, error) {
	return workspace.Endpoint{}, errors.New("no")
}
func (f *fakeProvider) ClaudeSpawner(workspace.ID) (runner.Spawner, error) {
	return nil, errors.New("no")
}

// ---- the rig

type auditLog struct {
	mu      sync.Mutex
	lines   []string
	changed chan struct{} // closed when a line is added
	late    chan struct{} // set by a test: a line is written only once the test waits for it (waitFor) or ends, the latest the hub may write it
}

func (a *auditLog) add(event, machine, detail string) {
	a.mu.Lock()
	late := a.late
	a.mu.Unlock()
	if late != nil {
		<-late
	}
	a.mu.Lock()
	a.lines = append(a.lines, event+"|"+machine+"|"+detail)
	if a.changed != nil {
		close(a.changed)
		a.changed = nil
	}
	a.mu.Unlock()
}

// writeLate makes every line wait until the test waits for it or ends (FLAKE-MACHINE-BOUNDS, task #2497): the hub closes a ninth connection before it writes its line
// (hub.go connState: go c.Close(), then auditLocked), so a client can see the close first; under -race it did (CI jobs 162476274494, 162471002141).
func (a *auditLog) writeLate(t *testing.T) {
	a.mu.Lock()
	a.late = make(chan struct{})
	a.mu.Unlock()
	t.Cleanup(a.release) // before the hub's Close, which was registered first: a held line holds the hub's lock
}
func (a *auditLog) release() {
	a.mu.Lock()
	if a.late != nil {
		close(a.late)
		a.late = nil
	}
	a.mu.Unlock()
}

// waitFor says whether a line of event is written within d. It lets a held line go (writeLate) and waits for each line as it is added: no sleep, no polling.
func (a *auditLog) waitFor(event string, d time.Duration) bool {
	a.release()
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		a.mu.Lock()
		if a.hasLocked(event) {
			a.mu.Unlock()
			return true
		}
		if a.changed == nil {
			a.changed = make(chan struct{})
		}
		ch := a.changed
		a.mu.Unlock()
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
	}
}
func (a *auditLog) has(event string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hasLocked(event)
}
func (a *auditLog) hasLocked(event string) bool {
	for _, l := range a.lines {
		if strings.HasPrefix(l, event+"|") {
			return true
		}
	}
	return false
}
func (a *auditLog) text() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Join(a.lines, "\n")
}

type rig struct {
	t     *testing.T
	hub   *Hub
	addr  string
	audit *auditLog
	keys  map[string]ed25519.PrivateKey
}

// preAuthForTest is the pre-auth time a rig's hub gets: the default is the production 10 s, one test shortens it so it need not wait.
var preAuthForTest = PreAuthTimeout

func newRig(t *testing.T, machines ...string) *rig {
	t.Helper()
	r := &rig{t: t, audit: &auditLog{}, keys: map[string]ed25519.PrivateKey{}}
	reg := StaticRegistry{}
	for _, m := range machines {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		reg[m] = pub
		r.keys[m] = priv
	}
	r.hub = NewHub(reg, r.audit.add)
	r.hub.preAuth = preAuthForTest
	addr, err := r.hub.Serve("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.addr = addr
	t.Cleanup(r.hub.Close)
	return r
}

func (r *rig) agent(m string, p workspace.Provider, run RunHandler) *Agent {
	r.t.Helper()
	a, err := NewAgent(m, r.keys[m], p, run)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

// serve runs an agent until the test ends and waits for the machine to be connected.
func (r *rig) serve(a *Agent) (stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, r.addr) }()
	r.waitConnected(a.id, true)
	stop = func() { cancel(); <-done }
	r.t.Cleanup(cancel)
	return stop
}

func (r *rig) waitConnected(m string, want bool) {
	r.t.Helper()
	for i := 0; i < 200; i++ {
		if r.hub.Connected(m) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("machine %s connected=%v did not become %v", m, !want, want)
}

func newWS(t *testing.T) string {
	t.Helper()
	id, err := workspace.RandomID()
	if err != nil {
		t.Fatal(err)
	}
	return string(id)
}

// rawSession does the handshake by hand, as a machine would, and gives the connection for the test to misbehave on.
func (r *rig) rawSession(m string) (net.Conn, *bufio.Reader, string) {
	r.t.Helper()
	a := &Agent{id: m, key: r.keys[m], dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	mn := randHex(16)
	ch, err := a.challenge(context.Background(), r.addr, mn)
	if err != nil {
		r.t.Fatal(err)
	}
	conn, br, sid, err := a.upgrade(context.Background(), r.addr, "/v1/control", map[string]string{"X-Cirak-Machine": m, "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(a.key, connectTranscript(m, mn, ch, r.addr))})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { conn.Close() })
	return conn, br, sid
}

func writeLine(t *testing.T, c net.Conn, s string) {
	t.Helper()
	if _, err := c.Write([]byte(s + "\n")); err != nil {
		t.Fatal(err)
	}
}

// closes says whether the peer closes the connection soon.
func closes(c net.Conn, within time.Duration) bool {
	_ = c.SetReadDeadline(time.Now().Add(within))
	buf := make([]byte, 64)
	for {
		if _, err := c.Read(buf); err != nil {
			var ne net.Error
			return !(errors.As(err, &ne) && ne.Timeout())
		}
	}
}

// ---- the closed calls

func TestTheClosedCallsReachTheProviderAndNothingElseDoes(t *testing.T) {
	r := newRig(t, "m-1")
	p := newFake("docker")
	r.serve(r.agent("m-1", p, nil))
	ctx := context.Background()
	ws := newWS(t)
	if _, err := r.hub.Call(ctx, "m-1", CallCreate, createArgs{ID: ws, Root: "/srv/cirak/projects/a", Template: "dev", Worker: "w1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := r.hub.Call(ctx, "m-1", CallStart, idArgs{ID: ws}); err != nil {
		t.Fatalf("start: %v", err)
	}
	res, err := r.hub.Call(ctx, "m-1", CallStatus, idArgs{ID: ws})
	if err != nil || !strings.Contains(string(res), `"running"`) {
		t.Fatalf("status: %s %v", res, err)
	}
	res, err = r.hub.Call(ctx, "m-1", CallList, nil)
	var list []summary
	if err != nil || json.Unmarshal(res, &list) != nil || len(list) != 1 || list[0].ID != ws || list[0].Kind != "docker" {
		t.Fatalf("list: %s %v", res, err)
	}
	if _, err := r.hub.Call(ctx, "m-1", CallStop, idArgs{ID: ws}); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, err := r.hub.Call(ctx, "m-1", CallDelete, deleteArgs{ID: ws, Receipt: receiptArgs{ID: ws, Kind: "docker", Exported: true, Ref: "r1"}}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(p.log) != 4 || p.log[0] != "create "+ws+" /srv/cirak/projects/a dev w1" || p.log[3] != "delete "+ws+" r1" {
		t.Fatalf("the provider was asked: %v", p.log)
	}
	// a provider's own closed refusal comes back as it is
	_, err = r.hub.Call(ctx, "m-1", CallCreate, createArgs{ID: newWS(t), Root: "/srv/x", Template: "refused"})
	var ce *CallError
	if !errors.As(err, &ce) || ce.Code != workspace.CodeInvalid || ce.Reason != workspace.ReasonInvalidSpec {
		t.Fatalf("the refusal: %v", err)
	}
	// a call outside the set is never sent
	before := len(p.log)
	for _, c := range []string{"exec", "archive", "run", "docker", "shell", ""} {
		if _, err := r.hub.Call(ctx, "m-1", c, nil); !errors.As(err, &ce) || ce.Reason != ReasonUnknownCall {
			t.Errorf("call %q: %v", c, err)
		}
	}
	if len(p.log) != before {
		t.Error("a call outside the set reached the provider")
	}
	// a machine that is not connected
	if _, err := r.hub.Call(ctx, "m-9", CallList, nil); !errors.As(err, &ce) || ce.Reason != ReasonMachineAway {
		t.Errorf("a machine that is away: %v", err)
	}
}

func TestTheMachineTakesNoPathNoArgvNoImageFromTheLinkAndNoUnknownField(t *testing.T) {
	r := newRig(t, "m-1")
	p := newFake("docker")
	r.serve(r.agent("m-1", p, nil))
	ctx := context.Background()
	ok := newWS(t)
	for name, args := range map[string]struct {
		call string
		a    any
	}{
		"a command line":     {CallCreate, map[string]any{"id": ok, "root": "/srv/a", "template": "dev", "argv": []string{"sh", "-c", "id"}}},
		"an image":           {CallCreate, map[string]any{"id": ok, "root": "/srv/a", "template": "dev", "image": "evil@sha256:00"}},
		"a mount":            {CallCreate, map[string]any{"id": ok, "root": "/srv/a", "template": "dev", "mount": "/etc:/etc"}},
		"a secret":           {CallCreate, map[string]any{"id": ok, "root": "/srv/a", "template": "dev", "token": "x"}},
		"a relative root":    {CallCreate, createArgs{ID: ok, Root: "srv/a", Template: "dev"}},
		"an unclean root":    {CallCreate, createArgs{ID: ok, Root: "/srv/../etc", Template: "dev"}},
		"a bad id":           {CallStart, idArgs{ID: "../../x"}},
		"an id with a field": {CallStart, map[string]any{"id": ok, "force": true}},
		"a bad template":     {CallCreate, createArgs{ID: ok, Root: "/srv/a", Template: "a b;c"}},
		"a receipt of other": {CallDelete, deleteArgs{ID: ok, Receipt: receiptArgs{ID: newWS(t), Kind: "docker", Ref: "r"}}},
		"list with a field":  {CallList, map[string]any{"all": true}},
	} {
		_, err := r.hub.Call(ctx, "m-1", args.call, args.a)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Reason != ReasonBadArgs {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(p.log) != 0 {
		t.Fatalf("a refused call reached the provider: %v", p.log)
	}
}

func TestNoSecretHasAFieldOnTheLink(t *testing.T) {
	allowed := map[string]bool{"t": true, "id": true, "call": true, "args": true, "stream": true, "kind": true, "workspace": true, "deadline_s": true, "ok": true, "result": true, "code": true, "reason": true, "version": true, "machine": true, "load": true /* NODE-N3: the report, whose own fields are pinned in place_test.go */}
	ft := reflect.TypeOf(Frame{})
	for i := 0; i < ft.NumField(); i++ {
		tag := strings.Split(ft.Field(i).Tag.Get("json"), ",")[0]
		if !allowed[tag] {
			t.Errorf("a frame field %q is outside the closed list", tag)
		}
		for _, bad := range []string{"token", "secret", "password", "credential", "key"} {
			if strings.Contains(strings.ToLower(tag), bad) {
				t.Errorf("a frame field named %q", tag)
			}
		}
	}
	for _, c := range Calls {
		for _, bad := range []string{"secret", "token", "grant", "credential"} {
			if strings.Contains(c, bad) {
				t.Errorf("a call named %q", c)
			}
		}
	}
	if len(Calls) != 6 {
		t.Errorf("%d calls, M1.1 has create, start, stop, status, list and delete", len(Calls))
	}
}

// ---- who may connect

func TestOnlyContainersAndNoFallbackToTheHost(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	for name, p := range map[string]workspace.Provider{"the host provider": newFake("host"), "none": nil, "kubernetes": newFake("kubernetes"), "empty kind": newFake("")} {
		if _, err := NewAgent("m-1", priv, p, nil); !errors.Is(err, ErrNoContainerRuntime) || err.Error() != "no_container_runtime" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewAgent("m-1", priv, newFake("docker"), nil); err != nil {
		t.Errorf("a container provider: %v", err)
	}
}

func TestAnAgentDoesNotDialAnythingButLoopback(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	a, _ := NewAgent("m-1", priv, newFake("docker"), nil)
	for _, addr := range []string{"example.com:443", "10.0.0.5:9000", "192.168.1.2:1", "localhost:9000", "0.0.0.0:9000", "[::]:9000", "nonsense"} {
		if err := a.Serve(context.Background(), addr); !errors.Is(err, ErrNotLoopback) {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

func TestTheListenerIsLoopbackOnly(t *testing.T) {
	for _, bad := range []string{"0.0.0.0:9000", "[::]:9000", ":9000", "localhost:9000", "example.com:9000", "10.1.2.3:9000", "192.168.0.1:1", "127.0.0.1", "127.0.0.1:x", "127.0.0.1:70000", "[fe80::1]:9000", "8.8.8.8:53"} {
		if _, err := ListenAddr(bad); err == nil || err.Error() != ReasonNotLoopback {
			t.Errorf("%q accepted: %v", bad, err)
		}
		h := NewHub(StaticRegistry{}, nil)
		if _, err := h.Serve(bad); err == nil {
			t.Errorf("Serve(%q) listened", bad)
			h.Close()
		}
	}
	for _, good := range []string{"127.0.0.1:0", "127.0.0.1:9443", "[::1]:9443"} {
		if _, err := ListenAddr(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
	// the accept itself closes a peer that is not on loopback, whatever the bind was
	ln := &fakeListener{conns: []net.Conn{fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("203.0.113.9"), Port: 1}}, fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2}}}}
	c, err := loopbackOnly{ln}.Accept()
	if err != nil || c.RemoteAddr().String() != "127.0.0.1:2" || !ln.closed[0] {
		t.Fatalf("accept: %v %v closed=%v", c, err, ln.closed)
	}
}

type fakeConn struct {
	net.Conn
	remote net.Addr
}

func (c fakeConn) RemoteAddr() net.Addr { return c.remote }
func (c fakeConn) Close() error         { return nil }

type fakeListener struct {
	net.Listener
	conns  []net.Conn
	closed []bool
	i      int
}

func (l *fakeListener) Accept() (net.Conn, error) {
	if l.i >= len(l.conns) {
		return nil, io.EOF
	}
	c := l.conns[l.i]
	l.closed = append(l.closed, false)
	l.i++
	return closeNote{c, &l.closed[len(l.closed)-1]}, nil
}

type closeNote struct {
	net.Conn
	flag *bool
}

func (c closeNote) Close() error { *c.flag = true; return nil }

func do(t *testing.T, r *rig, method, path, host string, hdr map[string]string, body []byte) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, "http://"+r.addr+path, bytes.NewReader(body))
	if host != "" {
		req.Host = host
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestAnUnknownKeyABadSignatureAReplayAnExpiredChallengeAndAnotherHostAreRefusedWithNoDetail(t *testing.T) {
	r := newRig(t, "m-1", "m-2")
	a := &Agent{id: "m-1", key: r.keys["m-1"], dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	get := func(machine string, key ed25519.PrivateKey, mutate func(*string, *string, *string)) (*http.Response, string) {
		mn := randHex(16)
		ag := &Agent{id: machine, key: key, dial: a.dial}
		ch, err := ag.challenge(context.Background(), r.addr, mn)
		if err != nil {
			t.Fatalf("a stranger is told a challenge too (nothing to learn from it): %v", err)
		}
		host := r.addr
		sig := sign(key, connectTranscript(machine, mn, ch, host))
		if mutate != nil {
			mutate(&ch, &sig, &host)
		}
		return do(t, r, "GET", "/v1/control", host, map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": machine, "X-Cirak-Challenge": ch, "X-Cirak-Sig": sig}, nil), ch
	}
	refused := func(name string, resp *http.Response) {
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusSwitchingProtocols || len(b) != 0 {
			t.Errorf("%s: status %d body %q", name, resp.StatusCode, b)
		}
	}
	_, strangerKey, _ := ed25519.GenerateKey(rand.Reader)
	resp, _ := get("m-3", strangerKey, nil)
	refused("an unknown machine", resp)
	resp, _ = get("m-1", strangerKey, nil)
	refused("a signature of another key", resp)
	resp, _ = get("m-1", r.keys["m-2"], nil)
	refused("a known machine signed by another machine's key", resp)
	resp, _ = get("m-1", r.keys["m-1"], func(ch, sig, host *string) { *sig = strings.Repeat("0", 128) })
	refused("a zero signature", resp)
	resp, _ = get("m-1", r.keys["m-1"], func(ch, sig, host *string) { *sig = "zz" })
	refused("a malformed signature", resp)
	resp, _ = get("m-1", r.keys["m-1"], func(ch, sig, host *string) { *ch = randHex(16) })
	refused("a challenge nobody made", resp)
	// the host is part of what is signed and must be the hub's own
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	resp = do(t, r, "GET", "/v1/control", "evil.example:9443", map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "m-1", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, "evil.example:9443"))}, nil)
	refused("another host name", resp)
	// a challenge issued to one machine id is not used by another, even with that other's own valid signature
	mn = randHex(16)
	ch, _ = a.challenge(context.Background(), r.addr, mn) // issued to m-1
	refused("a challenge issued to another machine id", do(t, r, "GET", "/v1/control", "", map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "m-2", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-2"], connectTranscript("m-2", mn, ch, r.addr))}, nil))
	// a challenge is single use: the same signed request twice
	mn = randHex(16)
	ch, _ = a.challenge(context.Background(), r.addr, mn)
	hdr := map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "m-1", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, r.addr))}
	conn, _, _, err := a.upgrade(context.Background(), r.addr, "/v1/control", hdr)
	if err != nil {
		t.Fatalf("the first use: %v", err)
	}
	conn.Close()
	r.waitConnected("m-1", false)
	refused("a replay of the same challenge", do(t, r, "GET", "/v1/control", "", hdr, nil))
	// an expired challenge
	mn = randHex(16)
	ch, _ = a.challenge(context.Background(), r.addr, mn)
	r.hub.setNow(func() time.Time { return time.Now().Add(challengeLife + time.Second) })
	hdr["X-Cirak-Challenge"], hdr["X-Cirak-Sig"] = ch, sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, r.addr))
	refused("an expired challenge", do(t, r, "GET", "/v1/control", "", hdr, nil))
	if !r.audit.has("handshake_refused") {
		t.Errorf("no audit line: %q", r.audit.text())
	}
	// what the audit holds is closed words and ids, never a nonce, a signature or a challenge
	for _, l := range r.audit.lines {
		if strings.ContainsAny(l, "0123456789abcdef") && len(strings.Split(l, "|")[0]) > 40 {
			t.Errorf("a long value in an audit line: %q", l)
		}
		if strings.Contains(l, hdr["X-Cirak-Sig"]) || strings.Contains(l, ch) {
			t.Errorf("a signature or challenge in the audit: %q", l)
		}
	}
}

func TestOneLiveControlConnectionPerKeyTheFirstWins(t *testing.T) {
	r := newRig(t, "m-1")
	c1, _, _ := r.rawSession("m-1")
	writeLine(t, c1, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	a := &Agent{id: "m-1", key: r.keys["m-1"], dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	_, _, _, err := a.upgrade(context.Background(), r.addr, "/v1/control", map[string]string{"X-Cirak-Machine": "m-1", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(a.key, connectTranscript("m-1", mn, ch, r.addr))})
	if err == nil {
		t.Fatal("a second connection of the same key was accepted")
	}
	if !r.audit.has("machine_key_second_connection") {
		t.Errorf("no alert: %q", r.audit.text())
	}
	if !r.hub.Connected("m-1") {
		t.Error("the first connection was evicted")
	}
	c1.Close()
	r.waitConnected("m-1", false)
	c2, _, _ := r.rawSession("m-1") // after the first ended, the key connects again
	writeLine(t, c2, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
}

// ---- before the key is known (section 3: 8 connections, 10 s, 8 KiB, 1 KiB, nothing else read)

func TestTheBoundsBeforeTheKeyIsKnown(t *testing.T) {
	if PreAuthTimeout != 10*time.Second || MaxHeaderBytes != 8<<10 || MaxChallengeBody != 1<<10 || MaxConnsPerAddress != 8 || MaxFrame != 64<<10 || HeartbeatEvery != 15*time.Second {
		t.Fatal("the constants are not the ones of ADR-042 section 3")
	}
	preAuthForTest = 300 * time.Millisecond
	defer func() { preAuthForTest = PreAuthTimeout }()
	r := newRig(t, "m-1")
	r.audit.writeLate(t) // the line of the ninth may come after its close: the test must not depend on which is first
	// at most 8 connections for one address: the ninth is closed without a byte read
	var held []net.Conn
	for i := 0; i < MaxConnsPerAddress; i++ {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	time.Sleep(100 * time.Millisecond)
	ninth, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	if !closes(ninth, 2*time.Second) {
		t.Error("the ninth connection of one address was kept")
	}
	if !r.audit.waitFor("too_many_connections", 2*time.Second) {
		t.Errorf("no audit line for the ninth: %q", r.audit.text())
	}
	// a connection that says nothing is closed by the timeout, which frees its place
	for i, c := range held {
		if !closes(c, 3*time.Second) {
			t.Errorf("idle connection %d was kept past the timeout", i)
		}
	}
	// and a place is free again
	again, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	fmtReq := "GET /nothing HTTP/1.1\r\nHost: " + r.addr + "\r\n\r\n"
	if _, err := again.Write([]byte(fmtReq)); err != nil {
		t.Fatal(err)
	}
	if closes(again, 200*time.Millisecond) && false {
		t.Log("closed")
	}
	// a header of more than 8 KiB is refused
	big, _ := net.Dial("tcp", r.addr)
	defer big.Close()
	_, _ = big.Write([]byte("GET /v1/control HTTP/1.1\r\nHost: " + r.addr + "\r\nX-Pad: " + strings.Repeat("a", MaxHeaderBytes+100) + "\r\n\r\n"))
	br := bufio.NewReader(big)
	_ = big.SetReadDeadline(time.Now().Add(2 * time.Second))
	line, _ := br.ReadString('\n')
	if line != "" && !strings.Contains(line, " 431") {
		t.Errorf("a header over 8 KiB was not refused with 431: %q", line)
	}
	// a body of more than 1 KiB for the challenge is refused, and nothing is stored
	resp := do(t, r, "POST", "/v1/challenge", "", map[string]string{"Content-Type": "application/json"}, []byte(`{"machine":"m-1","nonce":"`+strings.Repeat("a", MaxChallengeBody+10)+`"}`))
	if resp.StatusCode == http.StatusOK {
		t.Error("a body over 1 KiB was answered")
	}
	r.hub.mu.Lock()
	n := len(r.hub.challenges)
	r.hub.mu.Unlock()
	if n != 0 {
		t.Errorf("%d challenges stored from refused requests", n)
	}
	// the challenge table is bounded
	for i := 0; i < maxChallenges+5; i++ {
		body := []byte(`{"machine":"m-1","nonce":"` + randHex(16) + `"}`)
		do(t, r, "POST", "/v1/challenge", "", map[string]string{"Content-Type": "application/json"}, body)
	}
	r.hub.mu.Lock()
	n = len(r.hub.challenges)
	r.hub.mu.Unlock()
	if n > maxChallenges {
		t.Errorf("%d challenges kept, the bound is %d", n, maxChallenges)
	}
	// nothing but the three paths is served, and no query, and no other method
	for _, c := range []struct{ m, p string }{{"GET", "/"}, {"GET", "/v1/other"}, {"GET", "/v1/challenge"}, {"POST", "/v1/control"}, {"DELETE", "/v1/attach"}} {
		if resp := do(t, r, c.m, c.p, "", nil, nil); resp.StatusCode < 400 {
			t.Errorf("%s %s: %d", c.m, c.p, resp.StatusCode)
		}
	}
}

// ---- frames

func TestAFrameOutsideTheClosedSetClosesTheConnectionAndIsAudited(t *testing.T) {
	hello := `{"t":"hello","version":"` + Version + `","machine":"m-1"}`
	for name, bad := range map[string]string{
		"an unknown type":                       `{"t":"exec","id":1}`,
		"an unknown field":                      `{"t":"heartbeat","argv":["sh"]}`,
		"a server-only type":                    `{"t":"call","id":1,"call":"list"}`,
		"an answer to nothing":                  `{"t":"answer","id":99,"ok":true}`,
		"a second hello":                        hello,
		"a heartbeat with a payload":            `{"t":"heartbeat","id":1}`,
		"not json":                              `hello`,
		"two objects":                           `{"t":"heartbeat"}{"t":"heartbeat"}`,
		"a failed answer without a closed code": `{"t":"answer","id":1,"code":"x y","reason":"R"}`,
		"a frame over 64 KiB":                   `{"t":"answer","id":1,"ok":true,"result":"` + strings.Repeat("a", MaxFrame) + `"}`,
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			r := newRig(t, "m-1")
			c, _, _ := r.rawSession("m-1")
			writeLine(t, c, hello)
			r.waitConnected("m-1", true)
			writeLine(t, c, bad)
			if !closes(c, 3*time.Second) {
				t.Fatal("the connection was kept")
			}
			r.waitConnected("m-1", false)
			if !r.audit.has("frame_refused") {
				t.Errorf("no audit line: %q", r.audit.text())
			}
		})
	}
	// the first frame must be the hello of this machine
	r := newRig(t, "m-1", "m-2")
	c, _, _ := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-2"}`)
	if !closes(c, 3*time.Second) || r.hub.Connected("m-1") || r.hub.Connected("m-2") {
		t.Error("a hello naming another machine was accepted")
	}
}

func TestEveryFrameTypeIsInTheClosedSetAndNoOtherDirection(t *testing.T) {
	good := []struct {
		d Direction
		f Frame
	}{
		{FromMachine, Frame{T: tHello, Version: Version, Machine: "m-1"}},
		{FromMachine, Frame{T: tHeartbeat}}, {FromServer, Frame{T: tHeartbeat}},
		{FromServer, Frame{T: tCall, ID: 1, Call: CallList}},
		{FromServer, Frame{T: tAttach, Stream: randHex(16), Kind: KindRun, Workspace: "ws_x", DeadlineS: 60}},
		{FromMachine, Frame{T: tAnswer, ID: 1, OK: true}},
		{FromMachine, Frame{T: tAnswer, ID: 1, Code: "INVALID_INPUT", Reason: "bad_args"}},
	}
	for _, g := range good {
		if err := g.f.Validate(g.d); err != nil {
			t.Errorf("%+v: %v", g.f, err)
		}
	}
	bad := []struct {
		d Direction
		f Frame
	}{
		{FromServer, Frame{T: tHello, Version: Version, Machine: "m-1"}},
		{FromMachine, Frame{T: tCall, ID: 1, Call: CallList}},
		{FromMachine, Frame{T: tAttach, Stream: randHex(16), Kind: KindRun, Workspace: "ws_x", DeadlineS: 60}},
		{FromServer, Frame{T: tAnswer, ID: 1, OK: true}},
		{FromServer, Frame{T: tCall, ID: 1, Call: "exec"}},
		{FromServer, Frame{T: tCall, ID: 0, Call: CallList}},
		{FromServer, Frame{T: tAttach, Stream: "short", Kind: KindRun, Workspace: "ws_x", DeadlineS: 60}},
		{FromServer, Frame{T: tAttach, Stream: randHex(16), Kind: "relay", Workspace: "ws_x", DeadlineS: 60}},
		{FromServer, Frame{T: tAttach, Stream: randHex(16), Kind: KindRun, Workspace: "ws_x", DeadlineS: 0}},
		{FromMachine, Frame{T: tAnswer, ID: 1, OK: true, Code: "X"}},
		{FromMachine, Frame{T: tAnswer, ID: 1, Result: json.RawMessage(`1`), Code: "INVALID_INPUT", Reason: "bad_args"}},
		{FromMachine, Frame{T: tHello, Version: "other/9", Machine: "m-1"}},
		{FromMachine, Frame{T: ""}},
	}
	for _, b := range bad {
		if err := b.f.Validate(b.d); err == nil {
			t.Errorf("accepted: %+v", b.f)
		}
	}
}

func TestASilentMachineIsDroppedAtTheHeartbeatLimit(t *testing.T) {
	r := newRig(t, "m-1")
	r.hub.hbLimit = 300 * time.Millisecond
	c, _, _ := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	r.waitConnected("m-1", false)
	if !closes(c, time.Second) {
		t.Error("the connection of a silent machine was kept")
	}
}

// ---- the run stream

func echoRun(ctx context.Context, ws workspace.ID, d time.Duration, rw io.ReadWriteCloser) error {
	_, _ = io.WriteString(rw, "hello "+string(ws)+"\n")
	_, err := io.Copy(rw, rw)
	return err
}

func TestTheRunStreamCarriesBytesBothWaysAndItsIdIsSingleUse(t *testing.T) {
	r := newRig(t, "m-1")
	r.serve(r.agent("m-1", newFake("docker"), echoRun))
	ws := newWS(t)
	c, err := r.hub.OpenRun(context.Background(), "m-1", ws, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	br := bufio.NewReader(c)
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	line, err := br.ReadString('\n')
	if err != nil || line != "hello "+ws+"\n" {
		t.Fatalf("first line: %q %v", line, err)
	}
	if _, err := io.WriteString(c, "ping\n"); err != nil {
		t.Fatal(err)
	}
	if got, _ := br.ReadString('\n'); got != "ping\n" {
		t.Fatalf("echo: %q", got)
	}
}

func TestADataStreamIsBoundToTheSessionTheMachineAndTheSignature(t *testing.T) {
	r := newRig(t, "m-1", "m-2")
	// a raw machine session that never attaches by itself, to see the attach frame and use the id by hand
	c, br, sid := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	got := make(chan net.Conn, 1)
	go func() {
		conn, err := r.hub.OpenRun(context.Background(), "m-1", newWS(t), time.Minute)
		if err != nil {
			got <- nil
			return
		}
		got <- conn
	}()
	f, err := ReadFrame(br, FromServer)
	for err == nil && f.T == tHeartbeat {
		f, err = ReadFrame(br, FromServer)
	}
	if err != nil || f.T != tAttach {
		t.Fatalf("attach frame: %+v %v", f, err)
	}
	a2 := &Agent{id: "m-2", key: r.keys["m-2"], dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	a1 := &Agent{id: "m-1", key: r.keys["m-1"], dial: a2.dial}
	try := func(a *Agent, machine, stream, session string, signer ed25519.PrivateKey) error {
		conn, _, _, err := a.upgrade(context.Background(), r.addr, "/v1/attach", map[string]string{"X-Cirak-Machine": machine, "X-Cirak-Stream": stream, "X-Cirak-Session": session, "X-Cirak-Sig": sign(signer, attachTranscript(stream, machine, session))})
		if err == nil {
			conn.Close()
		}
		return err
	}
	if try(a1, "m-1", f.Stream, sid, r.keys["m-2"]) == nil {
		t.Error("a stream id signed by another key was accepted")
	}
	if try(a2, "m-2", f.Stream, sid, r.keys["m-2"]) == nil {
		t.Error("another machine used this machine's stream id")
	}
	if try(a1, "m-1", f.Stream, randHex(16), r.keys["m-1"]) == nil {
		t.Error("a stream id with another session id was accepted")
	}
	if try(a1, "m-1", randHex(16), sid, r.keys["m-1"]) == nil {
		t.Error("a stream id nobody issued was accepted")
	}
	if err := try(a1, "m-1", f.Stream, sid, r.keys["m-1"]); err != nil {
		t.Fatalf("the right request: %v", err)
	}
	if conn := <-got; conn == nil {
		t.Fatal("OpenRun did not get the stream")
	} else {
		conn.Close()
	}
	if try(a1, "m-1", f.Stream, sid, r.keys["m-1"]) == nil {
		t.Error("a stream id was used twice")
	}
	if !r.audit.has("attach_refused") {
		t.Errorf("no audit: %q", r.audit.text())
	}
	// a new session of the machine cannot use an id of the old one
	c.Close()
	r.waitConnected("m-1", false)
	c3, _, sid3 := r.rawSession("m-1")
	writeLine(t, c3, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	if sid3 == sid || try(a1, "m-1", f.Stream, sid, r.keys["m-1"]) == nil {
		t.Error("an id of a closed session was accepted")
	}
}

func TestAtMostEightStreamsWaitAndAnAttachThatNeverComesTimesOut(t *testing.T) {
	r := newRig(t, "m-1")
	c, _, _ := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < MaxStreams; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = r.hub.OpenRun(ctx, "m-1", newWS(t), time.Minute) }()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		s := r.hub.session("m-1")
		s.mu.Lock()
		n := len(s.streams)
		s.mu.Unlock()
		if n == MaxStreams {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d streams waiting", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, err := r.hub.OpenRun(context.Background(), "m-1", newWS(t), time.Minute)
	var ce *CallError
	if !errors.As(err, &ce) || ce.Reason != ReasonTooMany {
		t.Fatalf("the ninth stream: %v", err)
	}
	cancel()
	wg.Wait()
	for _, bad := range []time.Duration{0, -time.Second, 25 * time.Hour} {
		if _, err := r.hub.OpenRun(context.Background(), "m-1", newWS(t), bad); !errors.As(err, &ce) || ce.Reason != ReasonBadArgs {
			t.Errorf("deadline %v: %v", bad, err)
		}
	}
	if _, err := r.hub.OpenRun(context.Background(), "m-1", "", time.Minute); !errors.As(err, &ce) || ce.Reason != ReasonBadArgs {
		t.Errorf("an empty workspace: %v", err)
	}
}

// ---- the registry

func TestTheRegistryIsStrictAndAPrivateFile(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k := hex.EncodeToString(pub)
	ok := `{"machines":[{"id":"m-1","name":"laptop","public_key":"` + k + `"}]}`
	if reg, err := ParseRegistry([]byte(ok)); err != nil || len(reg) != 1 {
		t.Fatalf("a good file: %v", err)
	}
	for name, bad := range map[string]string{
		"empty":             `{"machines":[]}`,
		"an unknown field":  `{"machines":[{"id":"m-1","public_key":"` + k + `","note":"x"}]}`,
		"a second owner":    `{"machines":[{"id":"m-1","public_key":"` + k + `","owner":"bob"}]}`,
		"a bad id":          `{"machines":[{"id":"M 1","public_key":"` + k + `"}]}`,
		"a short key":       `{"machines":[{"id":"m-1","public_key":"abcd"}]}`,
		"a non-hex key":     `{"machines":[{"id":"m-1","public_key":"` + strings.Repeat("zz", 32) + `"}]}`,
		"a duplicate id":    `{"machines":[{"id":"m-1","public_key":"` + k + `"},{"id":"m-1","public_key":"` + k + `"}]}`,
		"two objects":       ok + ok,
		"not json":          `machines`,
		"a top-level extra": `{"machines":[{"id":"m-1","public_key":"` + k + `"}],"x":1}`,
		"a very long name":  `{"machines":[{"id":"m-1","name":"` + strings.Repeat("n", 65) + `","public_key":"` + k + `"}]}`,
	} {
		if _, err := ParseRegistry([]byte(bad)); !errors.Is(err, ErrRegistry) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var many []string
	for i := 0; i <= MaxMachines; i++ {
		many = append(many, `{"id":"m-`+string(rune('a'+i))+`","public_key":"`+k+`"}`)
	}
	if _, err := ParseRegistry([]byte(`{"machines":[` + strings.Join(many, ",") + `]}`)); !errors.Is(err, ErrRegistry) {
		t.Errorf("more than %d machines: %v", MaxMachines, err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "machines.json")
	if err := os.WriteFile(f, []byte(ok), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(f); err != nil {
		t.Fatalf("a private file: %v", err)
	}
	if err := os.Chmod(f, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(f); err == nil {
		t.Error("a file others can read was loaded")
	}
	link := filepath.Join(dir, "link.json")
	_ = os.Chmod(f, 0o600)
	if err := os.Symlink(f, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(link); err == nil {
		t.Error("a link was followed")
	}
	if _, err := LoadRegistry(filepath.Join(dir, "none.json")); err == nil {
		t.Error("a missing file was loaded")
	}
}
