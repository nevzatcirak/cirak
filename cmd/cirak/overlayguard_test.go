package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// SETTINGS-S1 (3/3): the overlay is merged between the environment and the operator's file; a change that a start would refuse is put back by the guard that runs before the start.
type guardFix struct {
	*fixture
	set string
}

func newGuardFix(t *testing.T) *guardFix {
	f := newFixture(t)
	set := filepath.Join(f.dir, "settings")
	f.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"},"settings":{"dir":"`+set+`"},"server":{"read_only":false}}`)
	return &guardFix{f, set}
}

func (g *guardFix) guard(t *testing.T) (string, int) {
	var out, errb bytes.Buffer
	code := runConfigDeps([]string{"overlay-guard"}, doctorDeps{getenv: envFn(map[string]string{"CIRAK_CONFIG": g.cfg}), uid: os.Geteuid(), now: time.Now, stdout: &out, stderr: &errb, showUnit: prodShowUnit, readFile: osReadEnvFile, stageDir: prodStageDir})
	return out.String() + errb.String(), code
}

func TestTheOverlayIsMergedBetweenTheEnvironmentAndTheOperatorsFile(t *testing.T) {
	g := newGuardFix(t)
	if err := config.ApplyOverlay(g.set, []byte(`{"server":{"read_only":true}}`), nil, "owner", time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	ld, err := loadEffective(serveFlags{config: g.cfg}, envFn(nil), uint32(os.Geteuid()), func() (string, error) { return g.dir, nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := ld.res.Get("CIRAK_READ_ONLY"); got != "1" || ld.res.Source["server.read_only"] != config.FromOverlay {
		t.Errorf("the overlay does not win over the file: %q %v", got, ld.res.Source["server.read_only"])
	}
	if ld.res.Source["token.file"] != config.FromFile {
		t.Error("the file lost a key the overlay does not carry")
	}
	// the environment wins over the overlay when they agree on nothing: a differing guarded key is a refusal naming the overlay
	if _, err := loadEffective(serveFlags{config: g.cfg}, envFn(map[string]string{"CIRAK_READ_ONLY": "0"}), uint32(os.Geteuid()), func() (string, error) { return g.dir, nil }); err == nil || !strings.Contains(err.Error(), "overlay") {
		t.Errorf("env against overlay: %v", err)
	}
}

func TestTheGuardPutsTheOldOverlayBackWhenTheCheckRefusesTheNewOne(t *testing.T) {
	g := newGuardFix(t)
	good := `{"server":{"read_only":true}}`
	if err := config.ApplyOverlay(g.set, []byte(good), nil, "o", time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	config.KeepOverlay(g.set)
	// a change that parses but that the check refuses: a root over the token (the floor)
	bad := `{"acl":{"roots":["` + g.dir + `"]}}`
	if err := config.ApplyOverlay(g.set, []byte(bad), nil, "o", time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	out, code := g.guard(t)
	if code != 0 || !strings.Contains(out, "rolled_back: start_refused") || !strings.Contains(out, "REFUSED") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(g.set, config.OverlayName)); string(b) != good {
		t.Errorf("not put back: %s", b)
	}
	if p, _ := config.ReadPending(g.set); p != nil {
		t.Error("the record stays")
	}
	if strings.Contains(out, g.dir) {
		t.Errorf("a path in the output:\n%s", out)
	}
}

func TestTheGuardLeavesAGoodChangePendingAndDoesNothingWithoutOne(t *testing.T) {
	g := newGuardFix(t)
	if out, code := g.guard(t); code != 0 || out != "" {
		t.Errorf("nothing pending: %d %q", code, out)
	}
	if err := config.ApplyOverlay(g.set, []byte(`{"server":{"read_only":true}}`), nil, "o", time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if out, code := g.guard(t); code != 0 || strings.Contains(out, "rolled_back") {
		t.Errorf("a good change: %d %q", code, out)
	}
	if p, _ := config.ReadPending(g.set); p == nil {
		t.Error("a good change was dropped: only the owner's keep ends it")
	}
}

func TestTheGuardDoesNothingWithoutASettingsDir(t *testing.T) {
	f := newFixture(t)
	f.write(t, cleanConfig)
	var out, errb bytes.Buffer
	if code := runConfigDeps([]string{"overlay-guard"}, doctorDeps{getenv: envFn(map[string]string{"CIRAK_CONFIG": f.cfg}), uid: os.Geteuid(), now: time.Now, stdout: &out, stderr: &errb}); code != 0 || out.Len() != 0 {
		t.Errorf("%d %q", code, out.String())
	}
	if code := runConfigDeps([]string{"overlay-guard", "x"}, doctorDeps{getenv: envFn(nil), stdout: &out, stderr: &errb}); code != 2 {
		t.Errorf("an argument: %d", code)
	}
}

// The units that cirak writes run the guard before the start; a unit without it is named as such (the console refuses to change settings there).
func TestTheUnitsRunTheGuardBeforeTheStart(t *testing.T) {
	full, err := renderFullUnit(unitOptions{User: "cirak", Group: "cirak", ConfigPath: "/etc/cirak/config.json", TokenPath: "/etc/cirak/token", Binary: "/usr/local/bin/cirak"})
	if err != nil {
		t.Fatal(err)
	}
	user, _ := renderUserUnit(userUnitOptions{Binary: "/usr/local/bin/cirak", ConfigPath: "/home/u/c.json"})
	root, _ := renderRootSystemUnit(userUnitOptions{Binary: "/usr/local/bin/cirak", ConfigPath: "/root/c.json"})
	for name, u := range map[string]string{"full": full, "user": user, "root": root} {
		if !unitHasOverlayGuard(u) || !strings.Contains(u, "ExecStartPre=-/usr/local/bin/cirak config overlay-guard") {
			t.Errorf("%s: no guard:\n%s", name, u)
		}
	}
	// the drop-in over the packaged unit may not redefine ExecStart-lines (TestDropInOnlyAddsWhatTheInstallNeeds): a host with the packaged unit has no guard and is told so
	if drop, err := renderDropIn(unitOptions{User: "cirak", Group: "cirak", ConfigPath: "/etc/cirak/config.json", TokenPath: "/etc/cirak/token"}); err != nil || unitHasOverlayGuard(drop) {
		t.Errorf("the drop-in: %v", err)
	}
	if unitHasOverlayGuard("[Service]\nExecStart=/usr/local/bin/cirak serve\n") || unitHasOverlayGuard("ExecStartPre=/bin/true\n") {
		t.Error("a unit without the guard has one")
	}
}

// An overlay that makes the configuration unreadable (the operator locked the key after the change) is the case the guard is for: it must still find the settings dir and put the change back.
func TestTheGuardPutsBackAnOverlayThatMakesTheConfigurationUnreadable(t *testing.T) {
	g := newGuardFix(t)
	if err := config.ApplyOverlay(g.set, []byte(`{"server":{"read_only":true}}`), nil, "o", time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	g.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"},"settings":{"dir":"`+g.set+`"},"console":{"locked_keys":["server.read_only"]}}`)
	out, code := g.guard(t)
	if code != 0 || !strings.Contains(out, "rolled_back: start_refused") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(g.set, config.OverlayName)); err == nil {
		t.Error("the overlay stays")
	}
}
