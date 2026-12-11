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

// Review #1105 P3-4: "current" is said only for a unit whose process was read and runs the installed binary; an active unit whose pid or exe cannot be read, or
// that runs another binary, is "active (binary not checked)".
func TestStatusDoesNotCallAnUnreadableUnitCurrent(t *testing.T) {
	for name, setup := range map[string]func(h *serviceHarness){
		"the exe cannot be read": func(h *serviceHarness) { delete(h.procExe, 4242) },
		"another binary":         func(h *serviceHarness) { h.procExe[4242] = "/opt/other/cirak" },
		"the pid is not a number": func(h *serviceHarness) {
			h.runner.output["systemctl --user show -p MainPID --value cirak-console.service"] = "n/a\n"
		},
	} {
		h := newServiceHarness(t)
		h.twoUnits(h.exe)
		setup(h)
		if code := runService("status", nil, h.deps()); code != 0 {
			t.Fatalf("%s: exit %d", name, code)
		}
		out := h.out.String()
		if strings.Contains(out, "unit cirak-console.service: current") || !strings.Contains(out, "unit cirak-console.service: active (binary not checked)") {
			t.Errorf("%s: %s", name, out)
		}
		if !strings.Contains(out, "unit cirak.service: current") {
			t.Errorf("%s: the readable unit is no longer current: %s", name, out)
		}
	}
}

// Review #1105 P3-5: a failing unit listing does not fail the restart, but it is said.
func TestRestartSaysWhenItCouldNotListTheUnits(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe + " (deleted)")
	h.runner.errs[listUnitsKey] = errors.New("exit status 1")
	if code := runService("restart", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.errb.String(), "could not list the cirak user units") || !strings.Contains(h.errb.String(), "cirak status") {
		t.Fatalf("the failed listing is not said:\n%s", h.errb.String())
	}
}

// Review #1105 P3-6 (a): MainPID 0 (a stopped unit) is never looked up in /proc.
func TestAUnitWithMainPIDZeroIsNotStale(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe)
	h.runner.output["systemctl --user show -p MainPID --value cirak-console.service"] = "0\n"
	h.procExe[0] = h.exe + " (deleted)"
	units, err := (&service{d: h.deps(), cfg: h.cfg}).cirakUnits(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range units {
		if u.Name == "cirak-console.service" && (u.Stale || u.Checked) {
			t.Fatalf("a unit with MainPID 0 was looked up: %+v", u)
		}
	}
}
