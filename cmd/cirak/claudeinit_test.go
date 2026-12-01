//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-021 A1 slice S1: the init detection, the summary line and the --claude opt-in. The suite also runs as root, so
// the single-user rules are applied to a fake non-root caller through the claudeEffectiveUID / claudeFileOwner seams.

func useFakeClaudeCaller(t *testing.T) {
	t.Helper()
	uid, owner := claudeEffectiveUID, claudeFileOwner
	claudeEffectiveUID = func(int) int { return fakeUID }
	claudeFileOwner = func(os.FileInfo) (uint32, bool) { return uint32(fakeUID), true }
	t.Cleanup(func() { claudeEffectiveUID, claudeFileOwner = uid, owner })
}

// claudeIH is the init harness with a fake claude on the detection path.
type claudeIH struct {
	*ih
	script string
	rec    string
	extra  func(*initDeps)
}

func newClaudeIH(t *testing.T, spec fakeSpec) *claudeIH {
	t.Helper()
	useFakeClaudeCaller(t)
	h := newIH(t)
	bin := h.dir("fakebin", 0o700)
	c := &claudeIH{ih: h, rec: filepath.Join(h.base, "claude-rec.txt")}
	c.script = writeFake(t, bin, "claude", c.rec, spec)
	if err := os.MkdirAll(filepath.Join(h.base, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := generatedConfigCheck
	generatedConfigCheck = func(rep *report, f serveFlags, getenv func(string) string, environ []string, uid int, pe bool) {
		checkConfigurationHome(rep, f, getenv, environ, uid, pe, func() (string, error) { return filepath.Join(h.base, "home"), nil }, false, nil)
	}
	t.Cleanup(func() { generatedConfigCheck = old })
	return c
}

func (c *claudeIH) deps() initDeps {
	d := c.ih.deps()
	d.claudeLookPath = func(string) (string, error) { return c.script, nil }
	d.claudeRun = execFixed
	if c.extra != nil {
		c.extra(&d)
	}
	return d
}

func (c *claudeIH) init(args ...string) int { return runInit(args, c.deps()) }

func (c *claudeIH) claudeKeys(t *testing.T) *config.File {
	t.Helper()
	f, err := config.Parse([]byte(readF(t, c.cfgPath())))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestInitClaudeOptInWritesTheSingleUserSectionAndPassesTheCheck(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	f := c.claudeKeys(t)
	home := filepath.Join(c.base, "home")
	for k, want := range map[string]string{
		"harness.claude.mode": "single_user", "harness.claude.command": c.script, "harness.claude.versions": "2.1.325",
		"harness.claude.home": home,
		"harness.claude.deny_paths": strings.Join([]string{filepath.Join(home, ".config/opencode"), filepath.Join(home, ".local/share/opencode"),
			filepath.Join(home, ".local/state/opencode")}, string(os.PathListSeparator)),
	} {
		if got := f.EnvForm(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"harness.claude.model", "harness.claude.sessions_file", "harness.claude.history_dir", "harness.claude.path"} {
		if f.Has(k) {
			t.Errorf("%s must not be written (D44 Q3, optional keys)", k)
		}
	}
	if !strings.Contains(c.out.String(), "claude code    2.1.325 (pinned), logged in as claude.ai, sessions admitted by root\n") {
		t.Errorf("the summary line is missing:\n%s", c.out.String())
	}
	if !strings.Contains(c.out.String(), "result: clean") {
		t.Fatalf("init's own check must come out clean:\n%s", c.out.String())
	}
	if strings.Contains(readF(t, c.cfgPath()), "claude.ai") || strings.Contains(c.all(), "decoy") {
		t.Error("nothing of the CLI output goes into the config")
	}
}

func TestInitWithoutTheFlagOnlyReports(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	if code := c.init(c.yesArgs()...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	if c.claudeKeys(t).Has("harness.claude.mode") || c.claudeKeys(t).Has("harness.claude.command") {
		t.Error("the Claude section is written only with --claude (D44 Q1)")
	}
	want := "claude code    2.1.325 found, logged in as claude.ai; not enabled until the D41 canary evidence exists (cirak init --claude enables it now)\n"
	if !strings.Contains(c.out.String(), want) {
		t.Errorf("want the report line %q in:\n%s", want, c.out.String())
	}
}

func TestInitClaudeSummaryLinesAreNeverAnError(t *testing.T) {
	cases := []struct {
		name string
		spec fakeSpec
		want string
	}{
		{"not logged in", fakeSpec{version: "2.1.325", auth: `{"authMethod":"none"}`, authExit: 1}, "not logged in (run claude to log in); Claude Code is not set up"},
		{"auth status missing", fakeSpec{version: "2.1.325", auth: `usage`, authExit: 1}, "login status UNVERIFIED; Claude Code is not set up"},
		{"json unparsable", fakeSpec{version: "2.1.325", auth: `?`, authExit: 0}, "logged in (method unknown); Claude Code is not set up"},
		{"api key", fakeSpec{version: "2.1.325", auth: `{"authMethod":"api_key"}`}, "logged in with api_key, not a subscription login; not enabled; Claude Code is not set up"},
		{"version unparseable", fakeSpec{version: "banana", auth: `{"authMethod":"claude.ai"}`}, "version unreadable; Claude Code is not set up"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newClaudeIH(t, tc.spec)
			if code := c.init(c.yesArgs()...); code != 0 {
				t.Fatalf("a Claude finding must never fail init: exit %d:\n%s", code, c.all())
			}
			if !strings.Contains(c.out.String(), "claude code    "+tc.want+"\n") {
				t.Errorf("want %q in:\n%s", tc.want, c.out.String())
			}
			if c.claudeKeys(t).Has("harness.claude.mode") {
				t.Error("the section is not written")
			}
			// the same finding with --claude: refused, nothing written (an explicit opt-in that cannot be honoured)
			c2 := newClaudeIH(t, tc.spec)
			if code := c2.init(c2.yesArgs("--claude")...); code == 0 || exists(c2.cfgPath()) {
				t.Fatalf("--claude with %s must refuse and write nothing (exit %d):\n%s", tc.name, code, c2.all())
			}
		})
	}
	t.Run("not found", func(t *testing.T) {
		c := newClaudeIH(t, goodSpec())
		c.extra = func(d *initDeps) {
			d.claudeLookPath = func(string) (string, error) { return "", errors.New("no") }
		}
		if code := c.init(c.yesArgs()...); code != 0 || !strings.Contains(c.out.String(), "claude code    not found on PATH; Claude Code is not set up\n") {
			t.Fatalf("exit %d:\n%s", code, c.all())
		}
	})
	t.Run("launcher needs a directory outside the PATH", func(t *testing.T) {
		c := newClaudeIH(t, goodSpec())
		c.extra = func(d *initDeps) {
			d.claudeRun = func(context.Context, string, []string, []string) ([]byte, int, error) { return nil, 127, nil }
		}
		if code := c.init(c.yesArgs()...); code != 0 || !strings.Contains(c.out.String(), "claude code    the launcher needs a directory outside the fixed PATH; Claude Code is not set up\n") {
			t.Fatalf("exit %d:\n%s", code, c.all())
		}
	})
}

func TestInitClaudeRoot(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	claudeEffectiveUID = func(int) int { return 0 }
	if code := c.init(c.yesArgs()...); code != 0 || !strings.Contains(c.out.String(), "claude code    single-user Claude mode is not offered to root\n") {
		t.Fatalf("a root caller is told, never failed (exit %d):\n%s", code, c.all())
	}
	c2 := newClaudeIH(t, goodSpec())
	claudeEffectiveUID = func(int) int { return 0 }
	if code := c2.init(c2.yesArgs("--claude")...); code == 0 || exists(c2.cfgPath()) || !strings.Contains(c2.errb.String(), "not offered to root") {
		t.Fatalf("--claude as root is refused, nothing written (exit %d):\n%s", code, c2.all())
	}
	if rec := readOrEmpty(c2.rec); rec != "" {
		t.Errorf("root must not run the CLI:\n%s", rec)
	}
}

func readOrEmpty(p string) string { b, _ := os.ReadFile(p); return string(b) }

func TestInitClaudeRefusesAnUntrustedBinaryWithoutRunningIt(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	_ = os.Chmod(c.script, 0o775)
	if code := c.init(c.yesArgs("--claude")...); code == 0 || exists(c.cfgPath()) {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	if rec := readOrEmpty(c.rec); rec != "" {
		t.Errorf("a group-writable claude was executed:\n%s", rec)
	}
	if !strings.Contains(c.errb.String(), "not trusted") {
		t.Errorf("the reason must be stated:\n%s", c.errb.String())
	}
}

func TestInitClaudeRefusesOverlappingRootsAndAnotherServiceUser(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	inside := filepath.Join(c.base, "home", ".config", "opencode", "proj")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"--yes", "--root", inside, "--token-file", filepath.Join(c.base, "cfg", "token"), "--config", c.cfgPath(), "--claude"}
	if code := c.init(args...); code == 0 || exists(c.cfgPath()) || !strings.Contains(c.errb.String(), "overlaps a protected path") {
		t.Fatalf("a root inside an OpenCode directory is refused (exit %d):\n%s", code, c.all())
	}
	c2 := newClaudeIH(t, goodSpec())
	c2.svcUID = 77
	if code := c2.init(c2.yesArgs("--claude", "--service-user", "svc")...); code == 0 || !strings.Contains(c2.errb.String(), "invoking user") {
		t.Fatalf("single-user Claude has no second account (exit %d):\n%s", code, c2.all())
	}
}

func TestInitClaudeUsesTheInstalledOpenCodeLayoutAndWarnsStatOnly(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	home := filepath.Join(c.base, "home")
	for _, d := range []string{".ssh", ".aws"} {
		_ = os.MkdirAll(filepath.Join(home, d), 0o700)
	}
	oc := filepath.Join(c.h().dir("ocbin", 0o700), "opencode")
	body := "#!/bin/sh\nprintf 'ARGV %s\\n' \"$*\" >> '" + c.rec + "'\nprintf 'data " + home + "/odata\\nconfig " + home + "/ocfg\\n'\n"
	_ = os.WriteFile(oc, []byte(body), 0o755)
	_ = os.Chmod(oc, 0o755)
	c.extra = func(d *initDeps) {
		d.claudeLookPath = func(n string) (string, error) {
			if n == "opencode" {
				return oc, nil
			}
			return c.script, nil
		}
	}
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	if got, want := c.claudeKeys(t).EnvForm("harness.claude.deny_paths"), strings.Join([]string{home + "/odata", home + "/ocfg", home + "/.config/opencode", home + "/.local/share/opencode", home + "/.local/state/opencode"}, string(os.PathListSeparator)); got != want {
		t.Errorf("deny_paths = %q, want %q", got, want)
	}
	if !strings.Contains(c.out.String(), "warning: this account holds ~/.ssh, ~/.aws;") {
		t.Errorf("the stat-only warning line is missing:\n%s", c.out.String())
	}
}

func (c *claudeIH) h() *ih { return c.ih }

func TestInitClaudeNeverOpensAFileUnderDotClaudeAndAsksNoNewQuestion(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	home := filepath.Join(c.base, "home")
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	fifo := filepath.Join(home, ".claude", ".credentials.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	opened := make(chan struct{})
	go func() {
		if w, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
			w.Close()
		}
		close(opened)
	}()
	// interactive: one Enter on the summary accepts everything, the Claude line is part of that screen
	c.tty, c.stdin = true, "\n"
	ws := c.dir("ws", 0o755)
	if code := c.init("--root", ws, "--token-file", filepath.Join(c.base, "cfg", "token"), "--config", c.cfgPath(), "--claude", "--show-token=false"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	if !strings.Contains(c.out.String(), "  claude code  2.1.325 (pinned), logged in as claude.ai, sessions admitted by root\n") {
		t.Errorf("the summary row is missing:\n%s", c.out.String())
	}
	base := newIH(t) // the same interactive run without any Claude detection: the prompts must be the same
	base.tty, base.stdin = true, "\n"
	wsb := base.dir("ws", 0o755)
	if code := base.init("--root", wsb, "--token-file", filepath.Join(base.base, "cfg", "token"), "--config", base.cfgPath(), "--show-token=false"); code != 0 {
		t.Fatalf("baseline exit %d:\n%s", code, base.all())
	}
	for _, marker := range []string{"[y/N]", "? ", "Press Enter", "Enter"} {
		if got, want := strings.Count(c.out.String(), marker), strings.Count(base.out.String(), marker); got != want {
			t.Errorf("the common case asks no new question: %q appears %d times, the baseline %d:\n%s", marker, got, want, c.out.String())
		}
	}
	select {
	case <-opened:
		t.Fatal("init opened a file under ~/.claude")
	case <-time.After(300 * time.Millisecond):
	}
	if r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		r.Close()
	}
}

func TestInitClaudeFlagCombinations(t *testing.T) {
	h := newIH(t)
	for _, args := range [][]string{
		{"--claude", "--update-claude-pin"},
		{"--update-claude-pin", "--root", "/x"},
		{"--update-claude-pin", "--remote"},
	} {
		if code := h.init(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2 (usage)", args, code)
		}
	}
}
