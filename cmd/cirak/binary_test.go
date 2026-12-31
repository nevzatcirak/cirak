package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// builtBinary compiles this package once per test and returns the path. The cirakEnv scan and the
// version subcommand are properties of the real process (an exit code and what it prints), which
// no in-process call proves.
func builtBinary(t *testing.T) string {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on PATH: the binary tests cannot run (a skip is not a pass)")
	}
	out := filepath.Join(t.TempDir(), "cirak")
	cmd := exec.Command(goTool, "build", "-o", out, ".")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
	return out
}

func run(t *testing.T, bin string, env []string, args ...string) (string, int) {
	t.Helper()
	c := exec.Command(bin, args...)
	c.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, env...)
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	err := c.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return buf.String(), code
}

func TestBinaryVersionSubcommand(t *testing.T) {
	bin := builtBinary(t)
	out, code := run(t, bin, nil, "version")
	if code != 0 || !strings.HasPrefix(out, "cirak ") || !strings.Contains(out, "\ngo go") {
		t.Fatalf("exit %d, output %q", code, out)
	}
	if strings.Contains(out, "0.2.0") {
		t.Fatalf("the old hard-coded version is still printed: %q", out)
	}
	// `version` needs no environment and is not blocked by an environment conflict.
	out2, code2 := run(t, bin, []string{"CIRAK_READ_ONLY=1", "BRIDGE_READ_ONLY=0"}, "version")
	if code2 != 0 || out2 != out {
		t.Fatalf("version with a conflicting environment: exit %d, %q", code2, out2)
	}
}

func TestBinaryRefusesAConflictBeforeAnythingElse(t *testing.T) {
	bin := builtBinary(t)
	// The listen address is free to bind and the token is valid: the only reason to stop is the
	// conflict, and it must stop before the token or any listener is looked at.
	secret := "legacy-secret-value-0123456789abcdef0123456789"
	out, code := run(t, bin, []string{"CIRAK_TOKEN=" + strings.Repeat("n", 40), "BRIDGE_TOKEN=" + secret, "CIRAK_LISTEN=127.0.0.1:0"})
	if code == 0 {
		t.Fatalf("a conflict started the daemon: %q", out)
	}
	if !strings.Contains(out, "BRIDGE_TOKEN and CIRAK_TOKEN are both set with different values") {
		t.Fatalf("the refusal does not name both variables: %q", out)
	}
	if strings.Contains(out, secret) || strings.Contains(out, strings.Repeat("n", 40)) || strings.Contains(out, "listening") {
		t.Fatalf("the refusal printed a value or started listening: %q", out)
	}
	// a conflict in a feature that is off (the dashboard) is found too
	out, code = run(t, bin, []string{"CIRAK_DASHBOARD_ADDR=127.0.0.1:1", "BRIDGE_DASHBOARD_ADDR=127.0.0.1:2"})
	if code == 0 || !strings.Contains(out, "BRIDGE_DASHBOARD_ADDR and CIRAK_DASHBOARD_ADDR") {
		t.Fatalf("exit %d: %q", code, out)
	}
}

// The H5 host keeps its BRIDGE_* drop-in: the legacy name is read, warned about once, and the empty
// BRIDGE_TOKEN= idiom still neutralises an inherited value.
func TestBinaryAcceptsTheLegacyNamesWithOneWarning(t *testing.T) {
	bin := builtBinary(t)
	out, code := run(t, bin, []string{"BRIDGE_TOKEN=short-legacy-token", "BRIDGE_READ_ONLY=1"})
	if code == 0 {
		t.Fatalf("a short token must still refuse: %q", out)
	}
	for _, want := range []string{
		"legacy environment variable BRIDGE_TOKEN is deprecated; set CIRAK_TOKEN instead (not accepted from v0.2.0)",
		"legacy environment variable BRIDGE_READ_ONLY is deprecated; set CIRAK_READ_ONLY instead (not accepted from v0.2.0)",
		"CIRAK_TOKEN must be at least 32 characters",
	} {
		if strings.Count(out, want) != 1 {
			t.Errorf("want exactly one %q in %q", want, out)
		}
	}
	if strings.Contains(out, "short-legacy-token") {
		t.Fatalf("a warning printed a value: %q", out)
	}
	out, _ = run(t, bin, []string{"CIRAK_TOKEN=short-new-token", "BRIDGE_TOKEN="})
	if strings.Contains(out, "deprecated") || !strings.Contains(out, "CIRAK_TOKEN must be at least 32 characters") {
		t.Fatalf("an empty legacy twin must be silent: %q", out)
	}
}

// bootOnce starts the real daemon with the given environment on a free loopback port, waits until
// it answers, checks the 401 realm, stops it with SIGTERM and returns what it logged.
func bootOnce(t *testing.T, bin string, env []string) string {
	t.Helper()
	return bootOnceArgs(t, bin, env)
}

// bootOnceArgs is bootOnce with command-line arguments.
func bootOnceArgs(t *testing.T, bin string, env []string, args ...string) string {
	t.Helper()
	var log string
	onFreeAddr(t, func(addr string) (string, bool) { // FLAKY-5: a port taken before the daemon listened is tried again, see freeaddr_test.go
		var ended bool
		log, ended = bootAttempt(t, bin, env, args, addr)
		return log, ended
	})
	return log
}

// bootAttempt is one start of bootOnceArgs on addr; true when the daemon ended before it listened (its output is returned).
func bootAttempt(t *testing.T, bin string, env []string, args []string, addr string) (string, bool) {
	t.Helper()
	c := exec.Command(bin, args...)
	c.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "OPENCODE_URL=http://127.0.0.1:1"}, env...)
	c.Env = append(c.Env, listenEnv(env, addr)...)
	var buf lockedBuffer
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	t.Cleanup(func() { _ = c.Process.Kill() })
	deadline := time.Now().Add(10 * time.Second)
	var resp *http.Response
	for time.Now().Before(deadline) {
		select {
		case <-done:
			return buf.String(), true
		default:
		}
		if !strings.Contains(buf.String(), "Bridge listening on "+addr+" ") { // the daemon's own word that it listens, not another program's answer on a port that was taken
			time.Sleep(20 * time.Millisecond)
			continue
		}
		r, err := http.Post("http://"+addr+"/mcp", "application/json", strings.NewReader("{}"))
		if err == nil {
			resp = r
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if resp == nil {
		t.Fatalf("the daemon never answered on %s\n%s", addr, buf.String())
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != `Bearer realm="cirak"` {
		t.Fatalf("unauthenticated request: %d %q (want 401 with realm cirak)", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	_ = c.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("no clean stop on SIGTERM\n%s", buf.String())
	}
	return buf.String(), false
}

// listenEnv adds the listen address under the prefix the other variables use, so the same helper
// boots a legacy-only environment and a new-only one.
func listenEnv(env []string, addr string) []string {
	for _, e := range env {
		if strings.HasPrefix(e, "BRIDGE_") {
			return []string{"BRIDGE_LISTEN=" + addr}
		}
	}
	return []string{"CIRAK_LISTEN=" + addr}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// ADR-026 section 2.5: the live H5 host keeps its BRIDGE_* drop-in and must keep working. A
// legacy-only environment (the H5 shape: token, roots, sessions, read-only, an empty
// BRIDGE_TOKEN_FILE neutraliser) boots, listens, answers, warns once per variable and prints no value.
func TestBinaryBootsOnTheLegacyH5Environment(t *testing.T) {
	bin := builtBinary(t)
	root := t.TempDir()
	token := "h5-legacy-token-0123456789abcdef0123456789abcdef"
	log := bootOnce(t, bin, []string{
		"BRIDGE_TOKEN=" + token, "BRIDGE_ALLOWED_ROOTS=" + root, "BRIDGE_ALLOWED_SESSIONS=ses_h5", "BRIDGE_READ_ONLY=1",
		"BRIDGE_TOKEN_FILE=", "BRIDGE_DASHBOARD_ADDR=", "BRIDGE_TOKEN_MAX_LIFETIME=24h",
	})
	for _, name := range []string{"TOKEN", "ALLOWED_ROOTS", "ALLOWED_SESSIONS", "READ_ONLY", "LISTEN", "TOKEN_MAX_LIFETIME"} {
		want := "legacy environment variable BRIDGE_" + name + " is deprecated; set CIRAK_" + name + " instead (not accepted from v0.2.0)"
		if strings.Count(log, want) != 1 {
			t.Errorf("want exactly one warning for BRIDGE_%s, log:\n%s", name, log)
		}
	}
	if strings.Count(log, "is deprecated") != 6 {
		t.Errorf("an empty legacy variable must stay silent; log:\n%s", log)
	}
	if strings.Contains(log, token) || strings.Contains(log, root) {
		t.Errorf("a value reached the log:\n%s", log)
	}
}

func TestBinaryBootsOnTheNewEnvironmentWithoutWarnings(t *testing.T) {
	bin := builtBinary(t)
	log := bootOnce(t, bin, []string{
		"CIRAK_TOKEN=" + strings.Repeat("n", 40), "CIRAK_ALLOWED_ROOTS=" + t.TempDir(), "CIRAK_ALLOWED_SESSIONS=ses_h5", "CIRAK_READ_ONLY=1",
	})
	if strings.Contains(log, "deprecated") || !strings.Contains(log, "Bridge listening on") {
		t.Fatalf("log:\n%s", log)
	}
}

// ---- ADR-027 S1: the config layer, as the real process ----

// configEnv is the minimum environment of a daemon whose settings come from a config file.
func configBoot(t *testing.T) (dir, cfg string) {
	t.Helper()
	dir = privDir(t)
	tok := filepath.Join(dir, "token")
	writeFile(t, tok, strings.Repeat("c", 48)+"\n", 0o600)
	ws := filepath.Join(dir, "ws")
	if err := os.Mkdir(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg = filepath.Join(dir, "config.json")
	writeFile(t, cfg, `{"server":{"read_only":true},"token":{"file":"`+tok+`","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["`+ws+`"],"sessions":["ses_cfg"]}}`, 0o600)
	return dir, cfg
}

// The daemon starts from a config file alone (the file holds the token reference, the ACL and a local
// deadline), logs the path in use, and listens in local mode: TOKEN_EXPIRES alone did not make it remote.
func TestBinaryBootsFromAConfigFile(t *testing.T) {
	bin := builtBinary(t)
	_, cfg := configBoot(t)
	log := bootOnceArgs(t, bin, nil, "--config", cfg)
	if !strings.Contains(log, "config: using "+cfg) || !strings.Contains(log, "Bridge listening on") {
		t.Fatalf("log:\n%s", log)
	}
	if strings.Contains(log, "deprecated") || strings.Contains(log, "remote token lifetime") {
		t.Fatalf("a local config started in remote mode or warned:\n%s", log)
	}
	// the same file through CIRAK_CONFIG and with the optional "serve" word
	if log := bootOnceArgs(t, bin, []string{"CIRAK_CONFIG=" + cfg}, "serve"); !strings.Contains(log, "config: using "+cfg) {
		t.Fatalf("log:\n%s", log)
	}
}

// With no file at all the daemon logs that it reads the environment only (today's behaviour).
func TestBinaryWithoutAFileSaysEnvironmentOnly(t *testing.T) {
	bin := builtBinary(t)
	log := bootOnce(t, bin, []string{"CIRAK_TOKEN=" + strings.Repeat("n", 40), "CIRAK_ALLOWED_ROOTS=" + t.TempDir(), "CIRAK_ALLOWED_SESSIONS=ses_h5", "CIRAK_READ_ONLY=1"})
	if !strings.Contains(log, "config: no config file (environment only)") {
		t.Fatalf("log:\n%s", log)
	}
}

// A differing environment/file pair stops the start before any listener, naming the key and the variable.
func TestBinaryRefusesADifferingEnvironmentAndFile(t *testing.T) {
	bin := builtBinary(t)
	_, cfg := configBoot(t)
	out, code := run(t, bin, []string{"BRIDGE_READ_ONLY=0", "CIRAK_LISTEN=127.0.0.1:0"}, "--config", cfg)
	if code == 0 || !strings.Contains(out, "server.read_only") || !strings.Contains(out, "CIRAK_READ_ONLY") || strings.Contains(out, "listening") {
		t.Fatalf("exit %d: %q", code, out)
	}
	// a passed local deadline warns exactly once and still starts
	dir2, cfg2 := configBoot(t)
	b, _ := os.ReadFile(cfg2)
	writeFile(t, cfg2, strings.Replace(string(b), "2099-01-01T00:00:00Z", "2001-01-01T00:00:00Z", 1), 0o600)
	log := bootOnceArgs(t, bin, nil, "--config", cfg2)
	if strings.Count(log, "CIRAK_TOKEN_EXPIRES has passed") != 1 || strings.Contains(withoutDir(log, dir2), "2001") {
		t.Fatalf("log:\n%s", log)
	}
	// a bad flag is a usage error and never starts
	out, code = run(t, bin, nil, "--nope")
	if code != 2 || strings.Contains(out, "listening") {
		t.Fatalf("exit %d: %q", code, out)
	}
	if out, code = run(t, bin, nil, "--config", filepath.Join(t.TempDir(), "missing.json")); code == 0 || !strings.Contains(out, "does not exist") {
		t.Fatalf("a missing --config: exit %d: %q", code, out)
	}
}

func TestBinaryConfigCheck(t *testing.T) {
	bin := builtBinary(t)
	dir, cfg := configBoot(t)
	out, code := run(t, bin, nil, "config", "check", "--config", cfg)
	if code != 0 || !strings.Contains(out, "result: clean") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if strings.Contains(out, strings.Repeat("c", 48)) {
		t.Fatalf("the token leaked:\n%s", out)
	}
	if err := os.Chmod(cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code = run(t, bin, nil, "config", "check", "--config", cfg); code != 2 || !strings.Contains(out, "mode 0600") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if out, code = run(t, bin, []string{"BRIDGE_TOKEN=x", "CIRAK_TOKEN=y"}, "config", "check", "--config", filepath.Join(dir, "none")); code != 2 || !strings.Contains(out, "BRIDGE_TOKEN and CIRAK_TOKEN") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if _, code = run(t, bin, nil, "config"); code != 2 {
		t.Fatalf("exit %d", code)
	}
}

// ---- ADR-027 S2: cirak init, as the real process ----

// The config that `cirak init --yes` writes is the config the daemon starts from: init, then config check,
// then a real start on a free port. The OpenCode URL is a closed port, never the real :4096.
func TestBinaryInitWritesAConfigTheDaemonStartsFrom(t *testing.T) {
	bin := builtBinary(t)
	var buf *lockedBuffer
	var cfg, token string
	var status int
	onFreeAddr(t, func(addr string) (string, bool) { // FLAKY-5: init writes the address; a port taken before the daemon listened is tried again from a new init, see freeaddr_test.go
		base := privDir(t)
		ws := filepath.Join(base, "ws")
		if err := os.Mkdir(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		var tok string
		cfg, tok = filepath.Join(base, "cfg", "config.json"), filepath.Join(base, "cfg", "token")
		env := []string{"XDG_STATE_HOME=" + filepath.Join(base, "state"), "XDG_CONFIG_HOME=" + filepath.Join(base, "xdg")}
		out, code := run(t, bin, env, "init", "--yes", "--root", ws, "--session", "ses_bin", "--token-file", tok, "--config", cfg, "--listen", addr, "--opencode-url", "http://127.0.0.1:1")
		if code != 0 || !strings.Contains(out, "result: clean") || !strings.Contains(out, "OpenCode: not reachable") {
			t.Fatalf("init: exit %d\n%s", code, out)
		}
		token = strings.TrimSpace(readF(t, tok))
		if len(token) != 64 || strings.Contains(out, token) {
			t.Fatalf("token length %d, or it was printed by --yes", len(token))
		}
		if out, code = run(t, bin, nil, "config", "check", "--config", cfg); code != 0 {
			t.Fatalf("config check: exit %d\n%s", code, out)
		}
		c := exec.Command(bin, "--config", cfg)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
		buf = &lockedBuffer{}
		c.Stdout, c.Stderr = buf, buf
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		t.Cleanup(func() { _ = c.Process.Kill() })
		status = 0
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			select {
			case <-done:
				return buf.String(), true
			default:
			}
			if !strings.Contains(buf.String(), "Bridge listening on "+addr+" ") { // the daemon's own word that it listens, not another program's answer on a port that was taken
				continue
			}
			req, _ := http.NewRequest("POST", "http://"+addr+"/mcp", strings.NewReader("{}"))
			if resp, err := http.DefaultClient.Do(req); err == nil {
				status = resp.StatusCode
				resp.Body.Close()
				break
			}
		}
		_ = c.Process.Signal(syscall.SIGTERM)
		<-done
		return "", false
	})
	if status != http.StatusUnauthorized || !strings.Contains(buf.String(), "config: using "+cfg) {
		t.Fatalf("the daemon did not start from the init config (status %d):\n%s", status, buf.String())
	}
	if strings.Contains(buf.String(), token) {
		t.Fatal("the token reached the daemon log")
	}
}

func TestBinaryInitRefusals(t *testing.T) {
	bin := builtBinary(t)
	for _, args := range [][]string{{"init"}, {"init", "--yes"}, {"init", "--remote"}, {"init", "--install-service"}, {"init", "--tls-cert", "/a"}, {"init", "stray"}} {
		out, code := run(t, bin, nil, args...)
		if code != 2 {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
}

// The #526 reproduction as the real process: env -i, dummy values, no daemon.
func TestBinaryPrintEffectiveRedactsCredentials(t *testing.T) {
	bin := builtBinary(t)
	ws := t.TempDir()
	out, _ := run(t, bin, []string{
		"CIRAK_TOKEN=" + strings.Repeat("d", 44), "CIRAK_ALLOWED_ROOTS=" + ws, "CIRAK_ALLOWED_SESSIONS=ses_x", "CIRAK_READ_ONLY=1",
		"OPENCODE_URL=http://leakuser:LEAKPASSWORD@127.0.0.1:4096", "CIRAK_PUBLIC_ORIGIN=https://orig:ORIGPW@x.example", "CIRAK_PRINCIPAL=bob\nINJECTED line",
	}, "config", "check", "--print-effective")
	for _, leak := range []string{"leakuser", "LEAKPASSWORD", "ORIGPW"} {
		if strings.Contains(out, leak) {
			t.Errorf("the output contains %q:\n%s", leak, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "INJECTED") {
			t.Errorf("forged line %q", line)
		}
	}
}

// ---- ADR-027 S3: cirak doctor, as the real process ----

// init writes a config, the real daemon starts from it, and `cirak doctor --smoke` talks to that daemon: an
// initialize and a tools/list, 12 tools with the default relay. OpenCode is a loopback test server of this test.
func TestBinaryDoctorSmokeAgainstTheRealDaemon(t *testing.T) {
	bin := builtBinary(t)
	oc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/session" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer oc.Close()
	var buf *lockedBuffer
	var out, token string
	var code int
	onFreeAddr(t, func(addr string) (string, bool) { // FLAKY-5: init writes the address; a port taken before the daemon listened is tried again from a new init, see freeaddr_test.go
		base := privDir(t)
		ws := filepath.Join(base, "ws")
		if err := os.Mkdir(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg, tok := filepath.Join(base, "cfg", "config.json"), filepath.Join(base, "cfg", "token")
		env := []string{"XDG_STATE_HOME=" + filepath.Join(base, "state")}
		if out, code := run(t, bin, env, "init", "--yes", "--root", ws, "--session", "ses_bin", "--token-file", tok, "--config", cfg, "--listen", addr, "--opencode-url", oc.URL); code != 0 {
			t.Fatalf("init: exit %d\n%s", code, out)
		}
		// before the daemon runs: a warning (nothing listens), and --smoke says no answer, never a failure
		out, code = run(t, bin, nil, "doctor", "--config", cfg, "--smoke")
		if code != 1 || !strings.Contains(out, "nothing is listening on "+addr) || !strings.Contains(out, "smoke: no answer from") {
			t.Fatalf("doctor before the start: exit %d\n%s", code, out)
		}
		c := exec.Command(bin, "--config", cfg)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
		buf = &lockedBuffer{}
		c.Stdout, c.Stderr = buf, buf
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		t.Cleanup(func() { _ = c.Process.Kill() })
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-done:
				return buf.String(), true
			default:
			}
			if strings.Contains(buf.String(), "Bridge listening on "+addr+" ") { // the daemon's own word that it listens, not another program's answer on a port that was taken
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		out, code = run(t, bin, nil, "doctor", "--config", cfg, "--smoke")
		token = strings.TrimSpace(readF(t, tok))
		_ = c.Process.Signal(syscall.SIGTERM)
		<-done
		return "", false
	})
	// ADR-038 Q6 (c): the fake OpenCode server of this test listens under the test's own uid, which is the Bridge's, so the real /proc/net/tcp read of the doctor binary
	// reports exactly the one warning (exit 1) and nothing else; the rest of the report is unchanged.
	if code != 1 || !strings.Contains(out, "smoke: initialize and tools/list answered, 13 tools (13 required by the configuration), no prompt sent") ||
		!strings.Contains(out, "opencode reachable at "+oc.URL) || !strings.Contains(out, "warning  opencode user: the OpenCode server at "+oc.URL+" runs as the Bridge's own user (uid "+strconv.Itoa(os.Getuid())+")") ||
		strings.Count(out, "\nwarning ")+strings.Count(out, "\nUNVERIFIED ")+strings.Count(out, "\nREFUSED ") != 1 || !strings.Contains(out, "result: warnings (exit 1)") {
		t.Fatalf("doctor against the daemon: exit %d\n%s", code, out)
	}
	if strings.Contains(out, token) || strings.Contains(buf.String(), token) {
		t.Fatal("the token reached the doctor output or the daemon log")
	}
}

func TestBinaryDoctorEnvFileAndUsage(t *testing.T) {
	bin := builtBinary(t)
	base := privDir(t)
	ws := filepath.Join(base, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	tokf := filepath.Join(base, "token")
	writeFile(t, tokf, strings.Repeat("e", 48)+"\n", 0o600)
	ef := filepath.Join(base, "unit.env")
	writeFile(t, ef, "CIRAK_TOKEN_FILE="+tokf+"\nCIRAK_ALLOWED_ROOTS="+ws+"\nCIRAK_ALLOWED_SESSIONS=ses_e\nCIRAK_READ_ONLY=1\nOPENCODE_URL=http://127.0.0.1:1\nUNIT_SECRET=ENVFILE-VALUE-CANARY\n", 0o600)
	out, code := run(t, bin, []string{"CIRAK_LISTEN=0.0.0.0:1"}, "doctor", "--env-file", ef)
	if code == 2 || strings.Contains(out, "ENVFILE-VALUE-CANARY") || !strings.Contains(out, "environment source: file") || !strings.Contains(out, "  read: "+ef) {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// the shell's non-loopback listen played no part: the unit file is the source
	if strings.Contains(out, "CIRAK_LISTEN") {
		t.Errorf("the shell's environment leaked into a --env-file run:\n%s", out)
	}
	if _, code := run(t, bin, nil, "doctor", "--nope"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if out, code := run(t, bin, nil, "doctor", "--from-unit", "a b"); code != 2 || !strings.Contains(out, "not a valid unit name") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}
