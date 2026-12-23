package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ADR-038 A4 section 9, CN2: the helper runtime against a fake daemon.

const canary = "sk-ant-oat01-CANARYTOKENCANARYTOKEN0123456789"

type connectHarness struct {
	d      *fakeConnectDaemon
	c      *Connector
	mu     sync.Mutex
	tokens []string
	words  []string
}

func newConnectHarness(t *testing.T, mod func(*ConnectConfig)) *connectHarness {
	t.Helper()
	h := &connectHarness{d: newFakeConnectDaemon(t)}
	cfg := ConnectConfig{Image: "reg.example/cirak/ws@sha256:" + strings.Repeat("a", 64), User: "1000:1000", Network: "cirak-eg-ws_" + strings.Repeat("a", 26), BridgeID: "br-test",
		Shapes: testShapes, Wall: 5 * time.Second, Idle: 2 * time.Second,
		OnToken: func(tok []byte) error {
			h.mu.Lock()
			h.tokens = append(h.tokens, string(tok))
			h.mu.Unlock()
			return nil
		},
		Audit: func(w string) { h.mu.Lock(); h.words = append(h.words, w); h.mu.Unlock() }}
	if mod != nil {
		mod(&cfg)
	}
	h.c = NewConnector(h.d.engine(), cfg)
	return h
}

func (h *connectHarness) wordList() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.words...)
}

func printLines(conn net.Conn, s ...string) {
	for _, l := range s {
		_, _ = conn.Write([]byte(l + "\r\n"))
	}
}

func TestConnectCreateBodyHasNoBindNoSecretAndAnIdleProcess(t *testing.T) {
	h := newConnectHarness(t, nil)
	h.d.script = func(conn net.Conn, _ func() []byte) {
		printLines(conn, "https://claude.ai/oauth/a")
		time.Sleep(50 * time.Millisecond)
		_ = conn.Close()
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "link", func() bool { return h.c.State().Link != "" })
	h.c.Cancel()
	h.c.Wait()
	if len(h.d.creates) != 1 || len(h.d.execs) != 1 {
		t.Fatalf("creates %d execs %d", len(h.d.creates), len(h.d.execs))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(h.d.creates[0]), &body); err != nil {
		t.Fatal(err)
	}
	hc := body["HostConfig"].(map[string]any)
	if _, has := hc["Mounts"]; has || hc["Binds"] != nil || hc["PortBindings"] != nil || hc["Privileged"] != nil {
		t.Errorf("a mount, bind, port or privileged key: %v", hc)
	}
	if lc := hc["LogConfig"].(map[string]any); lc["Type"] != "none" {
		t.Errorf("log driver: %v", lc)
	}
	if hc["AutoRemove"] != true || hc["ReadonlyRootfs"] != true || hc["NetworkMode"] != h.c.cfg.Network {
		t.Errorf("host config: %v", hc)
	}
	if caps := hc["CapDrop"].([]any); len(caps) != 1 || caps[0] != "ALL" {
		t.Errorf("capabilities: %v", caps)
	}
	if so := hc["SecurityOpt"].([]any); len(so) != 1 || so[0] != "no-new-privileges" {
		t.Errorf("security opt: %v", so)
	}
	if hc["PidsLimit"].(float64) <= 0 || hc["Memory"].(float64) <= 0 {
		t.Errorf("limits: %v", hc)
	}
	tm := hc["Tmpfs"].(map[string]any)
	if len(tm) != 2 || tm["/home/cn"] == nil || tm["/home/cn/cfg"] == nil {
		t.Errorf("tmpfs: %v", tm)
	}
	if body["Labels"].(map[string]any)["cirak.connect"] != "1" {
		t.Errorf("label: %v", body["Labels"])
	}
	cmd := body["Cmd"].([]any)
	if len(cmd) != 2 || cmd[0] != "sleep" {
		t.Errorf("the container's own process is the idle one, never the CLI: %v", cmd)
	}
	if body["Env"] != nil {
		t.Errorf("the container has no environment: %v", body["Env"])
	}
	for _, s := range []string{h.d.creates[0], h.d.execs[0]} {
		if strings.Contains(s, "sk-ant") || strings.Contains(strings.ToLower(s), "token") && strings.Contains(s, "CLAUDE_CODE_OAUTH_TOKEN") {
			t.Errorf("a secret-shaped value in %s", s)
		}
	}
}

func TestConnectExecIsAPtyWithTheExactEnvironment(t *testing.T) {
	h := newConnectHarness(t, nil)
	h.d.script = func(conn net.Conn, _ func() []byte) {
		printLines(conn, "https://claude.ai/a")
		time.Sleep(time.Second)
		_ = conn.Close()
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "link", func() bool { return h.c.State().Link != "" })
	var ex struct {
		Tty                                     bool
		AttachStdin, AttachStdout, AttachStderr bool
		Env, Cmd                                []string
		User                                    string
	}
	if err := json.Unmarshal([]byte(h.d.execs[0]), &ex); err != nil {
		t.Fatal(err)
	}
	if !ex.Tty || !ex.AttachStdin || !ex.AttachStdout || !ex.AttachStderr || ex.User != "" {
		t.Errorf("exec: %+v", ex)
	}
	want := []string{"HOME=/home/cn", "CLAUDE_CONFIG_DIR=/home/cn/cfg", "PATH=/usr/local/bin:/usr/bin:/bin", "TERM=dumb", "NO_COLOR=1", "DISABLE_AUTOUPDATER=1", "DISABLE_UPDATES=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "BROWSER=/bin/true"}
	if strings.Join(ex.Env, "|") != strings.Join(want, "|") {
		t.Errorf("env %v", ex.Env)
	}
	if len(ex.Cmd) != 3 || ex.Cmd[0] != "sh" || !strings.HasSuffix(ex.Cmd[2], "exec claude setup-token") || !strings.Contains(ex.Cmd[2], "stty -echo cols 200") {
		t.Errorf("argv: %v", ex.Cmd)
	}
	if len(h.d.starts) != 1 || !strings.Contains(h.d.starts[0], `"Tty":true`) || !strings.Contains(h.d.starts[0], `"Detach":false`) {
		t.Errorf("the exec start must ask for a terminal: %v", h.d.starts)
	}
	h.c.Cancel()
	h.c.Wait()
}

func TestTheOrdinaryExecStartStillAsksForNoTerminal(t *testing.T) {
	d := newFakeConnectDaemon(t)
	d.script = func(conn net.Conn, _ func() []byte) { _ = conn.Close() }
	conn, _, err := d.engine().StartExec(context.Background(), strings.Repeat("e", 64))
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if len(d.starts) != 1 || d.starts[0] != `{"Detach":false,"Tty":false}` {
		t.Fatalf("%v", d.starts)
	}
}

func TestConnectStoresTheTokenOnceAndLeavesNothingBehind(t *testing.T) {
	var gotCode atomic.Value
	h := newConnectHarness(t, nil)
	h.d.script = func(conn net.Conn, in func() []byte) {
		printLines(conn, "Welcome", "https://claude.ai/oauth/a?x=1")
		_, _ = conn.Write([]byte("Paste code here if prompted >"))
		for i := 0; i < 400 && !strings.Contains(string(in()), "\n"); i++ {
			time.Sleep(5 * time.Millisecond)
		}
		gotCode.Store(string(in()))
		printLines(conn, "", canary, canary)
		time.Sleep(50 * time.Millisecond)
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "waiting for a code", func() bool { return h.c.State().State == ConnectWaitingCode })
	if err := h.c.SendCode([]byte("ONETIMECODE-1")); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	if len(h.tokens) != 1 || h.tokens[0] != canary {
		t.Fatalf("tokens %v", h.tokens)
	}
	if gotCode.Load() != "ONETIMECODE-1\n" {
		t.Errorf("the code reached the pty input as %q", gotCode.Load())
	}
	if st := h.c.State(); st.State != ConnectStored || st.Link != "" {
		t.Errorf("state %+v", st)
	}
	if h.d.containers() != 0 || h.d.has("DELETE ") != 1 {
		t.Errorf("containers left %d", h.d.containers())
	}
	all := strings.Join(h.wordList(), " ") + strings.Join(h.d.creates, "") + strings.Join(h.d.execs, "") + strings.Join(h.d.reqs, "")
	for _, secret := range []string{canary, "CANARYTOKEN", "ONETIMECODE"} {
		if strings.Contains(all, secret) {
			t.Errorf("%q reached an audit word, a request or a body", secret)
		}
	}
	if w := h.wordList(); strings.Join(w, ",") != "connect_started,connect_waiting,connect_stored" {
		t.Errorf("audit words %v", w)
	}
}

func TestConnectCodeIsAcceptedOnlyWhileWaitingAndOnce(t *testing.T) {
	h := newConnectHarness(t, nil)
	if err := h.c.SendCode([]byte("x")); !errors.Is(err, ErrConnectNotWaiting) {
		t.Fatalf("no connect: %v", err)
	}
	if err := h.c.Cancel(); !errors.Is(err, ErrConnectNotWaiting) {
		t.Fatalf("cancel with no connect: %v", err)
	}
	h.d.script = func(conn net.Conn, _ func() []byte) {
		printLines(conn, "https://claude.ai/a")
		time.Sleep(2 * time.Second)
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "link", func() bool { return h.c.State().Link != "" })
	if err := h.c.SendCode([]byte("x")); !errors.Is(err, ErrConnectNotWaiting) {
		t.Fatalf("before the prompt: %v", err)
	}
	h.c.Cancel()
	h.c.Wait()
	if h.d.inputText() != "" {
		t.Errorf("input was written: %q", h.d.inputText())
	}

	h2 := newConnectHarness(t, nil)
	h2.d.script = func(conn net.Conn, _ func() []byte) {
		_, _ = conn.Write([]byte("Paste code here if prompted >"))
		time.Sleep(2 * time.Second)
	}
	if err := h2.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "waiting", func() bool { return h2.c.State().State == ConnectWaitingCode })
	if err := h2.c.SendCode([]byte(strings.Repeat("a", 257))); err == nil {
		t.Error("a code over 256 characters")
	}
	if err := h2.c.SendCode([]byte("ab\ncd")); err == nil {
		t.Error("a code with a line end")
	}
	if err := h2.c.SendCode([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := h2.c.SendCode([]byte("abc")); !errors.Is(err, ErrConnectNotWaiting) {
		t.Fatalf("a second code: %v", err)
	}
	h2.c.Cancel()
	h2.c.Wait()
}

func TestConnectIsOneAtATime(t *testing.T) {
	h := newConnectHarness(t, nil)
	h.d.script = func(conn net.Conn, _ func() []byte) {
		printLines(conn, "https://claude.ai/a")
		time.Sleep(2 * time.Second)
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "link", func() bool { return h.c.State().Link != "" })
	err := h.c.Start(context.Background())
	var busy *ConnectBusyError
	if !errors.As(err, &busy) || busy.SecondsLeft < 1 || busy.SecondsLeft > 5 {
		t.Fatalf("second start: %v", err)
	}
	if h.d.has("POST /containers/create") != 1 {
		t.Errorf("a second container was made")
	}
	h.c.Cancel()
	h.c.Wait()
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
	h.c.Cancel()
	h.c.Wait()
}

func TestConnectHungHelperIsRemovedWithinTheTimeoutPlusOneSecond(t *testing.T) {
	h := newConnectHarness(t, func(c *ConnectConfig) { c.Wall = 300 * time.Millisecond })
	h.d.script = func(conn net.Conn, _ func() []byte) { time.Sleep(10 * time.Second) } // prints nothing, hangs
	start := time.Now()
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	if d := time.Since(start); d > 1300*time.Millisecond {
		t.Errorf("ended after %v", d)
	}
	if h.d.containers() != 0 || h.c.State().State != ConnectTimeout {
		t.Errorf("containers %d state %+v", h.d.containers(), h.c.State())
	}
	if w := strings.Join(h.wordList(), ","); w != "connect_started,connect_timeout" {
		t.Errorf("words %s", w)
	}
}

func TestConnectIdleTimeoutAfterThePrompt(t *testing.T) {
	h := newConnectHarness(t, func(c *ConnectConfig) { c.Idle = 200 * time.Millisecond })
	h.d.script = func(conn net.Conn, _ func() []byte) {
		_, _ = conn.Write([]byte("Paste code here if prompted >"))
		time.Sleep(10 * time.Second)
	}
	start := time.Now()
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	if d := time.Since(start); d > time.Second {
		t.Errorf("the idle timeout of 200 ms ended it after %v (the wall clock is 5 s)", d)
	}
	if h.c.State().State != ConnectTimeout || h.d.containers() != 0 {
		t.Errorf("%+v containers %d", h.c.State(), h.d.containers())
	}
}

func TestConnectOutputBoundAndRefusedLinkEndTheHelper(t *testing.T) {
	h := newConnectHarness(t, nil)
	h.d.script = func(conn net.Conn, _ func() []byte) {
		_, _ = conn.Write([]byte(strings.Repeat("z", MaxConnectOutput+1)))
		time.Sleep(time.Second)
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	if st := h.c.State(); st.State != ConnectFailed || st.Reason != "connect_output_too_long" || h.d.containers() != 0 {
		t.Errorf("%+v", st)
	}
	h2 := newConnectHarness(t, nil)
	h2.d.script = func(conn net.Conn, _ func() []byte) {
		printLines(conn, "https://claude.ai.evil.com/a")
		time.Sleep(time.Second)
	}
	if err := h2.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h2.c.Wait()
	if st := h2.c.State(); st.State != ConnectFailed || st.Reason != "link_refused" || st.Link != "" || h2.d.containers() != 0 {
		t.Errorf("%+v", st)
	}
	if w := strings.Join(h2.wordList(), ","); w != "connect_started,connect_failed:link_refused" {
		t.Errorf("words %s", w)
	}
}

func TestConnectDaemonFailuresLeaveNothingLabelled(t *testing.T) {
	for _, fail := range []string{"create", "start", "exec", "execstart"} {
		h := newConnectHarness(t, nil)
		h.d.script = func(conn net.Conn, _ func() []byte) { time.Sleep(time.Second) }
		h.d.failOn = fail
		if err := h.c.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		h.c.Wait()
		if h.d.containers() != 0 {
			t.Errorf("%s: %d labelled containers left", fail, h.d.containers())
		}
		if st := h.c.State(); st.State != ConnectFailed || !strings.HasPrefix(st.Reason, "helper_") {
			t.Errorf("%s: %+v", fail, st)
		}
		if w := h.wordList(); len(w) != 2 || !strings.HasPrefix(w[1], "connect_failed:helper_") {
			t.Errorf("%s: words %v", fail, w)
		}
	}
}

func TestConnectSweepRemovesOrphansAtStart(t *testing.T) {
	h := newConnectHarness(t, nil)
	h.d.mu.Lock()
	h.d.conts["cirak-cn-"+strings.Repeat("a", 26)] = map[string]string{"cirak.connect": "1"}
	h.d.conts["cirak-cn-"+strings.Repeat("b", 26)] = map[string]string{"cirak.connect": "1"}
	h.d.conts["cirak-ws-ws_"+strings.Repeat("c", 26)] = map[string]string{"cirak.workspace": "x"}
	h.d.mu.Unlock()
	n, err := h.c.Sweep(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("swept %d %v", n, err)
	}
	if h.d.containers() != 1 || h.d.has("DELETE /containers/cirak-ws-") != 0 {
		t.Errorf("a workspace container was touched or an orphan left: %d", h.d.containers())
	}
}

func TestConnectNeverFetchesTheLink(t *testing.T) {
	var n atomic.Int64
	old := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) { n.Add(1); return nil, errors.New("no") })
	oldC := http.DefaultClient.Transport
	http.DefaultClient.Transport = http.DefaultTransport
	defer func() { http.DefaultTransport, http.DefaultClient.Transport = old, oldC }()
	h := newConnectHarness(t, nil)
	h.d.script = func(conn net.Conn, _ func() []byte) {
		printLines(conn, "https://claude.ai/oauth/a")
		time.Sleep(100 * time.Millisecond)
		printLines(conn, canary)
	}
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.c.Wait()
	if n.Load() != 0 {
		t.Errorf("%d HTTP requests", n.Load())
	}
	src, err := os.ReadFile("connect.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"net/http"`, `"log"`, `"log/slog"`, `"fmt"`} {
		if strings.Contains(string(src), bad) {
			t.Errorf("connect.go imports %s: it has no HTTP client and no logging call that could take stream bytes", bad)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestConnectAllowlistOfTheEngineForTheHelperNames(t *testing.T) {
	n := "cirak-cn-" + strings.Repeat("a", 26)
	for _, c := range [][2]string{{"POST", "/containers/" + n + "/start"}, {"POST", "/containers/" + n + "/stop"}, {"GET", "/containers/" + n + "/json"}, {"DELETE", "/containers/" + n}, {"POST", "/containers/" + n + "/exec"}} {
		if !allowed(c[0], c[1]) {
			t.Errorf("%v refused", c)
		}
	}
	for _, c := range [][2]string{{"POST", "/containers/cirak-cn-short/start"}, {"POST", "/containers/" + n + "/kill"}, {"POST", "/containers/" + n + "/update"}, {"DELETE", "/containers/" + n + "/"},
		{"POST", "/containers/cirak-cn-" + strings.Repeat("A", 26) + "/start"}, {"GET", "/containers/" + n + "/logs"}, {"GET", "/containers/" + n + "/archive"}, {"POST", "/containers/" + n + "/attach"}} {
		if allowed(c[0], c[1]) {
			t.Errorf("%v allowed", c)
		}
	}
}
