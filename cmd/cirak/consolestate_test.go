package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// CONSOLE-STAYS (#3126): a console unit that is installed, enabled and down is said in plain words (status, doctor) and started (restart, upgrade). Fake systemctl only.

const consoleShowKey = "systemctl --user show -p LoadState -p UnitFileState -p ActiveState -p SubState cirak-console.service"

func (h *serviceHarness) consoleIs(load, file, active string) {
	h.runner.output[consoleShowKey] = "LoadState=" + load + "\nUnitFileState=" + file + "\nActiveState=" + active + "\n"
}

// consoleSub is consoleIs with the manager's SubState (auto-restart: its delay before the next start).
func (h *serviceHarness) consoleSub(load, file, active, sub string) {
	h.runner.output[consoleShowKey] = "LoadState=" + load + "\nUnitFileState=" + file + "\nActiveState=" + active + "\nSubState=" + sub + "\n"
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

// FIX-3139 P2-1: after the start limit the unit is failed (start-limit-hit) and a plain start is refused: reset-failed comes first, is said, and stands in the by-hand text.
func TestAFailedConsoleIsResetBeforeItIsStartedAndTheHandTextSaysSo(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleIs("loaded", "enabled", "failed")
	if code := runService("restart", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	var reset, start = -1, -1
	for i, c := range h.runner.calls {
		j := c.kind + " " + c.name + " " + strings.Join(c.args, " ")
		if strings.HasPrefix(j, "run systemctl --user reset-failed cirak-console.service") {
			reset = i
		}
		if strings.HasPrefix(j, "run systemctl --user start cirak-console.service") {
			start = i
		}
	}
	if reset < 0 || start < 0 || reset > start || !strings.Contains(h.out.String(), "reset the failed state of cirak-console.service") {
		t.Fatalf("reset-failed %d, start %d\n%+v\n%s", reset, start, h.runner.calls, h.all())
	}
	// an inactive (not failed) console is started without a reset
	h = newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleIs("loaded", "enabled", "inactive")
	runService("restart", []string{"--force"}, h.deps())
	if h.runner.has("run", "systemctl", "--user", "reset-failed", "cirak-console.service") {
		t.Error("an inactive console was reset")
	}
	// a start that still fails names both commands by hand
	h = newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleIs("loaded", "enabled", "failed")
	h.runner.errs["systemctl --user start cirak-console.service"] = errors.New("start-limit-hit")
	code := runService("restart", []string{"--force"}, h.deps())
	if code == 0 || !strings.Contains(h.all(), "systemctl --user reset-failed cirak-console.service") || !strings.Contains(h.all(), "systemctl --user start cirak-console.service") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	// and the status line of a failed console carries reset-failed too
	h = newServiceHarness(t)
	h.consoleIs("loaded", "enabled", "failed")
	runService("status", nil, h.deps())
	if !strings.Contains(h.out.String(), "reset-failed") {
		t.Errorf("status of a failed console lacks reset-failed:\n%s", h.out.String())
	}
}

// FIX-3139 P3-1: enabled-runtime is enabled; P3-2: a unit in its restart delay is "restarting", not running and not down.
func TestAConsoleEnabledForThisBootIsEnabledAndOneInItsRestartDelayIsRestarting(t *testing.T) {
	if u := parseConsoleUnit("LoadState=loaded\nUnitFileState=enabled-runtime\nActiveState=inactive\n"); !u.Enabled || !u.Down() {
		t.Errorf("enabled-runtime: %+v", u)
	}
	h := newServiceHarness(t)
	h.consoleSub("loaded", "enabled", "activating", "auto-restart")
	runService("status", nil, h.deps())
	o := h.out.String()
	if !strings.Contains(o, "console: restarting") || strings.Contains(o, "NOT running") || strings.Contains(o, "console: running") {
		t.Errorf("a console in its restart delay:\n%s", o)
	}
	h = newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleSub("loaded", "enabled", "activating", "auto-restart")
	runService("restart", []string{"--force"}, h.deps())
	if h.runner.has("run", "systemctl", "--user", "start", "cirak-console.service") {
		t.Error("a console that restarts by itself was started")
	}
}

// FIX-3139 P3-4: the console start is not skipped when the list of units fails or a stale unit cannot be restarted, and the person is told.
func TestTheConsoleIsStillStartedWhenTheUnitListFailsOrAStaleUnitCannotBeRestarted(t *testing.T) {
	h := newServiceHarness(t)
	h.twoUnits(h.exe)
	h.consoleIs("loaded", "enabled", "failed")
	h.runner.errs["systemctl --user list-units --type=service --all --plain --no-legend --no-pager cirak*.service"] = errors.New("no bus")
	s := &service{d: h.deps()}
	if _, err := s.restartStaleUnits(context.Background(), serviceSystemdUser); err != nil {
		t.Fatalf("a failed list must not fail the restart: %v", err)
	}
	if !h.runner.has("run", "systemctl", "--user", "start", "cirak-console.service") || !strings.Contains(h.all(), "could not list the cirak user units") {
		t.Errorf("the console was skipped or nothing was said:\n%+v\n%s", h.runner.calls, h.all())
	}
	// a stale unit that cannot be restarted: the error names it and the console is still looked after
	h = newServiceHarness(t)
	h.twoUnits(h.exe + " (deleted)")
	h.consoleIs("loaded", "enabled", "failed")
	h.runner.errs["systemctl --user restart cirak-console.service"] = errors.New("boom")
	code := runService("restart", []string{"--force"}, h.deps())
	if code == 0 || !strings.Contains(h.all(), "systemctl --user restart cirak-console.service") || !h.runner.has("run", "systemctl", "--user", "reset-failed", "cirak-console.service") {
		t.Errorf("exit %d\n%+v\n%s", code, h.runner.calls, h.all())
	}
}

// FIX-3139 P2-2: cirak doctor's console line, with the fake runner: down is a warning with the command, running is an ok line, none says nothing.
func TestDoctorSaysTheConsoleIsDownWithTheCommandRunningOrNothing(t *testing.T) {
	for _, c := range []struct {
		name, load, file, active string
		want, not                []string
	}{
		{"down", "loaded", "enabled", "failed", []string{"warn", "console: NOT running", "reset-failed", "cirak restart"}, []string{"result: all checks pass"}},
		{"running", "loaded", "enabled", "active", []string{"console: running (cirak-console.service)"}, []string{"NOT running"}},
		{"none", "not-found", "", "inactive", nil, []string{"console:"}},
		{"disabled", "loaded", "disabled", "inactive", nil, []string{"console:"}},
	} {
		sh := newServiceHarness(t)
		sh.consoleIs(c.load, c.file, c.active)
		h := newDH(t)
		d := h.deps()
		s := &service{d: sh.deps()}
		d.consoleLine = func(ctx context.Context) (string, bool) { return consoleDoctorLine(s, ctx) }
		code := runDoctor([]string{"--config", h.f.cfg}, d)
		o := h.out.String()
		for _, w := range c.want {
			if !strings.Contains(strings.ToLower(o), strings.ToLower(w)) {
				t.Errorf("%s: lacks %q (exit %d):\n%s", c.name, w, code, o)
			}
		}
		for _, w := range c.not {
			if strings.Contains(o, w) {
				t.Errorf("%s: has %q:\n%s", c.name, w, o)
			}
		}
	}
}

// FIX-3139 P2-2: the unit restart that `cirak upgrade` runs at its end is this one: a down console is started by it.
func TestTheUpgradesUnitRestartStartsADownConsole(t *testing.T) {
	h := newServiceHarness(t)
	h.consoleIs("loaded", "enabled", "failed")
	s := &service{d: h.deps()}
	done, err := upgradeRestartUnits(s)(context.Background())
	if err != nil || len(done) != 1 || done[0] != "cirak-console.service" || !h.runner.has("run", "systemctl", "--user", "start", "cirak-console.service") {
		t.Fatalf("done %v err %v\n%+v", done, err, h.runner.calls)
	}
}
