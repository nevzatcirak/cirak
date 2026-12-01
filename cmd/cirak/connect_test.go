package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-029 S4 acceptance harness: a fake cloudflared, a fake service runner and temp files only. No real
// network, tunnel, OpenCode, service manager or connector is touched.

const harnessToken = "TOK-SECRET-VALUE-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"

type orderedRunner struct {
	*fakeServiceRunner
	h *connectHarness
}

func (r *orderedRunner) Run(ctx context.Context, name string, args ...string) error {
	r.h.record("run " + name + " " + strings.Join(args, " "))
	return r.fakeServiceRunner.Run(ctx, name, args...)
}

type connectHarness struct {
	*serviceHarness
	cfgPath, tokenPath, root string
	now                      time.Time
	inTTY, outTTY            bool
	lookErr                  error
	script                   []string
	tun                      *fakeTunnel
	starts                   int
	startBin                 string
	startArgs, startEnv      []string
	stdoutAtStart            string
	startErr                 error
	events                   []string
	mu                       sync.Mutex
	ctx                      context.Context
	cancel                   context.CancelFunc
	checkCode                int
	hostTimeout              time.Duration
	configAtRun              map[string]string
}

type lockedOut struct{ h *connectHarness }

func (w lockedOut) Write(p []byte) (int, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	return w.h.out.Write(p)
}

func (h *connectHarness) tunnel() *fakeTunnel {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tun
}

func (h *connectHarness) record(e string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e)
}

func newConnectHarness(t *testing.T) *connectHarness {
	t.Helper()
	sh := newServiceHarness(t)
	h := &connectHarness{serviceHarness: sh, now: time.Now(), inTTY: true, outTTY: true, hostTimeout: 5 * time.Second, configAtRun: map[string]string{}}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	t.Cleanup(h.cancel)
	h.root = filepath.Join(sh.base, "root")
	cfgDir := filepath.Join(sh.base, "cfg")
	for _, d := range []string{h.root, cfgDir, filepath.Join(sh.base, "locks")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.tokenPath = filepath.Join(cfgDir, "token")
	if err := os.WriteFile(h.tokenPath, []byte(harnessToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfgPath = filepath.Join(cfgDir, "config.json")
	h.writeConfig(func(m map[string]any) {})
	sh.cfg.Path = h.cfgPath
	sh.cfg.AdminSocket = filepath.Join(sh.base, "admin.sock")
	sh.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.script = []string{
		"INF Requesting new quick Tunnel on trycloudflare.com...",
		"INF |  Your quick Tunnel has been created! Visit it at (it may take some time to be reachable):  |",
		"INF |  https://calm-river-7.trycloudflare.com                                                    |",
	}
	return h
}

func (h *connectHarness) baseConfig() map[string]any {
	return map[string]any{
		"server":  map[string]any{"listen": "127.0.0.1:8443"},
		"token":   map[string]any{"file": h.tokenPath, "expires": h.now.Add(100 * time.Hour).UTC().Format(time.RFC3339)},
		"harness": map[string]any{"opencode": map[string]any{"url": "http://127.0.0.1:4096"}},
		"acl":     map[string]any{"roots": []string{h.root}, "sessions": []string{"ses_abc"}},
		"writer":  map[string]any{"lock_dir": filepath.Join(h.base, "locks")},
		"limits":  map[string]any{"token_max_lifetime": "168h"},
	}
}

func (h *connectHarness) writeConfig(edit func(map[string]any)) {
	h.t.Helper()
	m := h.baseConfig()
	edit(m)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.cfgPath, append(data, '\n'), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *connectHarness) readConfig() map[string]any {
	h.t.Helper()
	data, err := os.ReadFile(h.cfgPath)
	if err != nil {
		h.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		h.t.Fatal(err)
	}
	return m
}

func (h *connectHarness) configBytes() string {
	data, _ := os.ReadFile(h.cfgPath)
	return string(data)
}

func (h *connectHarness) deps() connectDeps {
	sd := h.serviceHarness.deps()
	sd.runner = &orderedRunner{fakeServiceRunner: h.runner, h: h}
	sd.isTTY = h.inTTY
	sd.stdout = lockedOut{h}
	d := connectDeps{
		svc:     sd,
		fileUID: uint32(os.Geteuid()),
		environ: []string{"PATH=/usr/bin", "HOME=" + h.home, "CIRAK_TOKEN=" + harnessToken, "OPENCODE_SERVER_PASSWORD=pw"},
		now:     func() time.Time { return h.now },
		random:  rand.Reader,
		inTTY:   h.inTTY, outTTY: h.outTTY,
		lookPath: func(name string) (string, error) {
			if h.lookErr != nil {
				return "", h.lookErr
			}
			return "/usr/local/bin/" + name, nil
		},
		hostTimeout: h.hostTimeout,
		ctx:         h.ctx,
	}
	d.start = func(_ context.Context, bin string, args, env []string) (tunnelProc, error) {
		h.starts++
		h.startBin, h.startArgs, h.startEnv = bin, append([]string(nil), args...), append([]string(nil), env...)
		h.mu.Lock()
		h.stdoutAtStart = h.out.String() + h.errb.String()
		h.mu.Unlock()
		h.record("start tunnel")
		if h.startErr != nil {
			return nil, h.startErr
		}
		ft := newFakeTunnel()
		h.mu.Lock()
		h.tun = ft
		h.mu.Unlock()
		go func(t *fakeTunnel, lines []string) {
			for _, l := range lines {
				t.say(l)
			}
		}(ft, h.script)
		return ft, nil
	}
	if h.checkCode != 0 {
		code := h.checkCode
		d.check = func(string) (string, int) { return "result: refused (exit 2)\n", code }
	}
	return d
}

func (h *connectHarness) await(ch <-chan int) int {
	h.t.Helper()
	select {
	case code := <-ch:
		return code
	case <-time.After(10 * time.Second):
		h.cancel()
		h.t.Fatalf("connect did not return in time:\n%s%s", h.out.String(), h.errb.String())
		return -1
	}
}

func (h *connectHarness) run(args ...string) int {
	h.t.Helper()
	return h.await(h.runAsync(args...))
}

// runAsync runs the command in the foreground as production does and returns a channel with its exit code.
func (h *connectHarness) runAsync(args ...string) <-chan int {
	ch := make(chan int, 1)
	go func() { ch <- runConnect(args, h.deps()) }()
	return ch
}

func (h *connectHarness) waitOut(substr string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		s := h.out.String()
		h.mu.Unlock()
		if strings.Contains(s, substr) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("never saw %q in:\n%s%s", substr, h.out.String(), h.errb.String())
}

func (h *connectHarness) leaks() []string {
	var out []string
	for _, s := range []string{h.out.String(), h.errb.String(), h.configBytes(), strings.Join(h.startArgs, "\n"), strings.Join(h.startEnv, "\n")} {
		if strings.Contains(s, harnessToken) {
			out = append(out, s)
		}
	}
	return out
}

func TestConnectWithoutTunnelPrintsTheValuesAndStartsAndWritesNothing(t *testing.T) {
	h := newConnectHarness(t)
	h.outTTY = false // a redirected output: the golden text has no prompt
	h.writeConfig(func(m map[string]any) {
		m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org", "principal": "me",
			"tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
	})
	before := h.configBytes()
	if code := h.run(); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	want := "Connector values (Claude Chat, custom connector):\n" +
		"  URL:     https://bridge.example.org/mcp\n" +
		"  Header:  Authorization: Bearer <the contents of " + h.tokenPath + ">\n" +
		"  Token:   not shown (--show-token prints it on a terminal)\n"
	if !strings.Contains(h.out.String(), want) {
		t.Fatalf("the values screen differs:\n--- got\n%s--- want\n%s", h.out.String(), want)
	}
	if h.starts != 0 || len(h.runner.calls) != 0 {
		t.Fatalf("a process was started: tunnel %d, runner %+v", h.starts, h.runner.calls)
	}
	if h.configBytes() != before {
		t.Fatal("the config changed")
	}
	if l := h.leaks(); len(l) != 0 {
		t.Fatalf("the token leaked:\n%v", l)
	}
}

func TestConnectWithoutTunnelOnALocalConfigExplainsAndWritesNothing(t *testing.T) {
	h := newConnectHarness(t)
	before := h.configBytes()
	if code := h.run(); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	out := h.out.String()
	for _, want := range []string{"cannot reach", "127.0.0.1", "--tunnel cloudflared", "ADR-029"} {
		if !strings.Contains(out, want) {
			t.Errorf("the explanation lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "URL:") {
		t.Errorf("a local config printed a connector URL:\n%s", out)
	}
	if h.starts != 0 || h.configBytes() != before {
		t.Fatal("something started or changed")
	}
}

func TestConnectShowTokenIsRefusedWhenStandardOutputIsNotATerminal(t *testing.T) {
	for _, withTunnel := range []bool{false, true} {
		h := newConnectHarness(t)
		h.outTTY = false
		h.writeConfig(func(m map[string]any) {
			m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org", "principal": "me",
				"tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
		})
		args := []string{"--show-token"}
		if withTunnel {
			args = append(args, "--tunnel", "cloudflared", "--yes")
		}
		if code := h.run(args...); code == 0 {
			t.Fatalf("tunnel=%v: --show-token ran without a terminal:\n%s", withTunnel, h.out.String())
		}
		if l := h.leaks(); len(l) != 0 {
			t.Fatalf("tunnel=%v: the token reached a non-terminal:\n%v", withTunnel, l)
		}
		if h.starts != 0 {
			t.Fatalf("tunnel=%v: a refused --show-token still started the tunnel", withTunnel)
		}
		if !strings.Contains(h.errb.String(), "terminal") {
			t.Errorf("the refusal does not say why: %s", h.errb.String())
		}
	}
}

func TestConnectShowTokenOnATerminalPrintsItOnceWithTheHistoryWarning(t *testing.T) {
	h := newConnectHarness(t)
	h.writeConfig(func(m map[string]any) {
		m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org", "principal": "me",
			"tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
	})
	if code := h.run("--show-token"); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if n := strings.Count(h.out.String(), harnessToken); n != 1 {
		t.Fatalf("the token was printed %d times:\n%s", n, h.out.String())
	}
	if !strings.Contains(h.out.String(), "set +o history") {
		t.Errorf("no shell-history warning:\n%s", h.out.String())
	}
	if strings.Contains(h.errb.String(), harnessToken) || strings.Contains(h.configBytes(), harnessToken) {
		t.Error("the token reached stderr or the config")
	}
}

func TestConnectOnATerminalAsksBeforeShowingTheTokenAndDefaultsToNo(t *testing.T) {
	remote := func(m map[string]any) {
		m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org", "principal": "me",
			"tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
	}
	for _, tc := range []struct {
		name, input string
		args        []string
		wantShown   bool
		wantAsked   bool
	}{
		{"empty answer is no", "\n", nil, false, true},
		{"n is no", "n\n", nil, false, true},
		{"y shows", "y\n", nil, true, true},
		{"--yes never prints and never asks", "", []string{"--yes"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newConnectHarness(t)
			h.writeConfig(remote)
			h.stdin = tc.input
			if code := h.run(tc.args...); code != 0 {
				t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
			}
			if shown := strings.Contains(h.out.String(), harnessToken); shown != tc.wantShown {
				t.Fatalf("shown=%v want %v\n%s", shown, tc.wantShown, h.out.String())
			}
			asked := strings.Contains(h.out.String(), "Show the token now so you can paste it into Claude? [y/N]")
			if asked != tc.wantAsked {
				t.Fatalf("asked=%v want %v\n%s", asked, tc.wantAsked, h.out.String())
			}
		})
	}
}

func TestConnectNeverAsksOrPrintsTheTokenOffATerminal(t *testing.T) {
	for _, tc := range []struct{ in, out bool }{{false, false}, {true, false}, {false, true}} {
		h := newConnectHarness(t)
		h.inTTY, h.outTTY = tc.in, tc.out
		h.stdin = "y\n"
		h.writeConfig(func(m map[string]any) {
			m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org", "principal": "me",
				"tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
		})
		if code := h.run(); code != 0 {
			t.Fatalf("%+v: exit %d\n%s%s", tc, code, h.out.String(), h.errb.String())
		}
		if l := h.leaks(); len(l) != 0 {
			t.Fatalf("%+v: the token leaked:\n%v", tc, l)
		}
		if strings.Contains(h.out.String(), "Show the token now") {
			t.Errorf("%+v: asked without two terminals", tc)
		}
	}
}

func TestConnectConsentIsShownBeforeAnyProcessStarts(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	h.cancel()
	if code := h.await(done); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if h.starts != 1 {
		t.Fatalf("starts %d", h.starts)
	}
	for _, want := range []string{
		"Quick tunnel (experimental)",
		"Cloudflare terminates TLS",
		"every request and response",
		"prompts, file contents and session history",
		"changes every time the tunnel starts",
		"no uptime guarantee",
		"bearer token is the only protection",
		"Nothing has been started yet.",
		"Continue with a Cloudflare quick tunnel? [y/N]",
	} {
		if !strings.Contains(h.stdoutAtStart, want) {
			t.Errorf("when the tunnel started, the consent text lacked %q:\n%s", want, h.stdoutAtStart)
		}
	}
	// the consent was the first thing on the screen, before any later step
	if i := strings.Index(h.stdoutAtStart, "Continue with a Cloudflare quick tunnel?"); i < 0 || strings.Contains(h.stdoutAtStart[:i], "wrote ") {
		t.Errorf("a step ran before the consent:\n%s", h.stdoutAtStart)
	}
}

func TestConnectDecliningTheConsentStartsAndWritesNothing(t *testing.T) {
	// only a plain y or yes (any case) consents; everything else, an empty line and end of input included, declines
	for _, answer := range []string{"n\n", "\n", "no\n", "yes please\n", "", "ok\n", "y\x00\n", "yy\n", "1\n"} {
		h := newConnectHarness(t)
		h.stdin = answer
		before := h.configBytes()
		if code := h.run("--tunnel", "cloudflared"); code == 0 {
			t.Fatalf("answer %q: exit 0", answer)
		}
		if h.starts != 0 {
			t.Fatalf("answer %q: a tunnel was started", answer)
		}
		if len(h.runner.calls) != 0 {
			t.Fatalf("answer %q: the service manager was touched: %+v", answer, h.runner.calls)
		}
		if h.configBytes() != before {
			t.Fatalf("answer %q: the config changed", answer)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(h.cfgPath), "origin")); err == nil {
			t.Fatalf("answer %q: an origin certificate was created", answer)
		}
		if !strings.Contains(h.out.String(), "Declined") && answer != "" {
			t.Errorf("answer %q: no decline note:\n%s", answer, h.out.String())
		}
	}
	for _, answer := range []string{"y\n", "Y\n", "yes\n", "YES\n", " y \n"} {
		h := newConnectHarness(t)
		h.stdin = answer
		done := h.runAsync("--tunnel", "cloudflared")
		h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
		h.cancel()
		if code := h.await(done); code != 0 || h.starts != 1 {
			t.Fatalf("answer %q: exit %d starts %d", answer, code, h.starts)
		}
	}
}

func TestConnectTunnelWithoutATerminalNeedsYesAndNeverStartsWithout(t *testing.T) {
	h := newConnectHarness(t)
	h.inTTY = false
	if code := h.run("--tunnel", "cloudflared"); code == 0 {
		t.Fatal("a tunnel started without consent")
	}
	if h.starts != 0 {
		t.Fatal("a tunnel was started without consent")
	}
	if !strings.Contains(h.errb.String(), "--yes") {
		t.Errorf("the refusal does not name --yes: %s", h.errb.String())
	}
	if !strings.Contains(h.out.String(), "Cloudflare terminates TLS") {
		t.Errorf("the consent text must still be shown:\n%s", h.out.String())
	}
}

func TestConnectTunnelWritesAValidRemoteConfigAndNeverAPlaintextHop(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	oldCfg := h.configBytes()
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	cfg := h.readConfig()
	h.cancel()
	if code := h.await(done); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	server := cfg["server"].(map[string]any)
	if server["public_origin"] != "https://calm-river-7.trycloudflare.com" {
		t.Errorf("public_origin %v", server["public_origin"])
	}
	if server["principal"] != "claude-chat" {
		t.Errorf("principal %v", server["principal"])
	}
	if server["listen"] != "127.0.0.1:8443" {
		t.Errorf("the listen address changed: %v", server["listen"])
	}
	tlsCfg, ok := server["tls"].(map[string]any)
	dir := filepath.Join(filepath.Dir(h.cfgPath), "origin")
	if !ok || tlsCfg["cert_file"] != filepath.Join(dir, "origin.crt") || tlsCfg["key_file"] != filepath.Join(dir, "origin.key") {
		t.Errorf("tls %v", server["tls"])
	}
	// the hop to the Bridge is HTTPS with a pool, never insecure
	if h.startBin != "/usr/local/bin/cloudflared" {
		t.Errorf("bin %q", h.startBin)
	}
	want := tunnelArgs("127.0.0.1", "8443", filepath.Join(dir, "origin.crt"))
	if strings.Join(h.startArgs, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("args %q", h.startArgs)
	}
	for _, a := range h.startArgs {
		if strings.HasPrefix(a, "http://") || strings.Contains(a, "no-tls-verify") {
			t.Errorf("an insecure origin argument: %q", a)
		}
	}
	if strings.Contains(strings.Join(h.startEnv, "\n"), "CIRAK_") || strings.Contains(strings.Join(h.startEnv, "\n"), "OPENCODE_") {
		t.Errorf("the tunnel inherited the Bridge environment: %q", h.startEnv)
	}
	// the written config is a valid remote config: config check is clean
	var buf bytes.Buffer
	if code := runConfig([]string{"check", "--config", h.cfgPath}, func(k string) string {
		if k == "HOME" {
			return h.home
		}
		return ""
	}, []string{"HOME=" + h.home}, os.Geteuid(), &buf, &buf); code != 0 {
		t.Fatalf("config check exit %d:\n%s", code, buf.String())
	}
	// everything else of the old config is kept, and a backup of it exists
	for _, key := range []string{"acl", "writer", "limits", "harness", "token"} {
		if cfg[key] == nil {
			t.Errorf("the key %s was lost", key)
		}
	}
	matches, _ := filepath.Glob(h.cfgPath + ".bak-*")
	if len(matches) != 1 {
		t.Fatalf("backups: %v", matches)
	}
	if b, _ := os.ReadFile(matches[0]); string(b) != oldCfg {
		t.Error("the backup is not the old config")
	}
	if st, _ := os.Stat(h.cfgPath); st.Mode().Perm() != 0o600 {
		t.Errorf("config mode %v", st.Mode().Perm())
	}
	if l := h.leaks(); len(l) != 0 {
		t.Fatalf("the token leaked into an output, the config, the tunnel argv or its environment:\n%v", l)
	}
}

func TestConnectTunnelRestartsTheBridgeAfterTheGuardAndTheConfigWrite(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	rec := &configSnapshotRunner{orderedRunner: &orderedRunner{fakeServiceRunner: h.runner, h: h}, h: h}
	d := h.deps()
	d.svc.runner = rec
	done := make(chan int, 1)
	go func() { done <- runConnect([]string{"--tunnel", "cloudflared"}, d) }()
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	h.cancel()
	if code := h.await(done); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") || !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Fatalf("no restart: %+v", h.runner.calls)
	}
	if !strings.Contains(rec.atStop, "calm-river-7") || !strings.Contains(rec.atStart, "calm-river-7") {
		t.Errorf("the new config must be in place before the Bridge is stopped and started:\nat stop: %s\nat start: %s", rec.atStop, rec.atStart)
	}
	if !rec.stopSawGuard {
		t.Error("the Bridge was stopped before the restart guard asked it")
	}
	if h.probeCall == 0 {
		t.Error("the restart guard never asked the Bridge")
	}
	if hasShell(h.runner.calls) {
		t.Errorf("a shell ran: %+v", h.runner.calls)
	}
}

type configSnapshotRunner struct {
	*orderedRunner
	h               *connectHarness
	atStop, atStart string
	stopSawGuard    bool
}

func (r *configSnapshotRunner) Run(ctx context.Context, name string, args ...string) error {
	joined := strings.Join(args, " ")
	if name == "systemctl" && joined == "--user stop cirak.service" {
		r.atStop = r.h.configBytes()
		r.stopSawGuard = r.h.probeCall > 0
	}
	if name == "systemctl" && joined == "--user enable --now cirak.service" {
		r.atStart = r.h.configBytes()
	}
	return r.orderedRunner.Run(ctx, name, args...)
}

func TestConnectTunnelRefusesWhileAnExecutionIsInFlightBeforeStartingAnything(t *testing.T) {
	for name, set := range map[string]func(*connectHarness){
		"in flight": func(h *connectHarness) { h.probeN = 2 },
		"unknown":   func(h *connectHarness) { h.probeErr = fmt.Errorf("socket gone") },
		"no socket": func(h *connectHarness) { h.cfg.AdminSocket = "" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newConnectHarness(t)
			h.stdin = "y\n"
			set(h)
			before := h.configBytes()
			if code := h.run("--tunnel", "cloudflared"); code == 0 {
				t.Fatalf("connect continued:\n%s", h.out.String())
			}
			if h.starts != 0 {
				t.Fatal("a tunnel was started although the guard refused")
			}
			if h.configBytes() != before {
				t.Fatal("the config changed although the guard refused")
			}
			if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
				t.Fatal("the Bridge was stopped")
			}
			if !strings.Contains(h.errb.String(), "--force") {
				t.Errorf("the refusal does not name --force: %s", h.errb.String())
			}
		})
	}
}

func TestConnectTunnelForceOverridesTheGuard(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	h.probeN = 3
	done := h.runAsync("--tunnel", "cloudflared", "--force")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	h.cancel()
	if code := h.await(done); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatalf("no stop: %+v", h.runner.calls)
	}
}

func TestConnectTunnelDiscardsAnUnmatchedHostnameAndWritesNothing(t *testing.T) {
	for name, line := range map[string]string{
		"look-alike": "INF |  https://evil.example/x.trycloudflare.com  |",
		"path":       "INF https://calm-river-7.trycloudflare.com/admin",
		"port":       "INF https://calm-river-7.trycloudflare.com:8443",
		"upper-case": "INF https://CALM-RIVER.trycloudflare.com",
		"userinfo":   "INF https://u:p@calm-river-7.trycloudflare.com",
	} {
		t.Run(name, func(t *testing.T) {
			h := newConnectHarness(t)
			h.stdin = "y\n"
			h.script = []string{line}
			before := h.configBytes()
			go func() {
				for h.tunnel() == nil {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(20 * time.Millisecond)
				h.tunnel().die(nil)
			}()
			if code := h.run("--tunnel", "cloudflared"); code == 0 {
				t.Fatalf("connect accepted %q:\n%s", line, h.out.String())
			}
			if h.configBytes() != before {
				t.Fatal("the config was rewritten for an unmatched hostname")
			}
			select {
			case <-h.tunnel().stopped:
			default:
				t.Fatal("the tunnel was left running")
			}
			if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
				t.Fatal("the Bridge was restarted for an unmatched hostname")
			}
		})
	}
}

func TestConnectTunnelTimesOutWithoutAHostnameAndStopsTheTunnel(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	h.script = nil
	h.hostTimeout = 50 * time.Millisecond
	before := h.configBytes()
	if code := h.run("--tunnel", "cloudflared"); code == 0 {
		t.Fatal("connect succeeded without a hostname")
	}
	select {
	case <-h.tunnel().stopped:
	default:
		t.Fatal("the tunnel was left running")
	}
	if h.configBytes() != before {
		t.Fatal("the config changed")
	}
}

func TestConnectTunnelRestoresTheConfigWhenTheCheckIsNotClean(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	h.checkCode = 2
	before := h.configBytes()
	if code := h.run("--tunnel", "cloudflared"); code == 0 {
		t.Fatal("connect succeeded although config check refused")
	}
	if h.configBytes() != before {
		t.Fatalf("the refused config was left in place:\n%s", h.configBytes())
	}
	select {
	case <-h.tunnel().stopped:
	default:
		t.Fatal("the tunnel was left running")
	}
	if h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Fatal("the Bridge was started on a refused config")
	}
}

func TestConnectTunnelPreconditionsRefuseBeforeConsentAndStartNothing(t *testing.T) {
	cases := map[string]func(h *connectHarness){
		"cloudflared missing": func(h *connectHarness) { h.lookErr = fmt.Errorf("not found") },
		"own TLS configured": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) {
				m["server"] = map[string]any{"listen": "127.0.0.1:8443", "tls": map[string]any{"cert_file": "/etc/ssl/b.crt", "key_file": "/etc/ssl/b.key"}}
			})
		},
		"own origin configured": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) {
				m["server"] = map[string]any{"listen": "127.0.0.1:8443", "public_origin": "https://bridge.example.org"}
			})
		},
		"listen on a public address": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) { m["server"] = map[string]any{"listen": "203.0.113.5:8443"} })
		},
		"listen on all interfaces": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) { m["server"] = map[string]any{"listen": "0.0.0.0:8443"} })
		},
		"token expired": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) {
				m["token"] = map[string]any{"file": h.tokenPath, "expires": h.now.Add(-time.Hour).UTC().Format(time.RFC3339)}
			})
		},
		"token deadline too far": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) {
				m["token"] = map[string]any{"file": h.tokenPath, "expires": h.now.Add(200 * time.Hour).UTC().Format(time.RFC3339)}
			})
		},
		"token deadline missing": func(h *connectHarness) {
			h.writeConfig(func(m map[string]any) { m["token"] = map[string]any{"file": h.tokenPath} })
		},
		"token too short": func(h *connectHarness) {
			if err := os.WriteFile(h.tokenPath, []byte("short\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"no config file": func(h *connectHarness) { h.cfg.Path = "" },
	}
	wantMsg := map[string]string{
		"token expired":              "has passed",
		"token deadline too far":     "token.expires is more than",
		"token deadline missing":     "token.expires is not set",
		"token too short":            "shorter than",
		"cloudflared missing":        "was not found in PATH",
		"own TLS configured":         "its own TLS certificate",
		"own origin configured":      "not a quick-tunnel address",
		"listen on all interfaces":   "loopback",
		"listen on a public address": "server.listen",
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			h := newConnectHarness(t)
			h.stdin = "y\n"
			set(h)
			before := h.configBytes()
			if code := h.run("--tunnel", "cloudflared"); code == 0 {
				t.Fatalf("connect continued:\n%s", h.out.String())
			}
			if want := wantMsg[name]; want != "" && !strings.Contains(h.errb.String(), want) {
				t.Errorf("the refusal does not say %q:\n%s", want, h.errb.String())
			}
			if h.starts != 0 || len(h.runner.calls) != 0 {
				t.Fatalf("something started: tunnel %d runner %+v", h.starts, h.runner.calls)
			}
			if strings.Contains(h.out.String(), "Continue with a Cloudflare quick tunnel?") {
				t.Errorf("the consent was asked for a setup that cannot work:\n%s", h.out.String())
			}
			if name != "no config file" && h.configBytes() != before {
				t.Fatal("the config changed")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(h.cfgPath), "origin")); err == nil {
				t.Fatal("an origin certificate was created")
			}
		})
	}
}

func TestConnectTunnelKeepsAnExistingPrincipalAndTheOriginHopStaysLoopback(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	h.writeConfig(func(m map[string]any) {
		m["server"] = map[string]any{"listen": "127.0.0.1:9443", "principal": "alice"}
	})
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	cfg := h.readConfig()
	h.cancel()
	h.await(done)
	server := cfg["server"].(map[string]any)
	if server["principal"] != "alice" || server["listen"] != "127.0.0.1:9443" {
		t.Errorf("server %v", server)
	}
	if h.startArgs[3] != "https://127.0.0.1:9443" {
		t.Errorf("the origin hop is %q", h.startArgs[3])
	}
}

func TestConnectTunnelReportsTheChurnWhenTheAddressChangesAndStops(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	h.tunnel().say("INF |  https://other-name-9.trycloudflare.com  |")
	code := h.await(done)
	if code == 0 {
		t.Fatalf("a changed address ended with success:\n%s", h.out.String())
	}
	out := h.out.String() + h.errb.String()
	for _, want := range []string{"address changed", "remove", "add the connector again", "calm-river-7"} {
		if !strings.Contains(out, want) {
			t.Errorf("the churn report lacks %q:\n%s", want, out)
		}
	}
	select {
	case <-h.tunnel().stopped:
	default:
		t.Fatal("the tunnel was left running")
	}
}

func TestConnectTunnelReportsAnEndedTunnelAsReEntryCost(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	h.tunnel().die(fmt.Errorf("exit status 1"))
	if code := h.await(done); code == 0 {
		t.Fatal("an unexpected tunnel exit ended with success")
	}
	out := h.out.String() + h.errb.String()
	for _, want := range []string{"tunnel ended", "no longer works", "remove the connector"} {
		if !strings.Contains(out, want) {
			t.Errorf("the end report lacks %q:\n%s", want, out)
		}
	}
}

func TestConnectTunnelInterruptStopsTheTunnelAndSaysTheAddressIsGone(t *testing.T) {
	h := newConnectHarness(t)
	h.stdin = "y\n"
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("https://calm-river-7.trycloudflare.com/mcp")
	h.cancel()
	if code := h.await(done); code != 0 {
		t.Fatalf("exit %d", code)
	}
	select {
	case <-h.tunnel().stopped:
	default:
		t.Fatal("the tunnel was left running")
	}
	if !strings.Contains(h.out.String(), "address is gone") {
		t.Errorf("no re-entry note:\n%s", h.out.String())
	}
}

func TestConnectTunnelValuesScreenGolden(t *testing.T) {
	h := newConnectHarness(t)
	h.outTTY = false
	h.stdin = "y\n"
	done := h.runAsync("--tunnel", "cloudflared")
	h.waitOut("Quick tunnel (experimental): the address changes")
	h.cancel()
	h.await(done)
	want := "Connector values (Claude Chat, custom connector):\n" +
		"  URL:     https://calm-river-7.trycloudflare.com/mcp\n" +
		"  Header:  Authorization: Bearer <the contents of " + h.tokenPath + ">\n" +
		"  Token:   not shown (--show-token prints it on a terminal)\n" +
		"Quick tunnel (experimental): the address changes every time the tunnel starts.\n" +
		"Keep this command running: when it ends the address stops working, and the connector must be removed and added again.\n"
	if !strings.Contains(h.out.String(), want) {
		t.Fatalf("golden mismatch:\n--- got\n%s--- want\n%s", h.out.String(), want)
	}
}

func TestConnectRefusesRootAndBadArguments(t *testing.T) {
	h := newConnectHarness(t)
	h.uid = 0
	if code := h.run("--tunnel", "cloudflared"); code == 0 || h.starts != 0 || len(h.runner.calls) != 0 {
		t.Fatalf("root: exit %d, starts %d", code, h.starts)
	}
	if !strings.Contains(h.errb.String(), "root") {
		t.Errorf("no root refusal: %s", h.errb.String())
	}
	h = newConnectHarness(t)
	for _, args := range [][]string{{"--tunnel", "ngrok"}, {"--tunnel", ""}, {"extra"}, {"--no-such-flag"}} {
		if code := h.run(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if h.starts != 0 {
		t.Fatal("a bad argument started a tunnel")
	}
}

func TestConnectHelpLabelsTheTunnelExperimental(t *testing.T) {
	h := newConnectHarness(t)
	if code := h.run("--help"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	help := h.errb.String() + h.out.String()
	for _, want := range []string{"experimental", "--tunnel", "--show-token", "third party"} {
		if !strings.Contains(help, want) {
			t.Errorf("--help lacks %q:\n%s", want, help)
		}
	}
}

func TestConnectSourceNeverNamesAnInsecureTunnelOption(t *testing.T) {
	for _, f := range []string{"connect.go", "connect_tunnel.go", "connect_exec.go", "connect_cert.go", "connect_host.go"} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		for _, banned := range []string{"no-tls-verify", "noTLSVerify", "InsecureSkipVerify", "http-host-header", `"http://127`, "sh\", \"-c", "bash\", \"-c"} {
			if strings.Contains(src, banned) {
				t.Errorf("%s names %q", f, banned)
			}
		}
	}
}

// tokenSection is also guarded on its own: even if an earlier check were lost, the token is not written to a
// standard output that is not a terminal.
func TestTokenSectionNeverPrintsWithoutAnOutputTerminal(t *testing.T) {
	h := newConnectHarness(t)
	h.outTTY = false
	d := h.deps()
	c := &connector{d: d, f: connectFlags{showToken: true}, in: bufio.NewReader(strings.NewReader("y\n"))}
	c.tokenSection(func(k string) string {
		if k == "CIRAK_TOKEN_FILE" {
			return h.tokenPath
		}
		return ""
	})
	if l := h.leaks(); len(l) != 0 {
		t.Fatalf("the token reached a non-terminal:\n%v", l)
	}
	// and showToken itself writes at most once per run
	h.outTTY = true
	c = &connector{d: h.deps(), f: connectFlags{showToken: true}, in: bufio.NewReader(strings.NewReader(""))}
	env := func(k string) string {
		if k == "CIRAK_TOKEN_FILE" {
			return h.tokenPath
		}
		return ""
	}
	c.showToken(env)
	c.showToken(env)
	if n := strings.Count(h.out.String(), harnessToken); n != 1 {
		t.Fatalf("the token was written %d times", n)
	}
}
