package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R672-FIX-1: the two P2s of the reviews of PR #672 (#673 P2-1 summary-edit laundering, #674 F1 stop on an
// unmarked unit) and the in-scope P3s. Fakes only.

// ---- #673 P2-1: a URL typed at the summary edit is not an explicit URL ----

func summaryEditHarness(t *testing.T) *ih {
	t.Helper()
	h := newIH(t)
	h.owner = map[int]ownerState{4096: ownerSame, 4097: ownerForeign}
	h.server = func(url, user, pw string) openCodeProbe {
		switch {
		case (strings.Contains(url, ":4097") || strings.Contains(url, ":4096") || strings.Contains(url, ":4098")) && user == "envuser" && pw == "envpw":
			return openCodeProbe{Reachable: true}
		case strings.Contains(url, ":4097"), strings.Contains(url, ":4096"), strings.Contains(url, ":4098"):
			return openCodeProbe{Unauthorized: true}
		}
		return openCodeProbe{}
	}
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	return h
}

func TestR672SummaryEditToAForeignListenerNeverGetsTheCredential(t *testing.T) {
	for _, edit := range []string{"http://127.0.0.1:4097", "127.0.0.1:4097"} {
		h := summaryEditHarness(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		// the workspace root, then at the summary: edit the opencode line, type the URL, then Enter
		h.stdin = strings.Join([]string{ws, "opencode", edit, ""}, "\n") + "\n"
		code := h.init()
		for _, c := range h.probeCalls {
			if strings.Contains(c.url, ":4097") && (c.user != "" || c.password != "") {
				t.Fatalf("edit %q: the credential reached the foreign listener: %+v", edit, c)
			}
		}
		if code == 0 && strings.Contains(readF(t, h.cfgPathDefault()), "password_file") {
			t.Fatalf("edit %q: a config naming the password file was written for the foreign listener:\n%s", edit, h.all())
		}
		if !strings.Contains(h.all(), "another user") {
			t.Errorf("edit %q: no explanation:\n%s", edit, h.all())
		}
	}
}

func TestR672TheSameURLThroughTheFlagOrTheEnvironmentIsStillAcceptedWithTheNotice(t *testing.T) {
	cases := map[string]func(h *ih) []string{
		"flag": func(h *ih) []string { return h.s2yes("--opencode-url", "http://127.0.0.1:4097") },
		"env (OPENCODE_URL)": func(h *ih) []string {
			h.env["OPENCODE_URL"] = "http://127.0.0.1:4097"
			return h.s2yes()
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			h := summaryEditHarness(t)
			if code := h.init(mk(h)...); code != 0 {
				t.Fatalf("exit %d\n%s", code, h.all())
			}
			if last := h.probeCalls[len(h.probeCalls)-1]; last.password != "envpw" {
				t.Errorf("the explicit credential was not used: %+v", h.probeCalls)
			}
			if !strings.Contains(h.out.String(), "you chose both the URL and the credential source") {
				t.Errorf("no notice:\n%s", h.out.String())
			}
		})
	}
}

func TestR672TheSummaryEditAfterAnExplicitFlagClearsTheApproval(t *testing.T) {
	// the flag chose 4097 (approved with the notice); editing the line to 4098 must not carry the approval over
	h := summaryEditHarness(t)
	h.owner[4098] = ownerForeign
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.stdin = strings.Join([]string{ws, "opencode", "http://127.0.0.1:4098", ""}, "\n") + "\n"
	h.init("--opencode-url", "http://127.0.0.1:4097")
	for _, c := range h.probeCalls {
		if strings.Contains(c.url, ":4098") && (c.user != "" || c.password != "") {
			t.Fatalf("the approval of the flag URL carried over to the edited URL: %+v", c)
		}
	}
}

// ---- #674 F1: stop never acts on a unit cirak did not write ----

func TestR672StopNeverStopsAnUnmarkedUnit(t *testing.T) {
	foreign := "[Unit]\nDescription=someone else\n[Service]\nExecStart=/bin/true\n"
	t.Run("root system scope", func(t *testing.T) {
		h := newServiceHarness(t)
		sysDir, _ := d40Dirs(t, h)
		noUserManager(h)
		h.uid = 0
		h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
		path := filepath.Join(sysDir, "cirak-root.service")
		if err := os.WriteFile(path, []byte(foreign), 0o644); err != nil {
			t.Fatal(err)
		}
		h.runner.output["systemctl is-active cirak-root.service"] = "active\n"
		code := runService("stop", []string{"--force"}, h.deps())
		for _, c := range h.runner.calls {
			if strings.Contains(strings.Join(c.args, " "), "cirak-root.service") {
				t.Fatalf("a command named a unit cirak did not write: %+v", c)
			}
		}
		if code != 0 || !strings.Contains(h.all(), "was not written by cirak") {
			t.Errorf("exit %d, no explanation:\n%s", code, h.all())
		}
		if got, _ := os.ReadFile(path); string(got) != foreign {
			t.Error("the unit changed")
		}
	})
	t.Run("user scope", func(t *testing.T) {
		h := newServiceHarness(t)
		unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
		if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(unit, []byte(foreign), 0o644); err != nil {
			t.Fatal(err)
		}
		h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
		runService("stop", []string{"--force"}, h.deps())
		for _, c := range h.runner.calls {
			if c.kind == "run" || strings.Contains(strings.Join(c.args, " "), "is-active") {
				t.Fatalf("a command acted on a unit cirak did not write: %+v", c)
			}
		}
	})
	t.Run("launchd agent", func(t *testing.T) {
		h := newServiceHarness(t)
		h.goos = "darwin"
		plist := filepath.Join(h.home, "Library", "LaunchAgents", agentLabel+".plist")
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(plist, []byte("<plist><dict/></plist>\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runService("stop", []string{"--force"}, h.deps())
		for _, c := range h.runner.calls {
			if c.kind == "run" || (len(c.args) > 0 && c.args[0] == "print") {
				t.Fatalf("a command acted on an agent cirak did not write: %+v", c)
			}
		}
	})
	t.Run("status asks nothing about it either", func(t *testing.T) {
		h := newServiceHarness(t)
		sysDir, _ := d40Dirs(t, h)
		noUserManager(h)
		h.uid = 0
		if err := os.WriteFile(filepath.Join(sysDir, "cirak-root.service"), []byte(foreign), 0o644); err != nil {
			t.Fatal(err)
		}
		h.runner.output["systemctl is-active cirak-root.service"] = "active\n"
		runService("status", nil, h.deps())
		for _, c := range h.runner.calls {
			if strings.Contains(strings.Join(c.args, " "), "is-active") {
				t.Fatalf("status probed a unit cirak did not write: %+v", c)
			}
		}
		if strings.Contains(h.out.String(), "running: yes") {
			t.Errorf("status reported a foreign unit as cirak's:\n%s", h.out.String())
		}
	})
	t.Run("a marked unit is still stopped", func(t *testing.T) {
		h := newServiceHarness(t)
		markedUserUnit(t, h)
		h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
		h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
		if code := runService("stop", nil, h.deps()); code != 0 || !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
			t.Fatalf("exit %d: %+v\n%s", code, h.runner.calls, h.all())
		}
	})
}

func TestR672TheRestartPathsOfConnectAndTokenRotateInheritTheMarkerRule(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	if err := os.WriteFile(filepath.Join(sysDir, "cirak-root.service"), []byte("[Unit]\nDescription=other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.runner.output["systemctl is-active cirak-root.service"] = "active\n"
	s := &service{d: h.deps(), cfg: h.cfg}
	if err := s.stop(context.Background(), true); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if h.runner.has("run", "systemctl", "stop", "cirak-root.service") {
		t.Fatal("the shared stop acted on a unit cirak did not write")
	}
}

// ---- #674 F2: the marker must be in the header the renderers write ----

func TestR672TheMarkerMustBeInTheHeaderNotAnywhereInTheFile(t *testing.T) {
	ours := map[string]string{
		"user unit header":     userUnitHeader + "[Unit]\n",
		"init unit header":     "# " + initServiceMarker + " (ADR-027 section 2 item 5).\n[Unit]\n",
		"plist comment":        "<?xml version=\"1.0\"?>\n<!DOCTYPE plist>\n<!-- " + userServiceMarker + " (ADR-027). -->\n<plist/>\n",
		"bare first line":      userServiceMarker + "\n[Unit]\n",
		"rendered root unit":   mustR(renderRootSystemUnit(userUnitOptions{Binary: "/usr/bin/cirak", ConfigPath: "/c.json"})),
		"rendered user unit":   mustR(renderUserUnit(userUnitOptions{Binary: "/usr/bin/cirak", ConfigPath: "/c.json"})),
		"rendered init plist":  mustR(renderPlist(plistOptions{Label: "x", Binary: "/b", ConfigPath: "/c", LogDir: "/l"})),
		"rendered start plist": mustR(renderPlist(plistOptions{Label: "x", Binary: "/b", ConfigPath: "/c", LogDir: "/l", WrittenBy: "cirak start"})),
	}
	for name, data := range ours {
		if !hasServiceMarker([]byte(data)) {
			t.Errorf("%s is ours but was not recognised:\n%s", name, data)
		}
	}
	notOurs := map[string]string{
		"trailing comment":   "[Unit]\nDescription=x\n[Service]\nExecStart=/bin/true\nExecStartPre=/bin/true\n# " + userServiceMarker + "\n",
		"in a description":   "[Unit]\nDescription=" + userServiceMarker + "\n",
		"line five":          "a\nb\nc\nd\n# " + userServiceMarker + "\n",
		"mid-line, not head": "[Unit]\nExecStart=/bin/echo " + userServiceMarker + "\n",
		"empty":              "",
	}
	for name, data := range notOurs {
		if hasServiceMarker([]byte(data)) {
			t.Errorf("%s was taken for ours:\n%s", name, data)
		}
	}
}

func TestR672AUnitWithATrailingMarkerIsNotRemovedByUninstall(t *testing.T) {
	h := newServiceHarness(t)
	sysDir, _ := d40Dirs(t, h)
	noUserManager(h)
	h.uid = 0
	path := filepath.Join(sysDir, "cirak-root.service")
	data := "[Unit]\nDescription=x\n[Service]\nExecStart=/bin/true\nExecStartPre=/bin/true\n# " + userServiceMarker + "\n"
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	runService("uninstall", []string{"--yes", "--force"}, h.deps())
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a unit with only a trailing marker was removed: %v", err)
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" && strings.Contains(strings.Join(c.args, " "), "disable") {
			t.Fatalf("uninstall disabled it: %+v", c)
		}
	}
}

// ---- #674 F3: a typed password after a rejected file needs its own y/N ----

func TestR672ATypedPasswordAfterARejectedFileNeedsItsOwnConfirmation(t *testing.T) {
	run := func(t *testing.T, confirm string) *ih {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.owner = map[int]ownerState{4097: ownerForeign}
		h.server = authServer("ocuser", "good")
		h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
		h.passwords = []string{"good"}
		// the root, then (the file credential is rejected) the typed password's y/N, the user name, the summary
		h.stdin = strings.Join([]string{ws, confirm, "ocuser", ""}, "\n") + "\n"
		h.init("--opencode-url", "http://127.0.0.1:4097", "--opencode-password-file", h.pwFile("wrong\n"))
		return h
	}
	t.Run("no: nothing typed is sent", func(t *testing.T) {
		h := run(t, "n")
		for _, c := range h.probeCalls {
			if c.user == "ocuser" || c.password == "good" {
				t.Fatalf("a typed password reached the foreign listener without a yes: %+v", c)
			}
		}
		if !strings.Contains(h.out.String(), "Send the password you type to it? [y/N]") {
			t.Errorf("no question before the typed attempt:\n%s", h.out.String())
		}
		h.nothingWritten()
	})
	t.Run("yes: the typed password goes after the question", func(t *testing.T) {
		h := run(t, "y")
		if last := h.probeCalls[len(h.probeCalls)-1]; last.password != "good" {
			t.Fatalf("the confirmed typed password was not used: %+v", h.probeCalls)
		}
		if !strings.Contains(h.out.String(), "Send the password you type to it? [y/N]") {
			t.Errorf("no question:\n%s", h.out.String())
		}
	})
}

// ---- #673 P3-1 / #674 F4: the owning uid is recorded and compared ----

func TestR672AChangeToAnotherForeignUidAfterApprovalSendsNothing(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4097: ownerForeign}
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	n := 0
	d := h.deps()
	d.listenUID = func(port int) int {
		if port != 4097 {
			return -1
		}
		n++
		if n <= 1 { // read once when the approval is recorded
			return 1001
		}
		return 1002 // then another user holds the port
	}
	code := runInit(h.s2yes("--opencode-url", "http://127.0.0.1:4097", "--opencode-password-file", h.pwFile("envpw\n")), d)
	for _, c := range h.probeCalls {
		if c.password != "" {
			t.Fatalf("a credential was sent after the owner changed to another uid: %+v (exit %d)", c, code)
		}
	}
	if code == 0 {
		t.Errorf("init succeeded although the listener changed hands:\n%s", h.all())
	}
	h.nothingWritten()
}

func TestR672TheSameForeignUidKeepsWorking(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4097: ownerForeign}
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	d := h.deps()
	d.listenUID = func(port int) int { return 1001 }
	if code := runInit(h.s2yes("--opencode-url", "http://127.0.0.1:4097", "--opencode-password-file", h.pwFile("envpw\n")), d); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
}

func TestR672ProcNetListenUID(t *testing.T) {
	text := r672ProcHead + r672ProcLine("0100007F", 4097, "0A", 1001) + r672ProcLine("0100007F", 4098, "0A", 1001) + r672ProcLine("0100007F", 4098, "0A", 1002) + r672ProcLine("0100007F", 4099, "01", 1001)
	if got := procNetListenUID(text, 4097); got != 1001 {
		t.Errorf("4097: %d", got)
	}
	if got := procNetListenUID(text, 4098); got != -2 {
		t.Errorf("two uids on one port must be ambiguous: %d", got)
	}
	if got := procNetListenUID(text, 4099); got != -1 {
		t.Errorf("not listening: %d", got)
	}
	if got := procNetListenUID(text, 5000); got != -1 {
		t.Errorf("nothing there: %d", got)
	}
}

// ---- #673 P3-3: the root warning is on standard error, exactly once ----

func TestR672TheRootWarningIsOnStderrOnceAndStdoutIsUnchanged(t *testing.T) {
	for _, sub := range []string{"status", "start", "stop", "uninstall"} {
		h := newServiceHarness(t)
		d40Dirs(t, h)
		h.uid = 0
		h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
		runService(sub, []string{"--force", "--yes"}, h.deps())
		if strings.Count(h.errb.String(), wantRootWarning) != 1 || strings.Contains(h.out.String(), wantRootWarning) {
			t.Errorf("%s: stderr %q stdout %q", sub, h.errb.String(), h.out.String())
		}
	}
	c := newConnectHarness(t)
	c.uid = 0
	c.run()
	if strings.Count(c.errb.String(), wantRootWarning) != 1 || strings.Contains(c.out.String(), wantRootWarning) {
		t.Errorf("connect: stderr %q stdout %q", c.errb.String(), c.out.String())
	}
	r := newRotHarness(t)
	r.uid = 0
	r.rotate()
	if strings.Count(r.errb.String(), wantRootWarning) != 1 || strings.Contains(r.out.String(), wantRootWarning) {
		t.Errorf("token rotate: stderr %q stdout %q", r.errb.String(), r.out.String())
	}
}

// ---- cosmetic: the message names the source the operator used ----

func TestR672ThePasswordFileMessageNamesTheActualSource(t *testing.T) {
	h := newIH(t)
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	missing := filepath.Join(h.base, "no-such-file")
	h.init(h.s2yes("--opencode-password-file", missing)...)
	if !strings.Contains(h.all(), "--opencode-password-file") || strings.Contains(h.all(), "named by OPENCODE_SERVER_PASSWORD_FILE") {
		t.Errorf("the message names the wrong source:\n%s", h.all())
	}
	h2 := newIH(t)
	h2.server = authServer("envuser", "envpw")
	h2.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h2.env["OPENCODE_SERVER_PASSWORD_FILE"] = missing
	h2.init(h2.s2yes()...)
	if !strings.Contains(h2.all(), "named by OPENCODE_SERVER_PASSWORD_FILE") {
		t.Errorf("the environment source must still be named:\n%s", h2.all())
	}
}

func mustR(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}

const r672ProcHead = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func r672ProcLine(addr string, port int, st string, uid int) string {
	return fmt.Sprintf("   0: %s:%04X 00000000:0000 %s 00000000:00000000 00:00000000 00000000 %5d        0 12345 1 0000000000000000 100 0 0 10 0\n", addr, port, st, uid)
}

func TestR672TheRestartGuardAndTheRotationNeverProbeAUnitCirakDidNotWrite(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=someone else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	s := &service{d: h.deps(), cfg: h.cfg}
	if running, err := s.bridgeRunning(context.Background()); err != nil || running {
		t.Fatalf("bridgeRunning = %v, %v for a unit cirak did not write", running, err)
	}
	r := newRotHarness(t)
	if err := os.WriteFile(filepath.Join(r.home, ".config", "systemd", "user", "cirak.service"), []byte("[Unit]\nDescription=other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	rot := &rotation{d: r.deps2(), cfg: r.cfg, f: tokenFlags{restart: true}}
	active, _, err := rot.serviceActive(context.Background(), &service{d: r.deps(), cfg: r.cfg})
	if err != nil || active {
		t.Fatalf("serviceActive = %v, %v for a unit cirak did not write", active, err)
	}
	for _, hh := range []*serviceHarness{h, r.serviceHarness} {
		for _, c := range hh.runner.calls {
			if strings.Contains(strings.Join(c.args, " "), "is-active") {
				t.Fatalf("a unit cirak did not write was probed: %+v", c)
			}
		}
	}
}
