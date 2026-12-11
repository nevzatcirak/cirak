package main

import (
	"errors"
	"strings"
	"testing"
)

// Task #1099 item 1 (live finding, rc.7): after the binary was replaced, `cirak restart` restarted the Bridge, but the separate user unit
// cirak-console.service kept running the OLD binary, so the console changes were never live. restart (and upgrade) now restarts every cirak user unit
// whose process runs the replaced binary, status and doctor name a stale unit, and a unit that cannot be restarted is named.

const listUnitsKey = "systemctl --user list-units --type=service --all --plain --no-legend --no-pager cirak*.service"

func (h *serviceHarness) twoUnits(consoleExe string) {
	h.runner.output[listUnitsKey] = "cirak.service loaded active running Cirak MCP Bridge\n" +
		"cirak-console.service loaded active running Cirak console gate\n" +
		"cirak-old.service loaded inactive dead an unused unit\n" +
		"cirakevil.service loaded active running not a cirak unit name\n" +
		"other.service loaded active running another program\n"
	h.runner.output["systemctl --user show -p MainPID --value cirak.service"] = "4141\n"
	h.runner.output["systemctl --user show -p MainPID --value cirak-console.service"] = "4242\n"
	h.procExe = map[int]string{4141: h.exe, 4242: consoleExe}
}

func TestRestartRestartsAConsoleUnitThatRunsTheReplacedBinary(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe + " (deleted)")
	if code := runService("restart", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "restart", "cirak-console.service") {
		t.Fatalf("the stale console unit was not restarted: %+v", h.runner.calls)
	}
	if !strings.Contains(h.out.String(), "restarted cirak-console.service") {
		t.Fatalf("the restart was not said:\n%s", h.all())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" && len(c.args) >= 3 && c.args[1] == "restart" && c.args[2] != "cirak-console.service" {
			t.Fatalf("another unit was restarted: %v", c.args)
		}
	}
}

func TestRestartLeavesACurrentConsoleUnitAndOtherUnitsAlone(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe) // the console already runs the installed binary
	if code := runService("restart", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" && len(c.args) >= 2 && c.args[1] == "restart" {
			t.Fatalf("a current unit was restarted: %v", c.args)
		}
	}
	if strings.Contains(h.out.String(), "restarted cirak-console") {
		t.Fatal(h.out.String())
	}
}

func TestRestartNamesTheUnitItCouldNotRestart(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe + " (deleted)")
	h.runner.errs["systemctl --user restart cirak-console.service"] = errors.New("exit status 5")
	code := runService("restart", []string{"--force"}, h.deps())
	if code == 0 || !strings.Contains(h.all(), "cirak-console.service") || !strings.Contains(h.all(), "systemctl --user restart cirak-console.service") {
		t.Fatalf("exit %d: the failing unit and the manual command must be named\n%s", code, h.all())
	}
}

func TestStatusNamesAStaleUnit(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe + " (deleted)")
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.out.String(), "stale: cirak-console.service runs a replaced binary") || !strings.Contains(h.out.String(), "cirak restart") {
		t.Fatalf("status does not name the stale unit:\n%s", h.out.String())
	}
	h2 := newServiceHarness(t)
	h2.twoUnits(h2.exe)
	runService("status", nil, h2.deps())
	if strings.Contains(h2.out.String(), "stale:") || !strings.Contains(h2.out.String(), "unit cirak-console.service: current") {
		t.Fatalf("a current unit was reported stale or not at all:\n%s", h2.out.String())
	}
}

// Only units named cirak.service or cirak-<name>.service are looked at, and a unit whose process is not the installed binary (another copy) is not "replaced".
func TestOnlyCirakUnitsRunningTheInstalledBinaryPathCanBeStale(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits("/opt/other/cirak (deleted)") // a deleted binary of some OTHER path
	units, err := (&service{d: h.deps(), cfg: h.cfg}).cirakUnits(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, u := range units {
		names[u.Name] = u.Stale
	}
	if len(names) != 3 || names["cirak-console.service"] || names["cirak.service"] || names["cirak-old.service"] {
		t.Fatalf("%v", names)
	}
}

// Task #1099 item 1: `cirak doctor` warns about a stale unit with the way out, and says nothing when no unit looks at (nil) or all are current.
func TestDoctorWarnsAboutAStaleCirakUnit(t *testing.T) {
	h := newDH(t)
	h.stale = []cirakUnitState{{Name: "cirak.service", Active: true}, {Name: "cirak-console.service", Active: true, Stale: true}}
	code := h.run("--config", h.f.cfg)
	if code != 1 || !strings.Contains(h.out.String(), "stale: cirak-console.service runs a replaced binary") || !strings.Contains(h.out.String(), "cirak restart") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	h2 := newDH(t)
	h2.stale = []cirakUnitState{{Name: "cirak.service", Active: true}, {Name: "cirak-console.service", Active: true}}
	if code := h2.run("--config", h2.f.cfg); code != 0 || !strings.Contains(h2.out.String(), "cirak user units: 2 active, all run the installed binary") {
		t.Fatalf("exit %d\n%s", code, h2.all())
	}
	h3 := newDH(t)
	if h3.run("--config", h3.f.cfg); strings.Contains(h3.out.String(), "cirak user units") {
		t.Fatalf("a doctor without the unit check printed it:\n%s", h3.out.String())
	}
}
