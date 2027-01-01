package main

import (
	"errors"
	"strings"
	"testing"
)

// CONSOLE-STAYS (#3126): a console unit that is installed, enabled and down is said in plain words (status, doctor) and started (restart, upgrade). Fake systemctl only.

const consoleShowKey = "systemctl --user show -p LoadState -p UnitFileState -p ActiveState cirak-console.service"

func (h *serviceHarness) consoleIs(load, file, active string) {
	h.runner.output[consoleShowKey] = "LoadState=" + load + "\nUnitFileState=" + file + "\nActiveState=" + active + "\n"
}

func TestParseConsoleUnitReadsTheThreeStates(t *testing.T) {
	for _, c := range []struct {
		in                       string
		inst, enabled, act, down bool
	}{
		{"LoadState=loaded\nUnitFileState=enabled\nActiveState=inactive\n", true, true, false, true},
		{"LoadState=loaded\nUnitFileState=enabled\nActiveState=failed\n", true, true, false, true},
		{"LoadState=loaded\nUnitFileState=enabled\nActiveState=active\n", true, true, true, false},
		{"LoadState=loaded\nUnitFileState=enabled\nActiveState=activating\n", true, true, true, false},
		{"LoadState=loaded\nUnitFileState=disabled\nActiveState=inactive\n", true, false, false, false},
		{"LoadState=not-found\nUnitFileState=\nActiveState=inactive\n", false, false, false, false},
	} {
		u := parseConsoleUnit(c.in)
		if u.Installed != c.inst || u.Enabled != c.enabled || u.Active != c.act || u.Down() != c.down {
			t.Errorf("%q: %+v", c.in, u)
		}
	}
}

func TestStatusSaysAConsoleThatIsEnabledButDownAndWhatToDo(t *testing.T) {
	h := newServiceHarness(t)
	h.consoleIs("loaded", "enabled", "inactive")
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	o := h.out.String()
	for _, want := range []string{"console: NOT running", "Bad Gateway", "cirak restart", "journalctl --user -u cirak-console"} {
		if !strings.Contains(o, want) {
			t.Errorf("status lacks %q:\n%s", want, o)
		}
	}
}

func TestStatusSaysARunningConsoleAndNothingWhenThereIsNone(t *testing.T) {
	h := newServiceHarness(t)
	h.consoleIs("loaded", "enabled", "active")
	runService("status", nil, h.deps())
	if !strings.Contains(h.out.String(), "console: running") {
		t.Errorf("no running line:\n%s", h.out.String())
	}
	h = newServiceHarness(t)
	h.consoleIs("not-found", "", "inactive")
	runService("status", nil, h.deps())
	if strings.Contains(h.out.String(), "console:") {
		t.Errorf("a line for a console that is not installed:\n%s", h.out.String())
	}
	h = newServiceHarness(t)
	h.consoleIs("loaded", "disabled", "inactive")
	runService("status", nil, h.deps())
	if strings.Contains(h.out.String(), "console:") {
		t.Errorf("a line for a console that is not enabled:\n%s", h.out.String())
	}
}

func TestRestartStartsAConsoleThatIsEnabledAndDownButNotOneThatIsNot(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleIs("loaded", "enabled", "failed")
	if code := runService("restart", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "start", "cirak-console.service") || !strings.Contains(h.out.String(), "started cirak-console.service") {
		t.Fatalf("the down console was not started: %+v\n%s", h.runner.calls, h.all())
	}
	for _, st := range [][3]string{{"loaded", "enabled", "active"}, {"loaded", "disabled", "inactive"}, {"not-found", "", "inactive"}} {
		h = newServiceHarness(t)
		h.twoUnits(h.exe)
		h.consoleIs(st[0], st[1], st[2])
		runService("restart", []string{"--force"}, h.deps())
		if h.runner.has("run", "systemctl", "--user", "start", "cirak-console.service") {
			t.Errorf("%v: the console was started", st)
		}
	}
}

func TestARestartThatCannotStartTheConsoleNamesTheCommandByHand(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleIs("loaded", "enabled", "inactive")
	h.runner.errs["systemctl --user start cirak-console.service"] = errors.New("boom")
	code := runService("restart", []string{"--force"}, h.deps())
	if code == 0 || !strings.Contains(h.all(), "systemctl --user start cirak-console.service") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
}
