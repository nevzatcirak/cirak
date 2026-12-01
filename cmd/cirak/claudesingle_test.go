//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ADR-021 A1 slice S1 tests: a fake claude and a fake opencode are shell scripts in a temp directory; no test
// touches the real CLI, a login, the network or the real HOME.

// fakeUID is the caller of the single-user rules: the suite's own uid when it is not root (the fake files are then
// owned by it, as in CI), else 1000 (the files are owned by root, which the rules accept). Never 0: uid 0 means
// "not offered to root".
var fakeUID = func() int {
	if u := os.Geteuid(); u != 0 {
		return u
	}
	return 1000
}()

type fakeSpec struct {
	version     string
	versionExit int
	auth        string
	authExit    int
}

func goodSpec() fakeSpec {
	return fakeSpec{version: "2.1.325 (Claude Code)", auth: `{"loggedIn":true,"authMethod":"claude.ai"}`}
}

// writeFake makes a claude-shaped script that records its argv and environment in rec.
func writeFake(t *testing.T, dir, name, rec string, s fakeSpec) string {
	t.Helper()
	body := "#!/bin/sh\n" +
		"{ printf 'ARGV %s\\n' \"$*\"; env; } >> '" + rec + "'\n" +
		"case \"$1\" in\n" +
		"--version) printf '%s\\n' '" + s.version + "'; exit " + strconv.Itoa(s.versionExit) + ";;\n" +
		"auth) printf '%s' '" + s.auth + "'; exit " + strconv.Itoa(s.authExit) + ";;\n" +
		"esac\nexit 3\n"
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

type csFixture struct {
	home, bin, rec string
}

func newCSFixture(t *testing.T) csFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := csFixture{home: filepath.Join(base, "home"), bin: filepath.Join(base, "bin"), rec: filepath.Join(base, "rec.txt")}
	for _, d := range []string{f.home, f.bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f csFixture) probe(script string) claudeProbe {
	return claudeProbe{
		uid:      fakeUID,
		home:     func() (string, error) { return f.home, nil },
		lookPath: func(string) (string, error) { return script, nil },
		run:      execFixed,
	}
}

func (f csFixture) recorded(t *testing.T) string {
	b, _ := os.ReadFile(f.rec)
	return string(b)
}

func TestDetectFoundAndSummaryGolden(t *testing.T) {
	f := newCSFixture(t)
	p := f.probe(writeFake(t, f.bin, "claude", f.rec, goodSpec()))
	got := p.detect(context.Background())
	if !got.Ready || got.Version != "2.1.325" || got.Auth != "claude.ai" || got.Path != filepath.Join(f.bin, "claude") {
		t.Fatalf("finding = %+v", got)
	}
	if want := "2.1.325 (pinned), logged in as claude.ai, sessions admitted by root"; got.summary(true) != want {
		t.Errorf("pinned summary = %q, want %q", got.summary(true), want)
	}
	if want := "2.1.325 found, logged in as claude.ai; not enabled until the D41 canary evidence exists (cirak init --claude enables it now)"; got.summary(false) != want {
		t.Errorf("pre-canary summary = %q, want %q", got.summary(false), want)
	}
	rec := f.recorded(t)
	if !strings.Contains(rec, "ARGV --version\n") || !strings.Contains(rec, "ARGV auth status\n") {
		t.Errorf("the probes must be exactly `--version` and `auth status`:\n%s", rec)
	}
}

func TestDetectNotReadyCases(t *testing.T) {
	cases := []struct {
		name    string
		spec    fakeSpec
		want    string
		version string
	}{
		{"not logged in", fakeSpec{version: "2.1.325", auth: `{"loggedIn":false,"authMethod":"none"}`, authExit: 1}, "not logged in (run claude to log in)", "2.1.325"},
		{"auth status missing", fakeSpec{version: "2.1.325", auth: `unknown command`, authExit: 1}, "login status UNVERIFIED", "2.1.325"},
		{"json unparsable", fakeSpec{version: "2.1.325", auth: `ok`, authExit: 0}, "logged in (method unknown)", "2.1.325"},
		{"api key", fakeSpec{version: "2.1.325", auth: `{"authMethod":"api_key"}`, authExit: 0}, "logged in with api_key, not a subscription login; not enabled", "2.1.325"},
		{"method outside the enum", fakeSpec{version: "2.1.325", auth: `{"authMethod":"EVIL-<b>"}`, authExit: 0}, "logged in (method unknown)", "2.1.325"},
		{"version unparseable", fakeSpec{version: "banana", auth: `{"authMethod":"claude.ai"}`}, "version unreadable", ""},
		{"launcher needs PATH", fakeSpec{version: "env: node: not found", versionExit: 7, auth: `{}`}, "version unreadable", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCSFixture(t)
			got := f.probe(writeFake(t, f.bin, "claude", f.rec, c.spec)).detect(context.Background())
			if got.Ready || got.Reason != c.want || got.Version != c.version {
				t.Fatalf("finding = %+v, want reason %q version %q", got, c.want, c.version)
			}
			if !strings.Contains(got.summary(true), c.want) || !strings.Contains(got.summary(true), "Claude Code is not set up") {
				t.Errorf("summary = %q", got.summary(true))
			}
			if strings.Contains(got.summary(true)+got.summary(false), "EVIL") {
				t.Error("the CLI output must never be echoed")
			}
		})
	}
}

func TestDetectLauncherNeedingADirectoryOutsideThePath(t *testing.T) {
	f := newCSFixture(t)
	script := writeFake(t, f.bin, "claude", f.rec, fakeSpec{version: "x", versionExit: 7})
	p := f.probe(script)
	p.run = func(ctx context.Context, path string, args, env []string) ([]byte, int, error) { return nil, 127, nil }
	got := p.detect(context.Background())
	if got.Ready || got.Reason != "the launcher needs a directory outside the fixed PATH" {
		t.Fatalf("finding = %+v", got)
	}
}

func TestDetectRunFailureIsUnverifiedNotBlocking(t *testing.T) {
	f := newCSFixture(t)
	script := writeFake(t, f.bin, "claude", f.rec, goodSpec())
	p := f.probe(script)
	n := 0
	p.run = func(ctx context.Context, path string, args, env []string) ([]byte, int, error) {
		n++
		if args[0] == "auth" {
			return nil, -1, errors.New("timeout")
		}
		return []byte("2.1.325\n"), 0, nil
	}
	got := p.detect(context.Background())
	if got.Ready || got.Reason != "login status UNVERIFIED" || n != 2 {
		t.Fatalf("finding = %+v, calls %d", got, n)
	}
}

func TestDetectNotFoundAndRoot(t *testing.T) {
	f := newCSFixture(t)
	p := f.probe("")
	p.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if got := p.detect(context.Background()); got.Ready || got.Reason != "not found on PATH" || got.summary(true) != "not found on PATH; Claude Code is not set up" {
		t.Fatalf("finding = %+v", got)
	}
	script := writeFake(t, f.bin, "claude", f.rec, goodSpec())
	r := f.probe(script)
	r.uid = 0
	if got := r.detect(context.Background()); got.Ready || got.Reason != "single-user Claude mode is not offered to root" {
		t.Fatalf("root finding = %+v", got)
	}
	if rec := f.recorded(t); rec != "" {
		t.Errorf("root must not run the CLI at all:\n%s", rec)
	}
}

func TestDetectRefusesAnUntrustedBinary(t *testing.T) {
	cases := map[string]func(t *testing.T, f csFixture, script string){
		"group writable": func(t *testing.T, f csFixture, script string) { _ = os.Chmod(script, 0o775) },
		"world writable": func(t *testing.T, f csFixture, script string) { _ = os.Chmod(script, 0o757) },
		"directory group writable": func(t *testing.T, f csFixture, script string) {
			_ = os.Chmod(f.bin, 0o770)
		},
		"owned by another user": func(t *testing.T, f csFixture, script string) {
			old := claudeFileOwner
			claudeFileOwner = func(os.FileInfo) (uint32, bool) { return 4242, true }
			t.Cleanup(func() { claudeFileOwner = old })
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCSFixture(t)
			script := writeFake(t, f.bin, "claude", f.rec, goodSpec())
			mutate(t, f, script)
			got := f.probe(script).detect(context.Background())
			if got.Ready || !strings.HasPrefix(got.Reason, "the claude launcher is not trusted") {
				t.Fatalf("finding = %+v", got)
			}
			if rec := f.recorded(t); rec != "" {
				t.Errorf("an untrusted binary must never be executed:\n%s", rec)
			}
		})
	}
}

func TestDetectResolvesASymlinkedLauncherOnce(t *testing.T) {
	f := newCSFixture(t)
	script := writeFake(t, f.bin, "claude-real", f.rec, goodSpec())
	link := filepath.Join(f.bin, "claude")
	if err := os.Symlink(script, link); err != nil {
		t.Fatal(err)
	}
	got := f.probe(link).detect(context.Background())
	if !got.Ready || got.Path != script {
		t.Fatalf("the pinned path must be the resolved file %s, got %+v", script, got)
	}
}

func TestDetectScrubbedEnvironmentAndNoCredentialFileOpen(t *testing.T) {
	f := newCSFixture(t)
	t.Setenv("ANTHROPIC_API_KEY", "decoy-api-key-value")
	t.Setenv("CIRAK_TOKEN", "decoy-token-value")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "decoy-password-value")
	// the recorded-open sentinel: a FIFO whose open for reading is observed by a blocked writer
	if err := os.MkdirAll(filepath.Join(f.home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(f.home, ".claude", ".credentials.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	opened := make(chan struct{})
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0) // blocks until a reader opens it
		if err == nil {
			w.Close()
		}
		close(opened)
	}()
	script := writeFake(t, f.bin, "claude", f.rec, goodSpec())
	if got := f.probe(script).detect(context.Background()); !got.Ready {
		t.Fatalf("finding = %+v", got)
	}
	_ = claudeAccountWarning(f.home)
	select {
	case <-opened:
		t.Fatal("detection opened a file under ~/.claude")
	case <-time.After(300 * time.Millisecond):
	}
	if r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil { // release the sentinel goroutine
		r.Close()
	}
	rec := f.recorded(t)
	for _, bad := range []string{"decoy-api-key-value", "decoy-token-value", "decoy-password-value", "ANTHROPIC_", "CIRAK_", "OPENCODE_"} {
		if strings.Contains(rec, bad) {
			t.Errorf("the child environment carries %q:\n%s", bad, rec)
		}
	}
	if !strings.Contains(rec, "HOME="+f.home+"\n") || !strings.Contains(rec, "PATH=/usr/local/bin:/usr/bin:/bin\n") {
		t.Errorf("HOME and the fixed PATH are expected:\n%s", rec)
	}
}

func TestParseOpenCodePaths(t *testing.T) {
	out := []byte("home      /home/u\n" +
		"data      /home/u/.local/share/opencode\n" +
		"config:   /home/u/.config/opencode\n" +
		"cache     /home/u/.cache/opencode\n" +
		"state     /home/u/.local/state/opencode\n" +
		"log       /home/u/.local/share/opencode/log\n" +
		"db        /home/u/.local/share/opencode/opencode.db\n" +
		"repos     /home/u/.config/*\n" +
		"tmp       relative/dir\n" +
		"bin       /home/u//double\n" +
		"other     /home/u/not-a-label-path\n" +
		"config    /home/u/.config/opencode\n" + // duplicate
		"db        /home/u/x\x01y\n" + // control character
		"cache     /home/u/dir[1]\n" +
		"data      /home/u/dir{a,b}\n" +
		"root      /\n" +
		"junk line without a path\n")
	want := []string{
		"/home/u/.local/share/opencode", "/home/u/.config/opencode", // only the credential-bearing labels: data, config, state, db
		"/home/u/.local/state/opencode", "/home/u/.local/share/opencode/opencode.db",
	}
	got := parseOpenCodePaths(out, "/home/u")
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("paths:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestParseOpenCodePathsDropsTheHomeAndItsAncestors(t *testing.T) {
	out := []byte("data /home/u\nconfig /home\nstate /\ndb /home/u/.local/share/opencode/opencode.db\n")
	got := parseOpenCodePaths(out, "/home/u")
	if strings.Join(got, ",") != "/home/u/.local/share/opencode/opencode.db" {
		t.Fatalf("got %v: the home and its ancestors must never become deny entries", got)
	}
}

func TestOpenCodeDenyPaths(t *testing.T) {
	f := newCSFixture(t)
	defaults := []string{filepath.Join(f.home, ".config/opencode"), filepath.Join(f.home, ".local/share/opencode"), filepath.Join(f.home, ".local/state/opencode")}
	mk := func(body string) string {
		p := filepath.Join(f.bin, "opencode")
		script := "#!/bin/sh\nprintf 'ARGV %s\\n' \"$*\" >> '" + f.rec + "'\nprintf '%s\\n' '" + body + "'\n"
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, 0o755)
		return p
	}
	t.Run("command absent: the V2 defaults", func(t *testing.T) {
		p := f.probe("")
		p.lookPath = func(string) (string, error) { return "", errors.New("not found") }
		got, fromCmd := p.openCodeDenyPaths(context.Background())
		if fromCmd || strings.Join(got, ",") != strings.Join(defaults, ",") {
			t.Fatalf("got %v %v", got, fromCmd)
		}
	})
	t.Run("command parsed", func(t *testing.T) {
		script := mk("data " + f.home + "/odata\nconfig " + f.home + "/ocfg\nstate relative\nlog " + f.home + "/*")
		got, fromCmd := f.probe(script).openCodeDenyPaths(context.Background())
		if !fromCmd || strings.Join(got, ",") != f.home+"/odata,"+f.home+"/ocfg,"+strings.Join(defaults, ",") {
			t.Fatalf("got %v %v", got, fromCmd)
		}
		if rec := f.recorded(t); !strings.Contains(rec, "ARGV debug paths\n") {
			t.Errorf("argv must be exactly `debug paths`:\n%s", rec)
		}
	})
	t.Run("no valid path: the defaults", func(t *testing.T) {
		script := mk("data relative\nlog /h/*")
		got, fromCmd := f.probe(script).openCodeDenyPaths(context.Background())
		if fromCmd || strings.Join(got, ",") != strings.Join(defaults, ",") {
			t.Fatalf("got %v %v", got, fromCmd)
		}
	})
	t.Run("an untrusted opencode is never run (#707 P3-7)", func(t *testing.T) {
		script := mk("data " + f.home + "/odata")
		_ = os.Chmod(script, 0o775)
		_ = os.Remove(f.rec)
		got, fromCmd := f.probe(script).openCodeDenyPaths(context.Background())
		if fromCmd || strings.Join(got, ",") != strings.Join(defaults, ",") {
			t.Fatalf("got %v %v", got, fromCmd)
		}
		if rec := f.recorded(t); rec != "" {
			t.Errorf("an untrusted binary was executed:\n%s", rec)
		}
	})
}

func TestClaudeAccountWarningIsStatOnly(t *testing.T) {
	f := newCSFixture(t)
	if got := claudeAccountWarning(f.home); got != "" {
		t.Fatalf("an empty home gives no warning, got %q", got)
	}
	for _, d := range []string{".ssh", ".local/share/opencode"} {
		if err := os.MkdirAll(filepath.Join(f.home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// ~/.aws is a plain FILE: Lstat sees it, anything that opens or lists it would not (stat-only, section 4 item 5)
	if err := os.WriteFile(filepath.Join(f.home, ".aws"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := claudeAccountWarning(f.home)
	for _, want := range []string{"~/.ssh", "~/.aws", "~/.local/share/opencode", "dedicated account"} {
		if !strings.Contains(got, want) {
			t.Errorf("warning %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, f.home) {
		t.Error("the warning names ~ paths, not the real home")
	}
}

var _ = bytes.NewBuffer
