package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Task #1702 (STOPREASON-FALSE). On 2026-12-24 the Health page said a clean `cirak upgrade` was stopped "by a fail-closed firewall unit": the unit belonged to another
// Bridge and ran every 16 seconds, so it was within ten minutes of ANY stop. A unit is now named as a cause only when its ExecStart names this Bridge's unit; a stop that
// cirak itself asked for (stop, restart, upgrade) is reported as that, from the run record; the Health text fits what the page shows.

const (
	fcShowFWExec = "systemctl show -p " + fwProps + " hb-firewall-refresh-failed.service"
	fwNear       = "ActiveEnterTimestamp=Mon 2026-12-21 01:17:39 UTC\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:42 UTC\n"
	execForeign  = "ExecStart={ path=/opt/harness-bridge/bin/fw-failed.sh ; argv[]=/opt/harness-bridge/bin/fw-failed.sh --port 8443 ; ignore_errors=no ; status=0/0 }\n"
	execOwn      = "ExecStart={ path=/usr/bin/systemctl ; argv[]=/usr/bin/systemctl --user --machine=cirak@.host stop cirak.service cirak-console.service ; ignore_errors=no ; status=0/0 }\n"
	execWrapper  = "ExecStart={ path=/usr/local/sbin/fw-failed ; argv[]=/usr/local/sbin/fw-failed ; ignore_errors=no ; status=0/0 }\n"
)

func (h *serviceHarness) firewallNear(exec string) {
	h.runner.output[fcListUnits] = fcFirewallRow
	h.runner.output[fcShowFWExec] = fwNear + exec
}

func TestAForeignFirewallUnitIsNotBlamedForACleanStop(t *testing.T) {
	cases := map[string]string{
		"another Bridge's unit":                     execForeign,
		"a script wrapper that hides what it stops": execWrapper,
		"no ExecStart readable at all":              "",
		"a unit name that only contains ours":       "ExecStart={ path=/bin/x ; argv[]=/bin/x notcirak.service cirak.service.bak mycirak.service ; ignore_errors=no }\n",
		"the console unit only":                     "ExecStart={ path=/bin/x ; argv[]=/bin/x --user stop cirak-console.service ; ignore_errors=no }\n",
	}
	for name, exec := range cases {
		h := fcHarness(t)
		h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
		h.firewallNear(exec)
		s := &service{d: h.deps(), cfg: h.cfg}
		r := s.stopReason(context.Background())
		if r.Kind == "firewall" || r.Level == "warn" || strings.Contains(r.Text, "stopped by a fail-closed") {
			t.Errorf("%s: blamed: %+v", name, r)
		}
		if !strings.Contains(r.Text, "a firewall unit (hb-firewall-refresh-failed.service) ran near the stop") || !strings.Contains(r.Text, "stopped normally") {
			t.Errorf("%s: the unit near the stop is information, next to the normal stop: %+v", name, r)
		}
	}
	// a failed result keeps its own line and carries the information too
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "exit-code", "1")
	h.firewallNear(execForeign)
	s := &service{d: h.deps(), cfg: h.cfg}
	if r := s.stopReason(context.Background()); r.Kind != "failed" || !strings.Contains(r.Text, "ran near the stop") {
		t.Errorf("failed result: %+v", r)
	}
}

func TestAFirewallUnitThatNamesThisBridgeIsStillBlamed(t *testing.T) { // the case of 2026-12-21 (#1491)
	for name, exec := range map[string]string{"argv": execOwn, "ExecStartPre": "ExecStartPre={ path=/usr/bin/systemctl ; argv[]=/usr/bin/systemctl --user stop cirak.service ; }\n"} {
		h := fcHarness(t)
		h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
		h.firewallNear(exec)
		s := &service{d: h.deps(), cfg: h.cfg}
		r := s.stopReason(context.Background())
		if r.Kind != "firewall" || r.Level != "warn" || !strings.Contains(r.Text, "stopped by a fail-closed firewall unit (hb-firewall-refresh-failed.service)") {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestAStopCirakAskedForIsReportedAsThatWhateverRanNearIt(t *testing.T) {
	old := requesterArgs
	defer func() { requesterArgs = old }()
	requesterArgs = func() []string { return []string{"cirak", "upgrade"} }
	now := time.Date(2026, 12, 21, 1, 17, 0, 0, time.UTC)
	h := fcHarness(t)
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.runner.output[fcShowCirak] = "ActiveState=active\nResult=success\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:41 UTC\nExecMainStatus=0\n"
	h.firewallNear(execOwn) // even a unit that names this Bridge
	s := &service{d: h.deps(), cfg: h.cfg}
	s.previousStopNotice(context.Background(), now.Add(-time.Hour)) // the run's own record
	s.recordStopRequest(now)
	s.recordCleanStop(now.Add(2 * time.Second))
	n := s.previousStopNotice(context.Background(), now.Add(time.Minute))
	if n.Level != "ok" || !strings.Contains(n.Text, "stopped by cirak") || strings.Contains(n.Text, "fail-closed") {
		t.Errorf("a stop cirak asked for: %+v", n)
	}
	// the same stop on a stopped service, for status and doctor
	h2 := fcHarness(t)
	h2.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	h2.firewallNear(execOwn)
	s2 := &service{d: h2.deps(), cfg: h2.cfg}
	s2.previousStopNotice(context.Background(), now.Add(-time.Hour))
	s2.recordStopRequest(now)
	s2.recordCleanStop(now.Add(2 * time.Second))
	if r := s2.stopReason(context.Background()); r.Kind != "asked" || r.Level != "ok" || !strings.Contains(r.Text, "stopped by cirak") {
		t.Errorf("status of a stop cirak asked for: %+v", r)
	}
}

func TestARequestThatDidNotEndTheRunIsNotTheCause(t *testing.T) {
	now := time.Date(2026, 12, 21, 1, 17, 0, 0, time.UTC)
	for name, step := range map[string]func(s *service){
		"asked, but the run was killed (no clean shutdown)": func(s *service) { s.recordStopRequest(now) },
		"a clean stop an hour after the request":            func(s *service) { s.recordStopRequest(now); s.recordCleanStop(now.Add(time.Hour)) },
		"a clean stop nobody asked for":                     func(s *service) { s.recordCleanStop(now) },
	} {
		h := fcHarness(t)
		h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
		h.firewallNear(execOwn)
		s := &service{d: h.deps(), cfg: h.cfg}
		s.previousStopNotice(context.Background(), now.Add(-time.Hour))
		step(s)
		if r := s.stopReason(context.Background()); r.Kind != "firewall" {
			t.Errorf("%s: a firewall unit that names this Bridge, with no request of cirak's, must still be named: %+v", name, r)
		}
	}
}

func TestTheHealthTextFitsWhatThePageShows(t *testing.T) {
	long := strings.Repeat("a", 90) + "-firewall-failed.service"
	h := fcHarness(t)
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.runner.output[fcShowCirak] = "ActiveState=active\nResult=success\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:41 UTC\nExecMainStatus=0\n"
	h.runner.output[fcListUnits] = long + " loaded inactive dead x\n"
	h.runner.output["systemctl show -p "+fwProps+" "+long] = fwNear + execOwn
	s := &service{d: h.deps(), cfg: h.cfg}
	n := s.previousStopNotice(context.Background(), time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC))
	if n.Level != "warn" || !strings.Contains(n.Text, "fail-closed firewall unit") || !strings.Contains(n.Text, "bridge-down.md") {
		t.Fatalf("notice: %+v", n)
	}
	if got := utf8.RuneCountInString(n.Text); got > 200 {
		t.Errorf("the Health row shows 200 runes, this text has %d and loses its end: %s", got, n.Text)
	}
}

// `cirak stop` (and so restart and upgrade, which stop through it) writes the request into the run record before it sends the stop, and only for a Bridge that has a record.
func TestCirakStopWritesWhoAskedBeforeItStops(t *testing.T) {
	old := requesterArgs
	defer func() { requesterArgs = old }()
	requesterArgs = func() []string { return []string{"cirak", "upgrade", "--yes"} }
	h := fcHarness(t)
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	s := &service{d: h.deps(), cfg: h.cfg}
	s.previousStopNotice(context.Background(), time.Now().Add(-time.Hour)) // the running Bridge's own record
	if code := runService("stop", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("stop: %d %s", code, h.all())
	}
	r, ok := s.readRunRecord()
	if !ok || r.verb != "upgrade" || r.asked.IsZero() || time.Since(r.asked) > time.Minute {
		t.Errorf("run record after stop: %+v", r)
	}
	// no record of a running Bridge: nothing is invented
	h2 := fcHarness(t)
	h2.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	s2 := &service{d: h2.deps(), cfg: h2.cfg}
	if code := runService("stop", []string{"--force"}, h2.deps()); code != 0 {
		t.Fatalf("stop: %d", code)
	}
	if _, ok := s2.readRunRecord(); ok {
		t.Error("a record was made for a Bridge that never wrote one")
	}
	if got := func() string {
		requesterArgs = func() []string { return []string{"cirak", "bad verb;"} }
		return requesterVerb()
	}(); got != "cirak" {
		t.Errorf("an odd verb was written: %q", got)
	}
}
