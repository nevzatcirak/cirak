package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R676-FIX-2 (#682): the merge of main (#672, D40) into #676. P3-3 of review #678, and the integration of the two
// features: an enumerated own port with an unreadable owner (macOS) and the credential gates of D40.

// ---- #678 P3-3: root with no config prints exactly the one line, no warning ----

func TestR682RootWithNoConfigPrintsExactlyTheOneLine(t *testing.T) {
	for _, sub := range []string{"start", "status"} {
		h := newServiceHarness(t)
		h.cfg.Path = ""
		h.uid = 0
		if code := runService(sub, nil, h.deps()); code == 0 {
			t.Errorf("root %s with no config exited 0", sub)
		}
		if got := strings.TrimSpace(h.all()); got != noConfigWant {
			t.Errorf("root %s printed %q, want exactly the one line", sub, got)
		}
		if h.out.Len() != 0 {
			t.Errorf("root %s wrote to standard output: %q", sub, h.out.String())
		}
	}
	c := newConnectHarness(t)
	c.cfg.Path = ""
	c.uid = 0
	if code := c.run(); code == 0 {
		t.Error("root connect with no config exited 0")
	}
	if got := strings.TrimSpace(c.out.String() + c.errb.String()); got != noConfigWant {
		t.Errorf("root connect printed %q", got)
	}
	r := newRotHarness(t)
	r.cfg.Path = ""
	r.uid = 0
	if code := r.rotate(); code == 0 {
		t.Error("root token rotate with no config exited 0")
	}
	if got := strings.TrimSpace(r.all()); got != noConfigWant {
		t.Errorf("root token rotate printed %q", got)
	}
}

func TestR682RootStopWithNoConfigStillWarnsOnceAndStopsOnlyACirakUnit(t *testing.T) {
	// stop is exempt from the no-config gate (#678 P3-5), so root's warning is printed once on stderr as everywhere
	h := newServiceHarness(t)
	markedUserUnit(t, h)
	h.cfg.Path = ""
	h.uid = 0
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	if code := runService("stop", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if strings.Count(h.errb.String(), wantRootWarning) != 1 || strings.Contains(h.out.String(), wantRootWarning) {
		t.Errorf("stderr %q stdout %q", h.errb.String(), h.out.String())
	}
}

// ---- the two features together: stop with no config never acts on an unmarked unit ----

func TestR682StopWithNoConfigNeverActsOnAnUnmarkedUnit(t *testing.T) {
	h := newServiceHarness(t)
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=someone else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.cfg.Path = ""
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	if code := runService("stop", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" || strings.Contains(strings.Join(c.args, " "), "is-active") {
			t.Fatalf("stop acted on a unit cirak did not write: %+v", c)
		}
	}
	if !strings.Contains(h.all(), "was not written by cirak") {
		t.Errorf("no explanation:\n%s", h.all())
	}
}

func TestR682TheOwnServiceWarningSuppressionUsesTheSameHeaderRuleAsTheGates(t *testing.T) {
	// a unit whose marker is only a trailing comment is neither "ours" for stop nor for the R2-6 suppression
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config", "cirak")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(cfgDir, "config.json")
	if err := os.WriteFile(cfg, []byte(`{"server":{"listen":"127.0.0.1:8080"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[Unit]\nA=1\nB=2\nC=3\nD=4\n[Service]\nEnvironment=CIRAK_CONFIG=" + cfg + "\n# " + userServiceMarker + "\n"
	if err := os.WriteFile(unit, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		switch k {
		case "INVOCATION_ID":
			return "abc"
		case "CIRAK_CONFIG":
			return cfg
		}
		return ""
	}
	l, err := loadEffective(serveFlags{}, env, uint32(os.Geteuid()), func() (string, error) { return home, nil })
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range l.warnings {
		found = found || strings.Contains(w, "a service should use")
	}
	if !found {
		t.Errorf("a trailing-comment marker suppressed the warning: %v", l.warnings)
	}
}

// ---- the integration: an enumerated own port with an unreadable owner meets the D40 credential gates ----

func macHarness(t *testing.T) *ih {
	t.Helper()
	h := newIH(t)
	h.server = serverOn(":4196", "envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	return h
}

func TestR682MacEnumeratedOwnPortReceivesTheCredentialOnlyAfterTheUnauthenticatedProbe(t *testing.T) {
	h := macHarness(t)
	h.ownerFn = func(int) ownerState { return ownerUnknown } // no /proc owner lookup, as on macOS
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return []ownPort{{4196, "127.0.0.1"}} }
	d.listenUID = func(int) int { return -1 }
	if code := runInit(h.s2yes(), d); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"url": "http://127.0.0.1:4196"`) {
		t.Fatalf("the own port was not chosen:\n%s", h.configJSON())
	}
	if len(h.probeCalls) < 2 || h.probeCalls[0].password != "" || h.probeCalls[len(h.probeCalls)-1].password != "envpw" {
		t.Errorf("the credential must follow an unauthenticated probe: %+v", h.probeCalls)
	}
}

func TestR682MacEnumeratedPortNowReportedByAnotherUidAtTheReReadGetsNoCredential(t *testing.T) {
	h := macHarness(t)
	n := 0
	h.ownerFn = func(port int) ownerState {
		if port != 4196 {
			return ownerNone
		}
		n++
		if n <= 2 { // detection, the first credential gate: no owner lookup here
			return ownerUnknown
		}
		return ownerForeign // the re-read right before the credential: a different uid holds the port
	}
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return []ownPort{{4196, "127.0.0.1"}} }
	d.listenUID = func(int) int { return 2002 }
	code := runInit(h.s2yes(), d)
	for _, c := range h.probeCalls {
		if c.password != "" {
			t.Fatalf("a credential reached a port that another uid took over: %+v (exit %d)", c, code)
		}
	}
	if code == 0 {
		t.Errorf("init succeeded although the port changed hands:\n%s", h.all())
	}
	h.nothingWritten()
}

func TestR682MacEnumeratedPortThatLeavesTheCallersListGetsNoCredential(t *testing.T) {
	h := macHarness(t)
	h.ownerFn = func(int) ownerState { return ownerUnknown }
	calls := 0
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort {
		calls++
		if calls == 1 {
			return []ownPort{{4196, "127.0.0.1"}}
		}
		return []ownPort{{4300, "127.0.0.1"}} // the caller owns another port now, not this one
	}
	runInit(h.s2yes(), d)
	for _, c := range h.probeCalls {
		if c.password != "" {
			t.Fatalf("a credential was sent to a port that left the caller's list: %+v", c)
		}
	}
}

func TestR682TheSummaryEditStillNeverLaundersAnEnumeratedPortIntoAnExplicitURL(t *testing.T) {
	// the merged tree keeps the summary edit in typedURL: a foreign 4097 typed there gets no credential even though
	// the first choice came from the enumeration
	h := newIH(t)
	h.owner = map[int]ownerState{4196: ownerSame, 4097: ownerForeign}
	h.server = func(u, user, pw string) openCodeProbe {
		if (strings.Contains(u, ":4097") || strings.Contains(u, ":4196")) && user == "envuser" && pw == "envpw" {
			return openCodeProbe{Reachable: true}
		}
		if strings.Contains(u, ":4097") || strings.Contains(u, ":4196") {
			return openCodeProbe{Unauthorized: true}
		}
		return openCodeProbe{}
	}
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.stdin = strings.Join([]string{ws, "opencode", "http://127.0.0.1:4097", ""}, "\n") + "\n"
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return []ownPort{{4196, "127.0.0.1"}} }
	runInit(nil, d)
	for _, c := range h.probeCalls {
		if strings.Contains(c.url, ":4097") && c.password != "" {
			t.Fatalf("the summary edit launders a typed URL into an explicit one: %+v", c)
		}
	}
}
