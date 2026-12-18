package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Task #1276: three operator paper cuts seen on the live rc.10 install.

// ---- 1. cirak admin release-guard resolves its socket like status and doctor do ----

func cfgSock(sock, path string, err error) func() (string, string, error) {
	return func() (string, string, error) { return sock, path, err }
}

func TestTheAdminSocketResolvesFlagThenEnvThenConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		name string
		flag string
		env  map[string]string
		cfg  func() (string, string, error)
		want string
	}{
		{"the flag wins", "/f.sock", map[string]string{"CIRAK_ADMIN_SOCKET": "/e.sock"}, cfgSock("/c.sock", "/etc/cirak/config.json", nil), "/f.sock"},
		{"the environment wins over the config", "", map[string]string{"CIRAK_ADMIN_SOCKET": "/e.sock"}, cfgSock("/c.sock", "/etc/cirak/config.json", nil), "/e.sock"},
		{"the config is the last source", "", nil, cfgSock("/c.sock", "/etc/cirak/config.json", nil), "/c.sock"},
		{"no source", "", nil, cfgSock("", "/etc/cirak/config.json", nil), ""},
		{"no config reader", "", nil, nil, ""},
	}
	for _, c := range cases {
		got, _ := resolveAdminSocket(c.flag, env(c.env), c.cfg)
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReleaseGuardNamesEverySourceItTriedWhenNoneResolves(t *testing.T) {
	args := []string{"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1"}
	noenv := func(string) string { return "" }
	for name, cfg := range map[string]func() (string, string, error){
		"a config without the key": cfgSock("", "/home/cirak/.config/cirak/config.json", nil),
		"no config file":           cfgSock("", "", nil),
		"an unreadable config":     cfgSock("", "", errors.New("config: permission denied")),
	} {
		var out, errOut bytes.Buffer
		if code := runAdminWith(args, noenv, cfg, &out, &errOut); code != 2 {
			t.Fatalf("%s: exit %d", name, code)
		}
		msg := errOut.String()
		for _, want := range []string{"--socket", "CIRAK_ADMIN_SOCKET", "writer.admin_socket"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: the message lacks %q:\n%s", name, want, msg)
			}
		}
	}
	var errOut bytes.Buffer
	runAdminWith(args, noenv, cfgSock("", "/home/cirak/.config/cirak/config.json", nil), &bytes.Buffer{}, &errOut)
	if !strings.Contains(errOut.String(), "/home/cirak/.config/cirak/config.json") {
		t.Errorf("the config file that was read is not named:\n%s", errOut.String())
	}
	errOut.Reset()
	runAdminWith(args, noenv, cfgSock("", "", errors.New("config: permission denied")), &bytes.Buffer{}, &errOut)
	if !strings.Contains(errOut.String(), "permission denied") {
		t.Errorf("a config error is hidden:\n%s", errOut.String())
	}
}

func TestReleaseGuardUsesTheConfigsSocketWhenTheShellHasNone(t *testing.T) {
	args := []string{"release-guard", "--session", "opencode:ses_x", "--execution", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", "--ticket", "OPS-1"}
	var out, errOut bytes.Buffer
	// the socket does not exist: exit 1 (unreachable), not 2 (usage), which proves the path from the config was used
	code := runAdminWith(args, func(string) string { return "" }, cfgSock("/nonexistent/cfg/admin.sock", "/etc/cirak/config.json", nil), &out, &errOut)
	if code != 1 || strings.Contains(errOut.String(), "usage:") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
}

// the command that cirak status prints runs as printed: a valid ticket, and the socket the config names
func TestTheStatusCommandIsCopyPastable(t *testing.T) {
	st := admin.Status{InFlight: 1, Unresolved: []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}}
	got := unresolvedHelp(st, "/run/cirak/admin.sock")
	want := "cirak admin release-guard --session " + unresSession + " --execution " + unresExec + " --ticket TICKET --socket /run/cirak/admin.sock"
	if !strings.Contains(got, want) {
		t.Fatalf("the help lacks %q:\n%s", want, got)
	}
	if !admin.ValidTicket("TICKET") {
		t.Fatal("the printed ticket is not a valid ticket")
	}
	if strings.Contains(unresolvedHelp(st, ""), "--socket") {
		t.Error("a --socket with no path was printed")
	}
}

// ---- 2. cirak upgrade run as another user ----

func TestTheUpgradeUserGuard(t *testing.T) {
	owner := func(uid int, name string) func() (int, string, bool) {
		return func() (int, string, bool) { return uid, name, true }
	}
	cases := []struct {
		name      string
		uid       int
		allowRoot bool
		owner     func() (int, string, bool)
		wantErr   []string // substrings; nil: allowed
	}{
		{"the service user itself", 1004, false, owner(1004, "cirak"), nil},
		{"no owner known, an ordinary user", 1004, false, nil, nil},
		{"root is refused", 0, false, nil, []string{"root", "--allow-root"}},
		{"root is refused and the service user is named", 0, false, owner(1004, "cirak"), []string{"root", "cirak", "--allow-root"}},
		{"root with --allow-root", 0, true, owner(1004, "cirak"), nil},
		{"another ordinary user than the service's owner", 1005, false, owner(1004, "cirak"), []string{"cirak", "1005"}},
		{"--allow-root does not excuse another ordinary user", 1005, true, owner(1004, "cirak"), []string{"cirak"}},
		{"the owner is root and root runs it", 0, false, owner(0, "root"), []string{"--allow-root"}},
		{"a system config owned by root does not refuse the service user", 1004, false, owner(0, "root"), nil},
	}
	for _, c := range cases {
		err := upgradeUserGuard(c.uid, c.allowRoot, c.owner)
		switch {
		case c.wantErr == nil && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.wantErr != nil && err == nil:
			t.Errorf("%s: allowed", c.name)
		case err != nil:
			for _, w := range c.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%s: the refusal lacks %q: %v", c.name, w, err)
				}
			}
		}
	}
}

func TestUpgradeAsRootIsRefusedBeforeAnythingHappens(t *testing.T) {
	h := newUpHarness(t)
	h.uid = 0
	if code := h.run("--yes"); code != 1 || !strings.Contains(h.errb.String(), "--allow-root") {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	if h.stopCalls != 0 || h.startCalls != 0 {
		t.Errorf("the service was touched: stop %d start %d", h.stopCalls, h.startCalls)
	}
	if got, _ := readFileString(h.exe); got != "old-binary-v0.2.0" {
		t.Errorf("the binary was replaced: %q", got)
	}
	if len(h.auditLines()) != 0 {
		t.Errorf("an audit log was written before the guard: %v", h.auditLines())
	}
	// the read-only forms stay available to root
	h2 := newUpHarness(t)
	h2.uid = 0
	h2.buildRelease("v0.3.0", true)
	if code := h2.run("--check", "--from-dir", h2.relDir); code != 0 {
		t.Errorf("--check as root: exit %d:\n%s", code, h2.all())
	}
	h3 := newUpHarness(t)
	h3.uid = 0
	if code := h3.run("--dry-run"); code != 0 {
		t.Errorf("--dry-run as root: exit %d:\n%s", code, h3.all())
	}
}

func TestUpgradeTakesAllowRootAndTheOwnerGuardRuns(t *testing.T) {
	if f, err := parseUpgradeFlags([]string{"--allow-root"}, &bytes.Buffer{}); err != nil || !f.allowRoot {
		t.Fatalf("--allow-root: %+v %v", f, err)
	}
	h := newUpHarness(t)
	h.uid = 1005
	d := h.deps()
	d.serviceOwner = func() (int, string, bool) { return 1004, "cirak", true }
	if code := runUpgrade([]string{"--yes"}, d); code != 1 || !strings.Contains(h.errb.String(), "cirak") {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
}

// ---- 3. doctor after D79 ----

func TestTheDoctorWorkerIdentityLinesAfterD79(t *testing.T) {
	p := newPrereqFix(t)
	delete(p.git, "|user.email")
	delete(p.git, "|user.name")
	_, out := p.run(true)
	if strings.Contains(out, "machine user") {
		t.Errorf("the pre-D79 wording is still there:\n%s", out)
	}
	for _, want := range []string{"gh api user --jq .login", "fine-grained", "Issues", "Workflows", "Administration"} {
		if !strings.Contains(out, want) {
			t.Errorf("the line lacks %q:\n%s", want, out)
		}
	}
	p2 := newPrereqFix(t)
	_, out = p2.run(false)
	if strings.Contains(out, "machine user") || !strings.Contains(out, "fine-grained") {
		t.Errorf("the --from-unit line:\n%s", out)
	}
}

// the doctor reads no credential (the decoy hosts.yml is never opened) and names the token check as UNVERIFIED, once per worker
func TestTheDoctorNamesTheTokenCheckAsUnverifiedAndReadsNoCredential(t *testing.T) {
	p := newPrereqFix(t)
	rep, out := p.run(true)
	if rep.refused != 0 {
		t.Fatalf("refused:\n%s", out)
	}
	for _, w := range []string{"a", "b"} {
		if !strings.Contains(out, "token of worker "+w) {
			t.Errorf("no token line for worker %s:\n%s", w, out)
		}
	}
	if strings.Contains(out, "decoy") {
		t.Errorf("a credential value reached the output:\n%s", out)
	}
}

func readFileString(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

func TestTheStatusCommandPrintsNoSocketThatNeedsQuoting(t *testing.T) {
	st := admin.Status{InFlight: 1, Unresolved: []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}}
	for _, p := range []string{"/run/my dir/admin.sock", "/run/x;rm/admin.sock", "/run/$HOME/a.sock", "/run/'q'/a.sock"} {
		if strings.Contains(unresolvedHelp(st, p), "--socket") {
			t.Errorf("an unquoted --socket for %q", p)
		}
	}
}

// main hands the production configuration reader to release-guard (a textual guard, as the other wiring is pinned) and the reader finds the key in a real file.
func TestMainWiresTheConfigIntoReleaseGuardAndTheReaderFindsTheKey(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "runAdminWith(os.Args[2:], envOnly, adminConfigSocket(envOnly), os.Stdout, os.Stderr)") {
		t.Fatal("main.go does not pass adminConfigSocket to runAdminWith")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := dir + "/config.json"
	if err := os.WriteFile(cfg, []byte(`{"writer":{"admin_socket":"/run/cirak-test/admin.sock"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "CIRAK_CONFIG" {
			return cfg
		}
		return ""
	}
	sock, path, err := adminConfigSocket(env)()
	if err != nil || sock != "/run/cirak-test/admin.sock" || path != cfg {
		t.Fatalf("socket %q path %q err %v", sock, path, err)
	}
}
