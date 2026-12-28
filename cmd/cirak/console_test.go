package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
)

type fakeConsole struct {
	addr    string
	served  chan struct{}
	listens int
	busy    net.Listener // FIX-SECOND-SERVE: Listen binds this one's address again (a gate already running)
}

func (f *fakeConsole) Addr() string { return f.addr }
func (f *fakeConsole) Listen() (net.Listener, error) {
	f.listens++
	if f.busy != nil {
		return net.Listen("tcp", f.busy.Addr().String())
	}
	return net.Listen("tcp", "127.0.0.1:0")
}
func (f *fakeConsole) Serve(ctx context.Context, ln net.Listener) error {
	defer ln.Close()
	close(f.served)
	<-ctx.Done()
	return nil
}

type consoleRig struct {
	deps   consoleDeps
	out    *bytes.Buffer
	errb   *bytes.Buffer
	opened []console.Config
	fake   *fakeConsole
}

func newConsoleRig(t *testing.T, env map[string]string) *consoleRig {
	t.Helper()
	r := &consoleRig{out: &bytes.Buffer{}, errb: &bytes.Buffer{}, fake: &fakeConsole{addr: "10.0.0.2:9443", served: make(chan struct{})}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	home := t.TempDir()
	r.deps = consoleDeps{ctx: ctx, uid: uint32(os.Geteuid()), home: func() (string, error) { return home, nil }, stdout: r.out, stderr: r.errb,
		env: func(k string) string { return env[k] },
		open: func(c console.Config, _ uint32) (consoleServer, error) {
			r.opened = append(r.opened, c)
			return r.fake, nil
		}}
	return r
}

func goodConsoleEnv() map[string]string {
	return map[string]string{
		"CIRAK_CONSOLE_LISTEN": "10.20.30.40:9443", "CIRAK_CONSOLE_TLS_CERT": "/etc/cirak/console.crt", "CIRAK_CONSOLE_TLS_KEY": "/etc/cirak/console.key",
		"CIRAK_CONSOLE_SOCKET": "/run/user/1000/cirak/dashboard.sock", "CIRAK_CONSOLE_HOSTS": "console.example.test",
		"CIRAK_CONSOLE_GATE_SECRET_FILE":   "/etc/cirak/console-gate.secret",
		"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"maintainer-decoy","email":"maintainer@example.test"}]`,
	}
}

// boundedCtx ends by itself: a refusal test must fail, not hang, when a mutant lets the gate start serving.
func boundedCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// started waits (never forever) for the fake gate to start serving.
func (r *consoleRig) started(t *testing.T) bool {
	t.Helper()
	select {
	case <-r.fake.served:
		return true
	case <-time.After(3 * time.Second):
		t.Error("the gate never started serving")
		return false
	}
}

func finished(t *testing.T, done chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(3 * time.Second):
		t.Fatal("runConsole did not return after the context was cancelled")
		return -1
	}
}

func TestConsoleUsageAndUnknownSubcommand(t *testing.T) {
	for _, args := range [][]string{nil, {"run"}, {"serve", "--bogus"}, {"serve", "extra"}} {
		r := newConsoleRig(t, goodConsoleEnv())
		if code := runConsole(args, r.deps); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
		if len(r.opened) != 0 {
			t.Errorf("%v: the gate was opened", args)
		}
	}
}

func TestConsoleServeRefusesEveryGapBeforeOpening(t *testing.T) {
	for _, key := range []string{"CIRAK_CONSOLE_LISTEN", "CIRAK_CONSOLE_TLS_CERT", "CIRAK_CONSOLE_TLS_KEY", "CIRAK_CONSOLE_SOCKET", "CIRAK_CONSOLE_HOSTS",
		"CIRAK_CONSOLE_GATE_SECRET_FILE", "CIRAK_CONSOLE_ALLOWED_IDENTITIES"} {
		env := goodConsoleEnv()
		delete(env, key)
		r := newConsoleRig(t, env)
		r.deps.ctx = boundedCtx(t)
		if code := runConsole([]string{"serve"}, r.deps); code != 1 {
			t.Errorf("without %s: exit %d, want 1", key, code)
		}
		if len(r.opened) != 0 || r.fake.listens != 0 {
			t.Errorf("without %s: the gate was opened or bound", key)
		}
		if !strings.Contains(r.errb.String(), "refusing to start") {
			t.Errorf("without %s: stderr = %q", key, r.errb.String())
		}
	}
	env := goodConsoleEnv()
	env["CIRAK_CONSOLE_ALLOWED_IDENTITIES"] = `[{"user":"a","email":"a@example.test"},{"user":"b","email":"b@example.test"}]`
	r := newConsoleRig(t, env)
	r.deps.ctx = boundedCtx(t)
	if code := runConsole([]string{"serve"}, r.deps); code != 1 || len(r.opened) != 0 {
		t.Errorf("two identities: exit %d opened %d", code, len(r.opened))
	}
}

func TestConsoleServeRunsUntilCancelled(t *testing.T) {
	r := newConsoleRig(t, goodConsoleEnv())
	ctx, cancel := context.WithCancel(r.deps.ctx)
	r.deps.ctx = ctx
	done := make(chan int, 1)
	go func() { done <- runConsole([]string{"serve"}, r.deps) }()
	r.started(t)
	cancel()
	if code := finished(t, done); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, r.errb.String())
	}
	if len(r.opened) != 1 || r.opened[0].Listen != "10.20.30.40:9443" || len(r.opened[0].Hosts) != 1 {
		t.Fatalf("opened = %+v", r.opened)
	}
	if !strings.Contains(r.out.String(), "listening on 10.0.0.2:9443 (TLS only)") {
		t.Errorf("stdout = %q", r.out.String())
	}
}

func TestConsoleReadsTheConfigFileLikeTheDaemon(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "config.json")
	body := `{"console": {"listen": "10.20.30.40:9443", "tls_cert": "/etc/cirak/console.crt", "tls_key": "/etc/cirak/console.key", "socket": "/run/dash.sock",
		"hosts": ["Console.Example.Test"], "gate_secret_file": "/etc/cirak/console-gate.secret", "allowed_identities": "[{\"user\":\"maintainer-decoy\",\"email\":\"maintainer@example.test\"}]"}}`
	if err := os.WriteFile(cfgFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newConsoleRig(t, map[string]string{})
	ctx, cancel := context.WithCancel(r.deps.ctx)
	r.deps.ctx = ctx
	done := make(chan int, 1)
	go func() { done <- runConsole([]string{"serve", "--config", cfgFile}, r.deps) }()
	r.started(t)
	cancel()
	if code := finished(t, done); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, r.errb.String())
	}
	if len(r.opened) != 1 || r.opened[0].Hosts[0] != "console.example.test" || r.opened[0].Socket != "/run/dash.sock" {
		t.Fatalf("opened = %+v", r.opened)
	}
}

func TestConsoleNeverPrintsASecretOrAnIdentity(t *testing.T) {
	env := goodConsoleEnv()
	env["CIRAK_CONSOLE_GATE_SECRET_FILE"] = "relative-secret-path"
	r := newConsoleRig(t, env)
	r.deps.ctx = boundedCtx(t)
	_ = runConsole([]string{"serve"}, r.deps)
	all := r.out.String() + r.errb.String()
	for _, banned := range []string{"maintainer-decoy", "maintainer@example.test"} {
		if strings.Contains(all, banned) {
			t.Errorf("output contains the identity %q: %q", banned, all)
		}
	}
}

func TestConsoleIsInTheCommandList(t *testing.T) {
	var b bytes.Buffer
	printUsage(&b)
	if !strings.Contains(b.String(), "cirak console serve") {
		t.Fatalf("the command list lacks `cirak console serve`:\n%s", b.String())
	}
}
