package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Task #1733 (FIX-STOPREASON): the two P2 findings of review #1717 on PR #1713, and its P3s.

func execArgv(argv string) string {
	return "ExecStart={ path=/usr/bin/systemctl ; argv[]=" + argv + " ; ignore_errors=no ; status=0/0 }\n"
}

// P2-1: "names cirak.service" is not "acts on it". A unit is a cause only when one argv has a stopping verb, the unit's name after it, --user, and no other manager's address.
func TestAFirewallUnitIsACauseOnlyWhenItStopsThisBridgesUnit(t *testing.T) {
	blamed := map[string]string{
		"stop, machine=":               execArgv("/usr/bin/systemctl --user --machine=cirak@.host stop cirak.service cirak-console.service"),
		"stop, -M value":               execArgv("/usr/bin/systemctl --user -M cirak@.host stop cirak.service"),
		"stop, --machine value":        execArgv("/usr/bin/systemctl --user --machine cirak@.host stop cirak.service"),
		"stop, no machine":             execArgv("/usr/bin/systemctl --user stop cirak.service"),
		"kill":                         execArgv("/usr/bin/systemctl --user kill cirak.service"),
		"restart":                      execArgv("/usr/bin/systemctl --user restart cirak.service"),
		"try-restart":                  execArgv("/usr/bin/systemctl --user try-restart cirak.service"),
		"reload-or-restart":            execArgv("/usr/bin/systemctl --user reload-or-restart cirak.service"),
		"disable --now":                execArgv("/usr/bin/systemctl --user disable --now cirak.service"),
		"mask --now":                   execArgv("/usr/bin/systemctl --user mask --now cirak.service"),
		"a harmless command first":     execArgv("/usr/bin/systemctl --user is-active cirak.service") + execArgv("/usr/bin/systemctl --user stop cirak.service"),
		"through a shell":              execArgv("/bin/sh -c systemctl --user stop cirak.service"),
		"ExecStartPost, not ExecStart": "ExecStartPost={ path=/usr/bin/systemctl ; argv[]=/usr/bin/systemctl --user stop cirak.service ; }\n",
	}
	info := map[string]string{
		"another user's Bridge (E's probe 1)": execArgv("/usr/bin/systemctl --user --machine=other@.host stop cirak.service"),
		"another user, -M":                    execArgv("/usr/bin/systemctl --user -M other@.host stop cirak.service"),
		"another user, -Mvalue":               execArgv("/usr/bin/systemctl --user -Mother@.host stop cirak.service"),
		"another host":                        execArgv("/usr/bin/systemctl --user --host=ops@far stop cirak.service"),
		"another host, -H":                    execArgv("/usr/bin/systemctl --user -H ops@far stop cirak.service"),
		"is-active (E's probe 2)":             execArgv("/usr/bin/systemctl --user is-active cirak.service"),
		"cat of the unit file (E's probe 3)":  execArgv("/bin/cat /home/cirak/.config/systemd/user/cirak.service"),
		"status":                              execArgv("/usr/bin/systemctl --user status cirak.service"),
		"show":                                execArgv("/usr/bin/systemctl --user show cirak.service"),
		"start":                               execArgv("/usr/bin/systemctl --user start cirak.service"),
		"disable without --now":               execArgv("/usr/bin/systemctl --user disable cirak.service"),
		"the system manager's cirak.service":  execArgv("/usr/bin/systemctl stop cirak.service"),
		"the verb after the unit":             execArgv("/usr/bin/systemctl --user cat cirak.service stop"),
		"a stop of the console unit only":     execArgv("/usr/bin/systemctl --user stop cirak-console.service"),
	}
	run := func(name, exec string) stopReport {
		h := fcHarness(t)
		h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
		h.firewallNear(exec)
		s := &service{d: h.deps(), cfg: h.cfg}
		return s.stopReason(context.Background())
	}
	for name, exec := range blamed {
		if r := run(name, exec); r.Kind != "firewall" {
			t.Errorf("%s: not blamed: %+v", name, r)
		}
	}
	for name, exec := range info {
		r := run(name, exec)
		if r.Kind == "firewall" || r.Level == "warn" || !strings.Contains(r.Text, "ran near the stop") {
			t.Errorf("%s: must be information only: %+v", name, r)
		}
	}
	// a Bridge whose user name is not known cannot tell whose manager --machine= addresses
	h := fcHarness(t)
	h.userName = ""
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	h.firewallNear(execArgv("/usr/bin/systemctl --user --machine=cirak@.host stop cirak.service"))
	s := &service{d: h.deps(), cfg: h.cfg}
	if r := s.stopReason(context.Background()); r.Kind == "firewall" {
		t.Errorf("an address that cannot be compared was taken as ours: %+v", r)
	}
}

// P2-2 (a): a stop that failed was not a stop: the request is withdrawn, so the next clean stop, an own firewall unit's among them, is not reported as cirak's.
func TestARefusedStopWithdrawsTheRequest(t *testing.T) {
	for name, c := range map[string]struct {
		do  func(s *service) error
		key string
	}{
		"stop":      {func(s *service) error { return s.stop(context.Background(), true) }, "systemctl --user stop cirak.service"},
		"uninstall": {func(s *service) error { return s.stopForUninstall(context.Background(), true) }, "systemctl --user disable --now cirak.service"},
	} {
		h := fcHarness(t)
		h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
		h.runner.errs[c.key] = errors.New("Failed to stop cirak.service: Access denied")
		s := &service{d: h.deps(), cfg: h.cfg}
		s.previousStopNotice(context.Background(), time.Now().Add(-time.Hour))
		if err := c.do(s); err == nil {
			t.Fatalf("%s: the failed stop was reported as success", name)
		}
		if r, _ := s.readRunRecord(); !r.asked.IsZero() || r.verb != "" {
			t.Errorf("%s: a stop that failed left its request in the record: %+v", name, r)
		}
	}
}

// P2-2 (b): and the manager's own stop time must be inside the window of the request, not only the record's.
func TestARequestCountsOnlyWhenTheManagersStopTimeIsInItsWindow(t *testing.T) {
	asked := time.Date(2026, 12, 21, 1, 17, 30, 0, time.UTC)
	for name, c := range map[string]struct {
		managerStop string
		want        string
	}{
		"the manager stopped it at the request":      {"Mon 2026-12-21 01:17:41 UTC", "normal-or-asked"},
		"the manager stopped it 3 minutes after":     {"Mon 2026-12-21 01:20:30 UTC", "normal-or-asked"},
		"E's case: a firewall stop 20 minutes later": {"Mon 2026-12-21 01:37:30 UTC", "firewall"},
		"a stop before the request":                  {"Mon 2026-12-21 01:10:00 UTC", "firewall"},
	} {
		h := fcHarness(t)
		h.stoppedAt(c.managerStop, "success", "0")
		h.runner.output[fcListUnits] = fcFirewallRow
		h.runner.output[fcShowFW] = "ActiveEnterTimestamp=" + c.managerStop + "\nInactiveEnterTimestamp=" + c.managerStop + "\n" + execOwn // the firewall unit ran at the manager's stop
		s := &service{d: h.deps(), cfg: h.cfg}
		s.previousStopNotice(context.Background(), asked.Add(-time.Hour))
		s.recordStopRequest(asked)
		s.recordCleanStop(asked.Add(11 * time.Second)) // the record alone would say: asked and stopped within the window
		r := s.stopReason(context.Background())
		if c.want == "firewall" && r.Kind != "firewall" {
			t.Errorf("%s: %+v", name, r)
		}
		if c.want != "firewall" && (r.Kind != "asked" || r.Level != "ok") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// the firewall unit ran at the manager's stop time, 3 minutes after a request that stopped nothing: with the request withdrawn the record has no `asked`
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:20:30 UTC", "success", "0")
	h.firewallNear(execOwn)
	s := &service{d: h.deps(), cfg: h.cfg}
	s.previousStopNotice(context.Background(), asked.Add(-time.Hour))
	s.recordCleanStop(asked.Add(3 * time.Minute))
	if r := s.stopReason(context.Background()); r.Kind != "firewall" {
		t.Errorf("no request, a firewall unit that names this Bridge: %+v", r)
	}
}

// P3-1: the surviving mutants of review #1717.
func TestTheRecordedStopToleranceIsTwoSeconds(t *testing.T) { // mutant E
	asked := time.Date(2026, 12, 21, 1, 17, 30, 0, time.UTC)
	for off, want := range map[time.Duration]bool{-1 * time.Second: true, -2 * time.Second: true, -3 * time.Second: false, 5 * time.Minute: true, 5*time.Minute + time.Second: false} {
		h := fcHarness(t)
		h.stoppedAt("Mon 2026-12-21 01:17:30 UTC", "success", "0")
		s := &service{d: h.deps(), cfg: h.cfg}
		s.previousStopNotice(context.Background(), asked.Add(-time.Hour))
		s.recordStopRequest(asked)
		s.recordCleanStop(asked.Add(off))
		// the manager's stop time is the request's own, so only the record's tolerance decides
		r, _ := s.readRunRecord()
		stop := parseSysStamp("Mon 2026-12-21 01:17:30 UTC")
		if _, got := r.askedStop(stop); got != want {
			t.Errorf("stopped %v after the request: %v, want %v", off, got, want)
		}
	}
}

func TestAnExecStartOfExactlyTheBoundIsReadAndOneOverIsUnreadable(t *testing.T) { // mutant H
	head := "ExecStart={ path=/usr/bin/systemctl ; argv[]=/usr/bin/systemctl --user stop cirak.service "
	tail := " ; }"
	fill := func(n int) string {
		line := head + strings.Repeat("x", n) + tail
		return line
	}
	short := fill(900)
	if l := len(short) - len("ExecStart="); l >= 1024 {
		t.Fatalf("test value %d", l)
	}
	long := fill(1100)
	for name, c := range map[string]struct {
		exec string
		want string
	}{"inside the bound": {short + "\n", "firewall"}, "over the bound": {long + "\n", "normal"}} {
		h := fcHarness(t)
		h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
		h.firewallNear(c.exec)
		s := &service{d: h.deps(), cfg: h.cfg}
		r := s.stopReason(context.Background())
		if r.Kind != c.want {
			t.Errorf("%s: %+v", name, r)
		}
		if c.want == "normal" && !strings.Contains(r.Text, "could not be read") { // P3-3
			t.Errorf("%s: a dropped ExecStart must say so: %s", name, r.Text)
		}
	}
	// a missing ExecStart says so too
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	h.firewallNear("")
	s := &service{d: h.deps(), cfg: h.cfg}
	if r := s.stopReason(context.Background()); !strings.Contains(r.Text, "could not be read") {
		t.Errorf("no ExecStart: %s", r.Text)
	}
	// a wrapper that is readable is not "could not be read": the script's own path is shown
	h = fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	h.firewallNear(execWrapper)
	s = &service{d: h.deps(), cfg: h.cfg}
	if r := s.stopReason(context.Background()); strings.Contains(r.Text, "could not be read") || !strings.Contains(r.Text, "does not stop") {
		t.Errorf("a readable wrapper: %s", r.Text)
	}
}

func TestUninstallWritesWhoAskedToo(t *testing.T) { // mutant I
	old := requesterArgs
	defer func() { requesterArgs = old }()
	requesterArgs = func() []string { return []string{"cirak", "uninstall", "--yes"} }
	h := fcHarness(t)
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	s := &service{d: h.deps(), cfg: h.cfg}
	s.previousStopNotice(context.Background(), time.Now().Add(-time.Hour))
	if err := s.stopForUninstall(context.Background(), true); err != nil {
		t.Fatalf("stopForUninstall: %v %s", err, h.all())
	}
	if r, _ := s.readRunRecord(); r.verb != "uninstall" || r.asked.IsZero() {
		t.Errorf("uninstall did not write its request: %+v", r)
	}
}

// P3-2: a verb that cannot be told is "a cirak command", not "cirak cirak".
func TestAnUnreadableVerbIsNamedAsACirakCommand(t *testing.T) {
	now := time.Date(2026, 12, 21, 1, 17, 30, 0, time.UTC)
	old := requesterArgs
	defer func() { requesterArgs = old }()
	requesterArgs = func() []string { return []string{"cirak"} }
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	s := &service{d: h.deps(), cfg: h.cfg}
	s.previousStopNotice(context.Background(), now.Add(-time.Hour))
	s.recordStopRequest(now)
	s.recordCleanStop(now.Add(11 * time.Second))
	r := s.stopReason(context.Background())
	if r.Kind != "asked" || !strings.Contains(r.Text, "stopped by a cirak command at") || strings.Contains(r.Text, "cirak cirak") {
		t.Errorf("%+v", r)
	}
}
