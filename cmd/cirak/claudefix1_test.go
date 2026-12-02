//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R724-FIX-1: findings of #728 (B) and #729 (A) on ADR-021 A1 S1.

func fixXDG(t *testing.T, vars map[string]string) {
	t.Helper()
	old := claudeGetenv
	claudeGetenv = func(k string) string { return vars[k] }
	t.Cleanup(func() { claudeGetenv = old })
}

// P2-A: ADR section 6 item 7 refuses a root overlapping ANY path of the section 2.5 item 2 list, which includes
// /proc/**, /sys/** and $XDG_RUNTIME_DIR/**.
func TestSingleUserRefusesTheProcessAndRuntimeSurfaces(t *testing.T) {
	c := newCSCheck(t)
	run := filepath.Join(c.f.home, "run")
	if err := os.MkdirAll(filepath.Join(run, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(c.f.home, "runlink")
	if err := os.Symlink(run, link); err != nil {
		t.Fatal(err)
	}
	fixXDG(t, map[string]string{"XDG_RUNTIME_DIR": run})
	for name, root := range map[string]string{
		"under /proc":           "/proc/4242/work",
		"/proc itself":          "/proc",
		"under /sys":            "/sys/devices/x",
		"/sys itself":           "/sys",
		"equal to the runtime":  run,
		"under the runtime":     filepath.Join(run, "sub"),
		"under its other spell": filepath.Join(link, "sub"),
	} {
		t.Run(name, func(t *testing.T) {
			c.roots = []string{root}
			c.mustRefuse(t, "acl.roots")
		})
	}
	// the start path applies the same set
	c.roots = []string{"/proc/1/x"}
	if _, err := openClaudeAtForTest(c); err == nil {
		t.Error("the start path accepted a root under /proc")
	}
	// a disjoint root is still accepted, and without XDG_RUNTIME_DIR only /proc and /sys remain
	c.roots = []string{filepath.Join(c.f.home, "work")}
	if n, out := c.run(); n != 0 {
		t.Fatalf("disjoint root refused:\n%s", out)
	}
	fixXDG(t, nil)
	c.roots = []string{filepath.Join(run, "sub")}
	if n, out := c.run(); n != 0 {
		t.Fatalf("with XDG_RUNTIME_DIR unset a root under it is not a protected path:\n%s", out)
	}
}

func openClaudeAtForTest(c *csCheck) (any, error) {
	old, oldHome := claudeCallerUID, claudeCallerHome
	claudeCallerUID = func() int { return fakeUID }
	claudeCallerHome = func() (string, error) { return c.f.home, nil }
	defer func() { claudeCallerUID, claudeCallerHome = old, oldHome }()
	h, err := openClaudeAt(func(k string) string { return c.env[k] }, c.sys, c.roots, nil, false, c.cfg)
	return h, err
}

// P3-2 and P3-7: the config file's directory is protected on the start path (whatever the way the path was
// found) and in both spellings.
func TestSingleUserProtectsTheConfigDirectoryInBothSpellings(t *testing.T) {
	c := newCSCheck(t)
	// a config directory that is NOT one of the default Cirak directories, so only the loaded path protects it
	real := filepath.Join(c.f.home, "realcfg")
	_ = os.MkdirAll(filepath.Join(real, "proj"), 0o700)
	linkDir := filepath.Join(c.f.home, "cfglink")
	if err := os.Symlink(real, linkDir); err != nil {
		t.Fatal(err)
	}
	c.cfg = filepath.Join(linkDir, "config.json")
	fixXDG(t, map[string]string{"XDG_CONFIG_HOME": filepath.Join(c.f.home, "xc"), "XDG_STATE_HOME": filepath.Join(c.f.home, "xs")})
	for name, root := range map[string]string{
		"the configured spelling": filepath.Join(linkDir, "proj"),
		"the resolved spelling":   filepath.Join(real, "proj"),
	} {
		t.Run(name, func(t *testing.T) {
			c.roots = []string{root}
			c.mustRefuse(t, "acl.roots")
			if _, err := openClaudeAtForTest(c); err == nil {
				t.Error("the start path accepted it (config path passed by the caller)")
			}
		})
	}
}

// P3-1 (B): two_user with path/deny_paths is refused by the start path as well as by config check.
func TestStartPathRefusesPathAndDenyPathsInTwoUser(t *testing.T) {
	for _, env := range []map[string]string{
		{"CIRAK_CLAUDE_DENY_PATHS": "/x"},
		{"CIRAK_CLAUDE_PATH": "/x"},
		{"CIRAK_CLAUDE_MODE": "two_user", "CIRAK_CLAUDE_DENY_PATHS": "/x"},
	} {
		if _, err := openClaude(func(k string) string { return env[k] }, nil, nil, false); err == nil || !strings.Contains(err.Error(), "used only with harness.claude.mode single_user") {
			t.Errorf("%v: err = %v", env, err)
		}
	}
	if h, err := openClaude(func(string) string { return "" }, nil, nil, false); h != nil || err != nil {
		t.Errorf("an empty configuration stays off: %v %v", h, err)
	}
}

// P3-6 (B): the existing Claude value validators run in single_user.
func TestSingleUserRunsTheExistingValueValidators(t *testing.T) {
	for name, kv := range map[string][2]string{
		"model with a space": {"CIRAK_CLAUDE_MODEL", "bad model"},
		"lang":               {"CIRAK_CLAUDE_LANG", "bad lang!"},
		"max turns":          {"CIRAK_CLAUDE_MAX_TURNS", "0"},
		"run max":            {"CIRAK_CLAUDE_RUN_MAX", "5ms"},
		"budget":             {"CIRAK_CLAUDE_MAX_BUDGET_USD", "abc"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCSCheck(t)
			c.env[kv[0]] = kv[1]
			c.mustRefuse(t, kv[0])
		})
	}
	c := newCSCheck(t)
	c.env["CIRAK_CLAUDE_MODEL"], c.env["CIRAK_CLAUDE_MAX_TURNS"], c.env["CIRAK_CLAUDE_RUN_MAX"] = "sonnet", "20", "15m"
	if n, out := c.run(); n != 0 {
		t.Fatalf("valid values refused:\n%s", out)
	}
}

// P3-5 (A): the default Cirak directories are protected even when their keys are unset.
func TestSingleUserProtectsTheDefaultCirakDirectories(t *testing.T) {
	c := newCSCheck(t)
	state, cfg, run := filepath.Join(c.f.home, "st"), filepath.Join(c.f.home, "cf"), filepath.Join(c.f.home, "rt")
	fixXDG(t, map[string]string{"XDG_STATE_HOME": state, "XDG_CONFIG_HOME": cfg, "XDG_RUNTIME_DIR": run})
	c.cfg = "" // nothing names the config file
	for name, root := range map[string]string{
		"default state dir":  filepath.Join(state, "cirak/writer-locks/x"),
		"default config dir": filepath.Join(cfg, "cirak/x"),
		"default admin dir":  filepath.Join(run, "cirak/x"),
	} {
		t.Run(name, func(t *testing.T) {
			c.roots = []string{root}
			c.mustRefuse(t, "acl.roots")
		})
	}
	fixXDG(t, nil) // HOME-relative defaults
	for _, rel := range []string{".local/state/cirak/x", ".config/cirak/x"} {
		c.roots = []string{filepath.Join(c.f.home, rel)}
		c.mustRefuse(t, "acl.roots")
	}
}

// P3-3 (A): one validator for deny_paths, path and the OpenCode output, as strict as the S2 renderer's.
func TestDenyPathCharacterRules(t *testing.T) {
	for _, bad := range []string{`/a"b`, `/a'b`, `/a\b`, "/a\tb", "/a(b", "/a)b", "/a,b", "/" + strings.Repeat("x", 1100), "/a*b", "/a b\n"} {
		if validDenyPath(bad) {
			t.Errorf("%q must be refused", bad)
		}
	}
	for _, ok := range []string{"/home/u/.config/opencode", "/srv/with space/ok", "/h/çalışma"} {
		if !validDenyPath(ok) {
			t.Errorf("%q must be accepted", ok)
		}
	}
}

// P3-2 (A): the reported OpenCode paths ADD to the V2 defaults and only credential-bearing labels count.
func TestOpenCodeDenyPathsAreTheUnionAndCredentialLabelsOnly(t *testing.T) {
	out := []byte("home /home/u\ntmp /home/u/tmp\nbin /home/u/bin\ncache /home/u/.cache/oc\nrepos /home/u/repos\nlog /home/u/log\ndata /srv/ocdata\nconfig /home/u/.config/opencode\nstate /home/u/.local/state/opencode\ndb /srv/ocdata/oc.db\n")
	got := parseOpenCodePaths(out, "/home/u")
	want := "/srv/ocdata,/home/u/.config/opencode,/home/u/.local/state/opencode,/srv/ocdata/oc.db"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
	f := newCSFixture(t)
	oc := filepath.Join(f.bin, "opencode")
	body := "#!/bin/sh\nprintf 'tmp " + f.home + "/tmp\\nrepos " + f.home + "/repos\\n'\n"
	_ = os.WriteFile(oc, []byte(body), 0o755)
	_ = os.Chmod(oc, 0o755)
	paths, fromCmd := f.probe(oc).openCodeDenyPaths(t.Context())
	defaults := []string{filepath.Join(f.home, ".config/opencode"), filepath.Join(f.home, ".local/share/opencode"), filepath.Join(f.home, ".local/state/opencode")}
	if fromCmd || strings.Join(paths, ",") != strings.Join(defaults, ",") {
		t.Errorf("a partial output (only tmp/repos) keeps the defaults: %v %v", paths, fromCmd)
	}
	body = "#!/bin/sh\nprintf 'data " + f.home + "/relocated\\n'\n"
	_ = os.WriteFile(oc, []byte(body), 0o755)
	paths, fromCmd = f.probe(oc).openCodeDenyPaths(t.Context())
	if !fromCmd || strings.Join(paths, ",") != f.home+"/relocated,"+strings.Join(defaults, ",") {
		t.Errorf("a relocated data dir is added to the defaults: %v %v", paths, fromCmd)
	}
}

// P3-5 (B): the account warning also lists the detected, relocated OpenCode directories.
func TestAccountWarningNamesTheDetectedLayout(t *testing.T) {
	f := newCSFixture(t)
	_ = os.MkdirAll(filepath.Join(f.home, "odata"), 0o700)
	outside := filepath.Join(filepath.Dir(f.home), "outside-oc")
	_ = os.MkdirAll(outside, 0o700)
	got := claudeAccountWarning(f.home, filepath.Join(f.home, "odata"), outside, filepath.Join(f.home, "absent"))
	if !strings.Contains(got, "~/odata") || !strings.Contains(got, outside) || strings.Contains(got, "absent") {
		t.Fatalf("warning = %q", got)
	}
}

// P3-3 (B), P3-4 (B), P3-8 (B), P3-6 (A) on init.
func TestInitClaudeFlagsNoteAndHelp(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	if code := c.init(c.yesArgs("--claude", "--install-service", "--claude-home", "/x")...); code != 2 || !strings.Contains(c.errb.String(), "are exclusive") {
		t.Errorf("--claude with --claude-home: exit %d:\n%s", code, c.all())
	}
	c2 := newClaudeIH(t, goodSpec())
	if code := c2.init(c2.yesArgs("--claude")...); code != 0 || !strings.Contains(c2.out.String(), "EnvironmentFile") {
		t.Errorf("the EnvironmentFile note is missing (exit %d):\n%s", code, c2.all())
	}
	c3 := newClaudeIH(t, goodSpec())
	c3.extra = func(d *initDeps) { d.claudeLookPath = nil }
	if code := c3.init(c3.yesArgs("--claude")...); code == 0 || exists(c3.cfgPath()) || !strings.Contains(c3.errb.String(), "not available") {
		t.Errorf("--claude without the detection dependency must refuse (exit %d):\n%s", code, c3.all())
	}
	if !strings.Contains(initUsage, "init runs the trusted") || !strings.Contains(initUsage, "claude --version") || !strings.Contains(initUsage, "auth status") {
		t.Error("the init help must say that init runs claude and opencode from PATH")
	}
}

// R724-FIX-2 P3-1: the XDG keys come from the environment the check is made in (the unit's under --from-unit),
// not from the process; P3-3: no blank line before the EnvironmentFile note.
func TestSingleUserXDGComesFromTheCheckedEnvironment(t *testing.T) {
	c := newCSCheck(t)
	unitRun := filepath.Join(c.f.home, "unitrun")
	_ = os.MkdirAll(filepath.Join(unitRun, "sub"), 0o700)
	fixXDG(t, nil) // the process has no XDG_RUNTIME_DIR
	c.roots = []string{filepath.Join(unitRun, "sub")}
	if n, out := c.run(); n != 0 {
		t.Fatalf("without the unit's environment the root is not protected:\n%s", out)
	}
	c.sys = func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return unitRun
		}
		return ""
	}
	c.mustRefuse(t, "acl.roots")
	// and the process value is ignored when a checked environment is given
	fixXDG(t, map[string]string{"XDG_RUNTIME_DIR": filepath.Join(c.f.home, "procrun")})
	c.roots = []string{filepath.Join(c.f.home, "procrun", "x")}
	if n, out := c.run(); n != 0 {
		t.Fatalf("the process environment must not be consulted:\n%s", out)
	}
}

func TestInitClaudeNoteHasNoLeadingBlankLine(t *testing.T) {
	c := newClaudeIH(t, goodSpec()) // an empty home: no account warning
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	out := c.out.String()
	if strings.Contains(out, "\n\nnote: an OpenCode EnvironmentFile") || !strings.Contains(out, "\nnote: an OpenCode EnvironmentFile") {
		t.Fatalf("the note must follow directly, without a blank line:\n%s", out)
	}
}

// The wiring itself: `config check` hands the environment it checks (the unit's under --from-unit) to the
// single-user rules, so an XDG_RUNTIME_DIR that only that environment carries protects the roots.
func TestConfigCheckUsesTheCheckedEnvironmentForXDG(t *testing.T) {
	useFakeClaudeCaller(t)
	t.Setenv("XDG_RUNTIME_DIR", "") // the process has none
	f := newFixture(t)
	svc := filepath.Join(f.dir, "svc")
	proj := filepath.Join(f.dir, "proj")
	for _, d := range []string{svc, proj, filepath.Join(svc, "locks")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	token := filepath.Join(svc, "token")
	writeFile(t, token, f.tokenValue+"\n", 0o600)
	bin := newCSFixture(t)
	script := writeFake(t, bin.bin, "claude", bin.rec, goodSpec())
	home := newCSFixture(t).home // the caller's home is the temp one: never the real HOME, and never unset
	t.Setenv("HOME", home)
	cfg := filepath.Join(svc, "config.json")
	writeFile(t, cfg, `{"token":{"file":"`+token+`","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["`+proj+`"]},"writer":{"lock_dir":"`+filepath.Join(svc, "locks")+`"},`+
		`"harness":{"claude":{"mode":"single_user","command":"`+script+`","versions":"2.1.325","home":"`+home+`"}}}`, 0o600)
	if out, _ := check(t, f, map[string]string{}, "--config", cfg); strings.Contains(out, "overlaps a protected path") {
		t.Fatalf("no XDG_RUNTIME_DIR anywhere: the root must not overlap:\n%s", out)
	}
	out, code := check(t, f, map[string]string{"XDG_RUNTIME_DIR": proj}, "--config", cfg)
	if code != 2 || !strings.Contains(out, "overlaps a protected path") {
		t.Fatalf("the checked environment's XDG_RUNTIME_DIR must protect the root (exit %d):\n%s", code, out)
	}
}
