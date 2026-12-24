//go:build unix

package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/security"
)

// config check and start-path rules of single_user mode (ADR-021 A1 section 6).

type csCheck struct {
	sys   func(string) string // the checked environment's XDG source; nil: the process default
	f     csFixture
	env   map[string]string
	roots []string
	uid   int
	cfg   string
}

func newCSCheck(t *testing.T) *csCheck {
	f := newCSFixture(t)
	script := writeFake(t, f.bin, "claude", f.rec, goodSpec())
	work := filepath.Join(f.home, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	return &csCheck{f: f, uid: fakeUID, roots: []string{work}, cfg: filepath.Join(f.home, ".config/cirak/config.json"), env: map[string]string{
		"CIRAK_CLAUDE_MODE": "single_user", "CIRAK_CLAUDE_COMMAND": script, "CIRAK_CLAUDE_VERSIONS": "2.1.325", "CIRAK_CLAUDE_HOME": f.home,
	}}
}

func (c *csCheck) run() (refused int, out string) {
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkClaudeSingleUser(rep, func(k string) string { return c.env[k] }, c.sys, c.roots, c.uid, func() (string, error) { return c.f.home, nil }, c.cfg)
	return rep.refused, buf.String()
}

func (c *csCheck) mustRefuse(t *testing.T, want string) {
	t.Helper()
	n, out := c.run()
	if n == 0 || !strings.Contains(out, want) {
		t.Fatalf("want a refusal containing %q, got %d refusals:\n%s", want, n, out)
	}
}

func TestSingleUserBaselineIsValid(t *testing.T) {
	c := newCSCheck(t)
	n, out := c.run()
	if n != 0 || !strings.Contains(out, "harness.claude single_user") {
		t.Fatalf("baseline refused:\n%s", out)
	}
	// acl.sessions absent is accepted (root admission); a non-ASCII root is accepted, never admitted by root (S3)
	c.roots = []string{filepath.Join(c.f.home, "çalışma")}
	if n, out := c.run(); n != 0 {
		t.Fatalf("a non-ASCII root is accepted:\n%s", out)
	}
	// model and sessions_file are optional
	delete(c.env, "CIRAK_CLAUDE_MODEL")
	delete(c.env, "CIRAK_CLAUDE_SESSIONS")
}

func TestSingleUserRefusals(t *testing.T) {
	t.Run("root", func(t *testing.T) {
		c := newCSCheck(t)
		c.uid = 0
		c.mustRefuse(t, "not offered to root")
	})
	t.Run("home is not the caller's", func(t *testing.T) {
		c := newCSCheck(t)
		c.env["CIRAK_CLAUDE_HOME"] = filepath.Join(c.f.home, "other")
		c.mustRefuse(t, "harness.claude.home must equal the caller's home")
		delete(c.env, "CIRAK_CLAUDE_HOME")
		c.mustRefuse(t, "harness.claude.home")
	})
	t.Run("command", func(t *testing.T) {
		c := newCSCheck(t)
		cmd := c.env["CIRAK_CLAUDE_COMMAND"]
		_ = os.Chmod(cmd, 0o775)
		c.mustRefuse(t, "harness.claude.command")
		_ = os.Chmod(cmd, 0o755)
		if n, out := c.run(); n != 0 {
			t.Fatalf("restored:\n%s", out)
		}
		link := filepath.Join(c.f.bin, "claude-link")
		_ = os.Symlink(cmd, link)
		c.env["CIRAK_CLAUDE_COMMAND"] = link
		c.mustRefuse(t, "harness.claude.command")
		c.env["CIRAK_CLAUDE_COMMAND"] = "relative/claude"
		c.mustRefuse(t, "harness.claude.command")
		delete(c.env, "CIRAK_CLAUDE_COMMAND")
		c.mustRefuse(t, "harness.claude.command is required")
	})
	t.Run("a symlinked directory component", func(t *testing.T) {
		c := newCSCheck(t)
		realBin := c.f.bin
		linkDir := filepath.Join(filepath.Dir(realBin), "binlink")
		_ = os.Symlink(realBin, linkDir)
		c.env["CIRAK_CLAUDE_COMMAND"] = filepath.Join(linkDir, "claude")
		c.mustRefuse(t, "symlink component")
	})
	t.Run("versions", func(t *testing.T) {
		c := newCSCheck(t)
		c.env["CIRAK_CLAUDE_VERSIONS"] = "2.1.325,2.1.330"
		c.mustRefuse(t, "exactly one version")
		c.env["CIRAK_CLAUDE_VERSIONS"] = "2.1.x"
		c.mustRefuse(t, "harness.claude.versions")
		delete(c.env, "CIRAK_CLAUDE_VERSIONS")
		c.mustRefuse(t, "harness.claude.versions")
	})
	t.Run("overlapping roots", func(t *testing.T) {
		for name, root := range map[string]func(c *csCheck) string{
			"the home contains ~/.claude":         func(c *csCheck) string { return c.f.home },
			"a root inside ~/.claude":             func(c *csCheck) string { return filepath.Join(c.f.home, ".claude/projects/x") },
			"a root equal to ~/.config/anthropic": func(c *csCheck) string { return filepath.Join(c.f.home, ".config/anthropic") },
			"a root containing the token dir":     func(c *csCheck) string { return filepath.Dir(filepath.Dir(c.env["CIRAK_TOKEN_FILE"])) },
			"a root inside the lock dir":          func(c *csCheck) string { return filepath.Join(c.env["CIRAK_WRITER_LOCK_DIR"], "sub") },
			"a root containing a deny path":       func(c *csCheck) string { return filepath.Dir(c.env["CIRAK_CLAUDE_DENY_PATHS"]) },
		} {
			t.Run(name, func(t *testing.T) {
				c := newCSCheck(t)
				c.env["CIRAK_TOKEN_FILE"] = filepath.Join(c.f.home, "keep/tokens/token")
				c.env["CIRAK_WRITER_LOCK_DIR"] = filepath.Join(c.f.home, "locks")
				c.env["CIRAK_CLAUDE_DENY_PATHS"] = filepath.Join(c.f.home, "svc/opencode.env")
				c.roots = []string{root(c)}
				c.mustRefuse(t, "acl.roots")
			})
		}
		c := newCSCheck(t)
		c.env["CIRAK_TOKEN_FILE"] = filepath.Join(c.f.home, "keep/tokens/token")
		if n, out := c.run(); n != 0 {
			t.Fatalf("a disjoint root is accepted:\n%s", out)
		}
	})
	t.Run("both spellings of a protected path", func(t *testing.T) {
		c := newCSCheck(t)
		secrets := filepath.Join(c.f.home, "secrets")
		_ = os.MkdirAll(filepath.Join(secrets, "sub"), 0o700)
		link := filepath.Join(c.f.home, "deny-link")
		if err := os.Symlink(secrets, link); err != nil {
			t.Fatal(err)
		}
		c.env["CIRAK_CLAUDE_DENY_PATHS"] = link           // configured through the symlink
		c.roots = []string{filepath.Join(secrets, "sub")} // the root is spelled with the resolved directory
		c.mustRefuse(t, "acl.roots")
		c.roots = []string{filepath.Join(link, "sub")} // and the other way round
		c.mustRefuse(t, "acl.roots")
	})
	t.Run("deny_paths and path entries", func(t *testing.T) {
		c := newCSCheck(t)
		for _, bad := range []string{"relative/x", c.f.home + "/*", c.f.home + "/a[1]", c.f.home + "//x"} {
			c.env["CIRAK_CLAUDE_DENY_PATHS"] = bad
			c.mustRefuse(t, "harness.claude.deny_paths")
		}
		delete(c.env, "CIRAK_CLAUDE_DENY_PATHS")
		extra := filepath.Join(c.f.home, "tools")
		_ = os.MkdirAll(extra, 0o700)
		c.env["CIRAK_CLAUDE_PATH"] = extra
		if n, out := c.run(); n != 0 {
			t.Fatalf("a trusted extra PATH directory is accepted:\n%s", out)
		}
		_ = os.Chmod(extra, 0o777)
		c.mustRefuse(t, "harness.claude.path")
		c.env["CIRAK_CLAUDE_PATH"] = "relative"
		c.mustRefuse(t, "harness.claude.path")
	})
	t.Run("optional files when set are checked", func(t *testing.T) {
		c := newCSCheck(t)
		_ = os.MkdirAll(filepath.Join(c.f.home, "svc"), 0o700)
		sf := filepath.Join(c.f.home, "svc/sessions.json")
		_ = os.WriteFile(sf, []byte("[]"), 0o644)
		c.env["CIRAK_CLAUDE_SESSIONS"] = sf
		c.mustRefuse(t, "harness.claude.sessions_file")
		_ = os.Chmod(sf, 0o600)
		if n, out := c.run(); n != 0 {
			t.Fatalf("a private sessions file is accepted:\n%s", out)
		}
	})
}

func TestCheckClaudeModeDispatch(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	home := func() (string, error) { return "/h", nil }
	run := func(m map[string]string, uid int) (int, string) {
		var buf bytes.Buffer
		rep := &report{out: &buf}
		checkClaude(rep, env(m), nil, nil, nil, false, uid, home, "")
		return rep.refused, buf.String()
	}
	if n, out := run(map[string]string{}, fakeUID); n != 0 || !strings.Contains(out, "harness.claude is off") {
		t.Errorf("an empty configuration stays off:\n%s", out)
	}
	if n, _ := run(map[string]string{"CIRAK_CLAUDE_MODE": "bogus"}, fakeUID); n == 0 {
		t.Error("an unknown mode is refused")
	}
	if n, out := run(map[string]string{"CIRAK_CLAUDE_MODE": "two_user", "CIRAK_CLAUDE_DENY_PATHS": "/x"}, fakeUID); n == 0 || !strings.Contains(out, "used only with harness.claude.mode single_user") {
		t.Errorf("two_user with deny_paths is refused:\n%s", out)
	}
	if n, _ := run(map[string]string{"CIRAK_CLAUDE_PATH": "/x"}, fakeUID); n == 0 {
		t.Error("an absent mode (two_user) with a path is refused")
	}
	// explicit two_user behaves exactly as an absent mode: the same refusal for a partial configuration
	a, outA := run(map[string]string{"CIRAK_CLAUDE_COMMAND": "/x"}, fakeUID)
	b, outB := run(map[string]string{"CIRAK_CLAUDE_COMMAND": "/x", "CIRAK_CLAUDE_MODE": "two_user"}, fakeUID)
	const partial = "is required when CIRAK_CLAUDE_COMMAND is set" // which key is named first is the existing map order
	if a == 0 || a != b || !strings.Contains(outA, partial) || !strings.Contains(outB, partial) {
		t.Errorf("explicit two_user differs from the absent mode:\n%s\n--\n%s", outA, outB)
	}
	if n, out := run(map[string]string{"CIRAK_CLAUDE_MODE": "single_user"}, fakeUID); n == 0 || !strings.Contains(out, "harness.claude.command is required") {
		t.Errorf("single_user without a command is refused:\n%s", out)
	}
}

// ADR-021 A1 slice S3: a valid single_user config now STARTS the adapter, with root admission (no session list needed); an
// invalid one still refuses to start; a read-only ingress starts no child.
func TestOpenClaudeSingleUserStartsWithRootAdmission(t *testing.T) {
	old := claudeCallerUID
	claudeCallerUID = func() int { return fakeUID }
	oldHome := claudeCallerHome
	t.Cleanup(func() { claudeCallerUID, claudeCallerHome = old, oldHome })
	c := newCSCheck(t)
	claudeCallerHome = func() (string, error) { return c.f.home, nil }
	c.env["CIRAK_CLAUDE_HOME"] = c.f.home
	lock := filepath.Join(t.TempDir(), "locks")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	c.env["CIRAK_WRITER_LOCK_DIR"] = lock
	c.env["XDG_STATE_HOME"] = filepath.Join(t.TempDir(), "state")
	envf := func(k string) string { return c.env[k] }
	trusting := csTrustingFS{cmd: c.env["CIRAK_CLAUDE_COMMAND"], uid: fakeUID}
	h, err := openClaudeAtFS(envf, claudeGetenv, c.roots, nil, false, envf("CIRAK_CONFIG"), trusting)
	if err != nil || h == nil {
		t.Fatalf("a valid single_user config must start the adapter, got %v %v", h, err)
	}
	t.Cleanup(func() { h.Close() })
	if !h.RootAdmission() {
		t.Fatal("the single-user adapter must admit by root")
	}
	// the state directory default is private
	if info, err := os.Stat(filepath.Join(c.env["XDG_STATE_HOME"], "cirak", "claude-history")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the default history directory: %v %v", info, err)
	}
	// a read-only ingress starts no child and takes no lock
	if h2, err := openClaude(envf, c.roots, nil, true); err != nil || h2 != nil {
		t.Fatalf("read-only must leave the adapter off: %v %v", h2, err)
	}
	c.env["CIRAK_CLAUDE_VERSIONS"] = "2.1.325,2.1.330"
	if _, err := openClaude(envf, c.roots, nil, false); err == nil {
		t.Fatal("an invalid single_user config must refuse to start (fail closed)")
	}
}

// csTrustingFS answers the single-user command check: the command is a regular executable owned by the caller and every
// directory is a real root-owned 0755 directory (a temp directory sits under /tmp, which the real check refuses).
type csTrustingFS struct {
	cmd string
	uid int
}

func (f csTrustingFS) Lstat(p string) (claudecode.FileInfo, error) {
	if p == f.cmd {
		return claudecode.FileInfo{Mode: 0o755, UID: uint32(f.uid), Nlink: 1}, nil
	}
	return claudecode.FileInfo{Mode: fs.ModeDir | 0o755, UID: 0, Nlink: 2}, nil
}

// R784-FIX-2 (#792 P3-1 ii): main wires the single-user root admission through ONE function: the Policy rule is turned on and
// the Policy's identity check is installed in the runner (it denied until then); the two-user mode and a nil adapter change
// nothing.
func TestWireClaudeRootAdmissionEnablesThePolicyAndInstallsTheIdentityCheck(t *testing.T) {
	old := claudeCallerUID
	claudeCallerUID = func() int { return fakeUID }
	oldHome := claudeCallerHome
	t.Cleanup(func() { claudeCallerUID, claudeCallerHome = old, oldHome })
	c := newCSCheck(t)
	claudeCallerHome = func() (string, error) { return c.f.home, nil }
	c.env["CIRAK_CLAUDE_HOME"] = c.f.home
	lock := filepath.Join(t.TempDir(), "locks")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	c.env["CIRAK_WRITER_LOCK_DIR"] = lock
	c.env["XDG_STATE_HOME"] = filepath.Join(t.TempDir(), "state")
	envf := func(k string) string { return c.env[k] }
	h, err := openClaudeAtFS(envf, claudeGetenv, c.roots, nil, false, envf("CIRAK_CONFIG"), csTrustingFS{cmd: c.env["CIRAK_CLAUDE_COMMAND"], uid: fakeUID})
	if err != nil || h == nil {
		t.Fatalf("start: %v %v", h, err)
	}
	t.Cleanup(func() { h.Close() })
	inside := filepath.Join(c.roots[0], "proj")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "claudecode:0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	ctx := t.Context()
	policy, err := security.New(c.roots, []string{"ses_wire"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := h.CheckRoot(ctx, id, inside); ok {
		t.Fatal("before the wiring the runner check must deny")
	}
	wireClaudeRootAdmission(h, policy)
	if !policy.ClaudeRootAdmission() {
		t.Fatal("the Policy rule was not enabled")
	}
	if ok, err := h.CheckRoot(ctx, id, inside); !ok || err != nil {
		t.Fatalf("after the wiring a directory inside the root must be allowed: %v %v", ok, err)
	}
	if ok, _ := h.CheckRoot(ctx, id, t.TempDir()); ok {
		t.Fatal("a directory outside every root must be denied by the installed Policy check")
	}
	// D101 item 1: a registered workspace's directory is checked as its record's root plus the relative path, by the same Policy
	state := t.TempDir()
	const wid = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	root := c.roots[0]
	h.SetWorkspaces(func(context.Context) ([]claudewire.WorkspaceDir, error) {
		return []claudewire.WorkspaceDir{{ID: wid, Work: filepath.Join(state, wid, "work"), Claude: filepath.Join(state, wid, "claude"), Root: root}}, nil
	})
	if ok, err := h.CheckRoot(ctx, id, filepath.Join(state, wid, "work", "proj")); !ok || err != nil {
		t.Fatalf("a workspace directory of an allowed root: %v %v", ok, err)
	}
	h.SetWorkspaces(func(context.Context) ([]claudewire.WorkspaceDir, error) {
		return []claudewire.WorkspaceDir{{ID: wid, Work: filepath.Join(state, wid, "work"), Claude: filepath.Join(state, wid, "claude"), Root: t.TempDir()}}, nil
	})
	if ok, _ := h.CheckRoot(ctx, id, filepath.Join(state, wid, "work", "proj")); ok {
		t.Fatal("a workspace directory of a root the Policy does not allow was allowed")
	}
	// nothing to wire: no panic, no rule
	p2, _ := security.New(c.roots, []string{"ses_wire"})
	wireClaudeRootAdmission(nil, p2)
	if p2.ClaudeRootAdmission() {
		t.Fatal("a nil adapter must not enable the rule")
	}
}

// #798 P3-1: the `!claude.RootAdmission()` guard. An adapter that is not in the single-user mode (the two-user adapter, whose
// Harness holds no discovery) leaves the Policy rule OFF and installs no check: its CheckRoot still denies even for a
// directory inside the roots, and the policy still refuses a root admission.
func TestWireClaudeRootAdmissionLeavesATwoUserAdapterAlone(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "proj")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	policy, err := security.New([]string{root}, []string{"ses_wire"})
	if err != nil {
		t.Fatal(err)
	}
	twoUser := &claudewire.Harness{} // no discovery: RootAdmission() is false, as for the two-user adapter
	if twoUser.RootAdmission() {
		t.Fatal("test setup: the zero Harness must not admit by root")
	}
	wireClaudeRootAdmission(twoUser, policy)
	if policy.ClaudeRootAdmission() {
		t.Fatal("the Policy rule was enabled for a two-user adapter")
	}
	const id = "claudecode:0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	if ok, _ := twoUser.CheckRoot(t.Context(), id, inside); ok {
		t.Fatal("a check was installed in a two-user adapter (it would allow a directory inside the root)")
	}
	if policy.Admits(id) {
		t.Fatal("the policy admits a claudecode: ID by root with the rule off")
	}
}
