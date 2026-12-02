package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D40 (2026-12-01): Cirak is per user. root is a user like any other, with a warning, not a refusal; every user
// gets an independent setup in their own scope; an explicit URL plus an explicit credential source is honoured
// even for a listener of another uid; the live system units are never touched. Fakes only: the uid, the owner
// lookup, the service runner, the user manager and OpenCode.

const wantRootWarning = "running as root: this Bridge is root's own; prefer a normal user for daily use"

// d40Dirs points the system unit and LaunchDaemon directories at temp directories for one test.
func d40Dirs(t *testing.T, h *serviceHarness) (sysDir, daemonDir string) {
	t.Helper()
	sysDir, daemonDir = filepath.Join(h.base, "etc-systemd-system"), filepath.Join(h.base, "Library-LaunchDaemons")
	for _, d := range []string{sysDir, daemonDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldS, oldD := systemUnitDir, launchDaemonDir
	systemUnitDir, launchDaemonDir = sysDir, daemonDir
	t.Cleanup(func() { systemUnitDir, launchDaemonDir = oldS, oldD })
	return sysDir, daemonDir
}

func noUserManager(h *serviceHarness) {
	h.runner.errs["systemctl --user show-environment"] = errors.New("Failed to connect to bus: No medium found")
}

func countOf(s, sub string) int { return strings.Count(s, sub) }

// ---- 1 and 2: root is served, by root's own user manager or a per-user system unit ----

func TestD40RootStartUsesRootsUserManagerAndWarnsOnce(t *testing.T) {
	h := newServiceHarness(t)
	d40Dirs(t, h)
	h.uid = 0
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("root start exit %d\n%s", code, h.all())
	}
	if n := countOf(h.all(), wantRootWarning); n != 1 {
		t.Errorf("the root warning appears %d times, want exactly once:\n%s", n, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Errorf("root did not use its own user manager: %+v", h.runner.calls)
	}
	if _, err := os.Stat(filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")); err != nil {
		t.Errorf("no user unit in root's own home: %v", err)
	}
	if hasShell(h.runner.calls) {
		t.Errorf("a shell ran: %+v", h.runner.calls)
	}
}

func TestD40RootFallsBackToItsOwnSystemUnitWhenThereIsNoUserManager(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("root start exit %d\n%s", code, h.all())
	}
	unit := filepath.Join(sysDir, "cirak-root.service")
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatalf("no system unit cirak-root.service: %v", err)
	}
	for _, want := range []string{userServiceMarker, "User=root\n", "ExecStart=" + h.exe + " serve\n", "Environment=CIRAK_CONFIG=" + h.cfg.Path + "\n", "WantedBy=multi-user.target\n", "Restart=no\n"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the system unit lacks %q:\n%s", want, data)
		}
	}
	if st, _ := os.Stat(unit); st.Mode().Perm() != 0o644 {
		t.Errorf("unit mode %v", st.Mode().Perm())
	}
	for _, want := range [][]string{{"daemon-reload"}, {"enable", "--now", "cirak-root.service"}} {
		if !h.runner.has("run", "systemctl", want...) {
			t.Errorf("missing systemctl %v: %+v", want, h.runner.calls)
		}
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" && len(c.args) > 0 && c.args[0] == "--user" {
			t.Errorf("a --user command ran although there is no user manager: %+v", c)
		}
	}
	if hasShell(h.runner.calls) {
		t.Errorf("a shell ran: %+v", h.runner.calls)
	}
	if countOf(h.all(), wantRootWarning) != 1 {
		t.Errorf("the root warning must appear once:\n%s", h.all())
	}
}

func TestD40NonRootWithoutAUserManagerStillRunsInTheForegroundNeverASystemUnit(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if ents, _ := os.ReadDir(sysDir); len(ents) != 0 {
		t.Errorf("a non-root user wrote into the system unit directory: %v", ents)
	}
	if strings.Contains(h.all(), wantRootWarning) {
		t.Errorf("a non-root user got the root warning:\n%s", h.all())
	}
	if len(h.execArgv) == 0 {
		t.Errorf("the foreground fallback did not run")
	}
}

func TestD40RootSystemUnitStopStatusUninstall(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start: %s", h.all())
	}
	h.runner.calls = nil
	h.out.Reset()
	h.errb.Reset()
	h.runner.output["systemctl is-active cirak-root.service"] = "active\n"
	// status: the caller's own Bridge, with the warning
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("status: %s", h.all())
	}
	if !strings.Contains(h.out.String(), "running: yes (systemd)") || countOf(h.all(), wantRootWarning) != 1 {
		t.Errorf("status:\n%s", h.all())
	}
	for _, c := range h.runner.calls {
		if strings.Contains(strings.Join(c.args, " "), "cirak.service") {
			t.Errorf("root's status looked at another Bridge's unit: %+v", c)
		}
	}
	// stop: the restart guard first
	h.probeN = 1
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatalf("stop ignored a running execution:\n%s", h.all())
	}
	if h.runner.has("run", "systemctl", "stop", "cirak-root.service") {
		t.Fatal("stopped under an execution")
	}
	h.probeN = 0
	if code := runService("stop", nil, h.deps()); code != 0 {
		t.Fatalf("stop: %s", h.all())
	}
	if !h.runner.has("run", "systemctl", "stop", "cirak-root.service") {
		t.Errorf("no stop: %+v", h.runner.calls)
	}
	// uninstall removes only the unit it wrote
	if code := runService("uninstall", []string{"--yes"}, h.deps()); code != 0 {
		t.Fatalf("uninstall: %s", h.all())
	}
	if _, err := os.Stat(filepath.Join(sysDir, "cirak-root.service")); err == nil {
		t.Error("the unit it wrote was not removed")
	}
	if !h.runner.has("run", "systemctl", "disable", "--now", "cirak-root.service") {
		t.Errorf("no disable: %+v", h.runner.calls)
	}
}

// ---- 6: existing deployments and unmarked files are never touched ----

func TestD40ExistingSystemUnitsAreNeverTouched(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	h6 := []byte("[Service]\nExecStart=/usr/bin/harness-bridge\nUser=hbbridge\n")
	initUnit := []byte("# " + initServiceMarker + "\n[Service]\nExecStart=/usr/bin/cirak\n")
	files := map[string][]byte{"harness-bridge-private.service": h6, "cirak.service": initUnit}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(sysDir, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, sub := range [][]string{{"start"}, {"stop", "--force"}, {"uninstall", "--yes"}} {
		runService(sub[0], sub[1:], h.deps())
	}
	for n, b := range files {
		got, err := os.ReadFile(filepath.Join(sysDir, n))
		if err != nil || !bytes.Equal(got, b) {
			t.Errorf("%s was changed or removed (%v)", n, err)
		}
	}
	for _, c := range h.runner.calls {
		if strings.Contains(strings.Join(c.args, " "), "harness-bridge") || (c.kind == "run" && strings.Contains(strings.Join(c.args, " "), " cirak.service")) {
			t.Errorf("a command named an existing unit: %+v", c)
		}
	}
}

func TestD40AnUnmarkedUnitOfTheSameNameIsNeverOverwrittenOrRemoved(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	foreign := []byte("[Service]\nExecStart=/bin/true\n")
	path := filepath.Join(sysDir, "cirak-root.service")
	if err := os.WriteFile(path, foreign, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runService("start", nil, h.deps()); code == 0 {
		t.Fatalf("start went on over an unmarked unit:\n%s", h.all())
	}
	runService("uninstall", []string{"--yes"}, h.deps())
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, foreign) {
		t.Errorf("an unmarked unit was changed: %q", got)
	}
	if h.runner.has("run", "systemctl", "enable", "--now", "cirak-root.service") {
		t.Error("an unmarked unit was started")
	}
}

// ---- 2: names are per user; launchd ----

func TestD40UnitNamesArePerUser(t *testing.T) {
	cases := map[string]string{"root": "cirak-root.service", "alice": "cirak-alice.service", "bob.smith": "cirak-bob.smith.service", "svc_1": "cirak-svc_1.service"}
	seen := map[string]string{}
	for user, want := range cases {
		got, err := systemUnitFor(user)
		if err != nil || got != want {
			t.Errorf("systemUnitFor(%q) = %q, %v; want %q", user, got, err, want)
		}
		if other, dup := seen[got]; dup {
			t.Errorf("%q and %q share the unit name %q", user, other, got)
		}
		seen[got] = user
	}
	for _, bad := range []string{"", "a b", "../x", "x/y", "x;y", "a\nb", "-rf", ".hidden", strings.Repeat("a", 65)} {
		if got, err := systemUnitFor(bad); err == nil {
			t.Errorf("systemUnitFor(%q) accepted: %q", bad, got)
		}
	}
	if systemUnitName(0, "whoever") != "cirak-root.service" {
		t.Error("uid 0 is always root's unit")
	}
}

func TestD40TwoUsersGetTheirOwnUnitsAndNeverSeeEachOther(t *testing.T) {
	a, b := newServiceHarness(t), newServiceHarness(t)
	a.uid, b.uid = 1001, 1002
	for _, h := range []*serviceHarness{a, b} {
		if code := runService("start", nil, h.deps()); code != 0 {
			t.Fatalf("start: %s", h.all())
		}
	}
	ua := filepath.Join(a.home, ".config", "systemd", "user", "cirak.service")
	ub := filepath.Join(b.home, ".config", "systemd", "user", "cirak.service")
	if ua == ub || !exists(ua) || !exists(ub) {
		t.Fatalf("units: %s %s", ua, ub)
	}
	da, _ := os.ReadFile(ua)
	if strings.Contains(string(da), b.cfg.Path) || strings.Contains(string(da), b.home) {
		t.Errorf("user A's unit names user B's files:\n%s", da)
	}
	for _, h := range []*serviceHarness{a, b} {
		if strings.Contains(h.all(), wantRootWarning) {
			t.Errorf("a normal user got the root warning:\n%s", h.all())
		}
	}
}

func TestD40RootOnMacUsesItsOwnLaunchDaemon(t *testing.T) {
	h := newServiceHarness(t)
	_, daemonDir := d40Dirs(t, h)
	h.goos, h.uid = "darwin", 0
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start: %s", h.all())
	}
	plist := filepath.Join(daemonDir, "com.nevzatcirak.cirak.root.plist")
	data, err := os.ReadFile(plist)
	if err != nil {
		t.Fatalf("no LaunchDaemon plist: %v", err)
	}
	for _, want := range []string{userServiceMarker, "<string>com.nevzatcirak.cirak.root</string>", "<key>UserName</key>", "<string>root</string>", "<key>KeepAlive</key>\n\t<false/>"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the plist lacks %q:\n%s", want, data)
		}
	}
	if !h.runner.has("run", "launchctl", "bootstrap", "system", plist) {
		t.Errorf("no system bootstrap: %+v", h.runner.calls)
	}
	if countOf(h.all(), wantRootWarning) != 1 {
		t.Errorf("warning:\n%s", h.all())
	}
	h.runner.calls = nil
	h.out.Reset()
	if code := runService("status", nil, h.deps()); code != 0 || !strings.Contains(h.out.String(), "running: yes (launchd)") {
		t.Fatalf("status: %s", h.all())
	}
	if !h.runner.has("output", "launchctl", "print", "system/com.nevzatcirak.cirak.root") {
		t.Errorf("status asked about another job: %+v", h.runner.calls)
	}
	if code := runService("stop", nil, h.deps()); code != 0 {
		t.Fatalf("stop: %s", h.all())
	}
	if !h.runner.has("run", "launchctl", "bootout", "system/com.nevzatcirak.cirak.root") {
		t.Errorf("no bootout: %+v", h.runner.calls)
	}
}

func TestD40NonRootOnMacStillUsesItsLaunchAgent(t *testing.T) {
	h := newServiceHarness(t)
	_, daemonDir := d40Dirs(t, h)
	h.goos, h.uid = "darwin", 1001
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start: %s", h.all())
	}
	if ents, _ := os.ReadDir(daemonDir); len(ents) != 0 {
		t.Errorf("a non-root user wrote a LaunchDaemon: %v", ents)
	}
	if !h.runner.has("run", "launchctl", "bootstrap", "gui/1001", filepath.Join(h.home, "Library", "LaunchAgents", agentLabel+".plist")) {
		t.Errorf("no agent bootstrap: %+v", h.runner.calls)
	}
}

// ---- 1: no command refuses root any more ----

func TestD40ConnectAndTokenRotateWorkAsRootWithTheWarning(t *testing.T) {
	c := newConnectHarness(t)
	c.uid = 0
	if code := c.run(); code != 0 {
		t.Fatalf("connect as root exit %d\n%s%s", code, c.out.String(), c.errb.String())
	}
	if countOf(c.out.String()+c.errb.String(), wantRootWarning) != 1 {
		t.Errorf("connect warning:\n%s%s", c.out.String(), c.errb.String())
	}
	r := newRotHarness(t)
	r.uid = 0
	if code := r.rotate(); code != 0 {
		t.Fatalf("token rotate as root exit %d\n%s", code, r.all())
	}
	if countOf(r.all(), wantRootWarning) != 1 {
		t.Errorf("rotate warning:\n%s", r.all())
	}
}

func TestD40TheRootWarningIsPrintedOnEverySubcommandAndOnlyForRoot(t *testing.T) {
	for _, sub := range []string{"start", "stop", "status", "uninstall"} {
		for _, uid := range []int{0, 1001} {
			h := newServiceHarness(t)
			d40Dirs(t, h)
			h.uid = uid
			args := []string(nil)
			if sub == "uninstall" || sub == "stop" {
				args = []string{"--yes", "--force"}
				if sub == "stop" {
					args = []string{"--force"}
				}
			}
			runService(sub, args, h.deps())
			if got, want := countOf(h.all(), wantRootWarning), map[bool]int{true: 1, false: 0}[uid == 0]; got != want {
				t.Errorf("%s as uid %d: warning %d times, want %d:\n%s", sub, uid, got, want, h.all())
			}
		}
	}
}

func TestD40TheServiceNeverRunsAShellAsRoot(t *testing.T) {
	h := newServiceHarness(t)
	d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	for _, sub := range []string{"start", "status", "stop", "uninstall"} {
		runService(sub, []string{"--force"}, h.deps())
	}
	if hasShell(h.runner.calls) {
		t.Fatalf("a shell ran: %+v", h.runner.calls)
	}
	for _, c := range h.runner.calls {
		for _, a := range c.args {
			if strings.ContainsAny(a, ";&|$`\n") {
				t.Errorf("a shell metacharacter in argv: %+v", c)
			}
		}
	}
}

func TestD40TheWarningTextIsTheMaintainersLine(t *testing.T) {
	if rootWarning != wantRootWarning {
		t.Fatalf("rootWarning = %q", rootWarning)
	}
}

func TestD40DoctorNamesTheUserAndTheScope(t *testing.T) {
	h := newDH(t)
	h.env["CIRAK_CONFIG"] = h.f.cfg // an explicit config: with none, doctor says "no config: run cirak init" (R2 noise)
	d := h.deps()
	d.userName = "alice"
	d.uid = 1001
	runDoctor(nil, d)
	if !strings.Contains(h.all(), "user: alice (uid 1001); scope: your own setup (per-user config and state)") {
		t.Errorf("doctor does not name the user and the scope:\n%s", h.all())
	}
	if strings.Contains(h.all(), wantRootWarning) {
		t.Errorf("a normal user got the root line:\n%s", h.all())
	}
	r := newDH(t)
	r.env["CIRAK_CONFIG"] = r.f.cfg
	dr := r.deps()
	dr.userName, dr.uid = "root", 0
	runDoctor(nil, dr)
	if !strings.Contains(r.all(), "user: root (uid 0); scope: your own setup") || !strings.Contains(r.all(), wantRootWarning) {
		t.Errorf("root's doctor line:\n%s", r.all())
	}
}
