package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Task #1491 (OPS-FAILCLOSED-VISIBILITY). A Bridge stopped by a fail-closed firewall unit stayed down for 16 hours and nothing in Cirak said why. These tests fix the
// explanation (read-only systemctl output only, never root, never an edit), the start on `token rotate --restart` for a stopped service, and the shared text of status,
// doctor and the console.

const (
	fcShowCirak   = "systemctl --user show -p ActiveState,Result,InactiveEnterTimestamp,ExecMainStatus cirak.service"
	fcListUnits   = "systemctl list-units --all --plain --no-legend --no-pager *firewall*-failed.service"
	fcShowFW      = "systemctl show -p ActiveEnterTimestamp,InactiveEnterTimestamp,ExecStart,ExecStartPre,ExecStartPost hb-firewall-refresh-failed.service"
	fcFirewallRow = "hb-firewall-refresh-failed.service loaded inactive dead Stop the Bridge when the firewall refresh failed\n"
)

func fcHarness(t *testing.T) *serviceHarness {
	t.Helper()
	h := newServiceHarness(t)
	h.userName = "cirak" // the account of this Bridge's user manager: --machine=cirak@.host is this one
	markedUserUnit(t, h)
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	return h
}

func (h *serviceHarness) stoppedAt(ts, result, status string) {
	h.runner.output[fcShowCirak] = "ActiveState=inactive\nResult=" + result + "\nInactiveEnterTimestamp=" + ts + "\nExecMainStatus=" + status + "\n"
}

func TestStatusSaysAFirewallFailedUnitStoppedTheBridge(t *testing.T) {
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	h.runner.output[fcListUnits] = fcFirewallRow
	h.runner.output[fcShowFW] = "ActiveEnterTimestamp=Mon 2026-12-21 01:17:39 UTC\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:42 UTC\n" + execOwn
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	out := h.out.String()
	for _, want := range []string{"running: no", "stopped by a fail-closed firewall unit", "hb-firewall-refresh-failed.service", "2026-12-21 01:17:41 UTC",
		"firewall refresh must PASS before a start keeps running", "FIREWALL_RUNBOOK.md", "docs/runbooks/bridge-down.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("status ran a command: %+v", c)
		}
	}
}

func TestStatusSaysAStopWithNoFirewallUnitWasNormal(t *testing.T) {
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 08:00:00 UTC", "success", "0")
	h.runner.output[fcListUnits] = ""
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	out := h.out.String()
	if !strings.Contains(out, "stopped normally at 2026-12-21 08:00:00 UTC") || strings.Contains(out, "fail-closed firewall") {
		t.Errorf("status: %s", out)
	}
}

func TestStatusDoesNotBlameAFirewallUnitThatRanAtAnotherTime(t *testing.T) {
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 08:00:00 UTC", "success", "0")
	h.runner.output[fcListUnits] = fcFirewallRow
	h.runner.output[fcShowFW] = "ActiveEnterTimestamp=Mon 2026-12-20 01:17:39 UTC\nInactiveEnterTimestamp=Mon 2026-12-20 01:17:42 UTC\n"
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	out := h.out.String()
	if strings.Contains(out, "stopped by a fail-closed firewall unit") || !strings.Contains(out, "stopped normally") {
		t.Errorf("a unit a day away was blamed: %s", out)
	}
}

func TestStatusSaysAFailedResultAndANeverStartedService(t *testing.T) {
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 08:00:00 UTC", "exit-code", "1")
	h.runner.output[fcListUnits] = ""
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if out := h.out.String(); !strings.Contains(out, "ended at 2026-12-21 08:00:00 UTC with result exit-code (exit status 1)") {
		t.Errorf("failed result: %s", out)
	}
	h = fcHarness(t)
	h.runner.output[fcShowCirak] = "ActiveState=inactive\nResult=success\nInactiveEnterTimestamp=\nExecMainStatus=0\n"
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if out := h.out.String(); !strings.Contains(out, "never started in this user manager") || strings.Contains(out, "stopped normally") {
		t.Errorf("never started: %s", out)
	}
}

func TestAStoppedServiceExplanationIsReadOnlyAndBounded(t *testing.T) {
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	// a hostile list: many units, one with a name outside the closed shape, one with a very long line
	var b strings.Builder
	// the unusable names come FIRST: the cap on the number of units must not hide them from the name check
	b.WriteString("evil;rm -firewall-failed.service loaded inactive dead\n")
	b.WriteString("a;b-firewall-failed.service loaded inactive dead\n")
	b.WriteString("../x-firewall-failed.service loaded inactive dead\n")
	b.WriteString(strings.Repeat("f", 5000) + "\n")
	for i := 0; i < 40; i++ {
		b.WriteString("x" + strings.Repeat("a", i) + "-firewall-failed.service loaded inactive dead\n")
	}
	h.runner.output[fcListUnits] = b.String()
	s := &service{d: h.deps(), cfg: h.cfg}
	rep := s.stopReason(context.Background())
	if rep.Kind == "firewall" {
		t.Errorf("an unreadable list blamed a firewall unit: %+v", rep)
	}
	shows := 0
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("a command ran: %+v", c)
		}
		if c.name == "systemctl" && len(c.args) > 0 && c.args[0] == "show" {
			shows++
			if strings.ContainsAny(c.args[len(c.args)-1], ";/ ") {
				t.Errorf("a unit name outside the closed shape reached systemctl: %q", c.args)
			}
		}
	}
	if shows > 6 {
		t.Errorf("%d systemctl show calls for one explanation: the unit count is not bounded", shows)
	}
}

func TestNoExplanationForARunningServiceOrAnotherManager(t *testing.T) {
	h := fcHarness(t)
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(h.out.String(), "stopped") {
		t.Errorf("a running service got a stop line: %s", h.out.String())
	}
	h = fcHarness(t)
	h.goos = "darwin"
	s := &service{d: h.deps(), cfg: h.cfg}
	if rep := s.stopReason(context.Background()); rep.Text != "" {
		t.Errorf("launchd got a systemd explanation: %+v", rep)
	}
	// a Linux host with no user manager (the foreground kind) has no unit to explain
	h = fcHarness(t)
	h.runner.errs["systemctl --user show-environment"] = context.DeadlineExceeded
	h.stoppedAt("Mon 2026-12-21 08:00:00 UTC", "success", "0")
	s = &service{d: h.deps(), cfg: h.cfg}
	if rep := s.stopReason(context.Background()); rep.Text != "" {
		t.Errorf("a foreground scope got a unit explanation: %+v", rep)
	}
}

func TestDoctorLineForAStoppedBridgeUsesTheSameText(t *testing.T) {
	h := fcHarness(t)
	h.stoppedAt("Mon 2026-12-21 01:17:41 UTC", "success", "0")
	h.runner.output[fcListUnits] = fcFirewallRow
	h.runner.output[fcShowFW] = "ActiveEnterTimestamp=Mon 2026-12-21 01:17:39 UTC\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:42 UTC\n" + execOwn
	s := &service{d: h.deps(), cfg: h.cfg}
	rep := &report{out: &h.out}
	doctorStopReason(rep, func(ctx context.Context) stopReport { return s.stopReason(ctx) })
	if rep.warnings == 0 || !strings.Contains(h.out.String(), "stopped by a fail-closed firewall unit") {
		t.Errorf("doctor line: warnings=%d out=%s", rep.warnings, h.out.String())
	}
	h = fcHarness(t)
	h.runner.output[fcShowCirak] = "ActiveState=active\nResult=success\nInactiveEnterTimestamp=\nExecMainStatus=0\n"
	s = &service{d: h.deps(), cfg: h.cfg}
	rep = &report{out: &h.out}
	doctorStopReason(rep, func(ctx context.Context) stopReport { return s.stopReason(ctx) })
	if h.out.Len() != 0 {
		t.Errorf("a running Bridge got a doctor line: %s", h.out.String())
	}
}

// The Bridge that comes back explains the stop it follows from its own start record and the manager's.
func TestPreviousStopNoticeFromTheStartRecord(t *testing.T) {
	h := fcHarness(t)
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.runner.output[fcShowCirak] = "ActiveState=active\nResult=success\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:41 UTC\nExecMainStatus=0\n"
	h.runner.output[fcListUnits] = fcFirewallRow
	h.runner.output[fcShowFW] = "ActiveEnterTimestamp=Mon 2026-12-21 01:17:39 UTC\nInactiveEnterTimestamp=Mon 2026-12-21 01:17:42 UTC\n" + execOwn
	s := &service{d: h.deps(), cfg: h.cfg}
	now := time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC)
	n := s.previousStopNotice(context.Background(), now)
	if n.Label != "Previous stop" || n.Level != "warn" || !strings.Contains(n.Text, "stopped by a fail-closed firewall unit") {
		t.Fatalf("notice: %+v", n)
	}
	// the record: the first start writes it and says nothing, the next start without a clean stop says so
	h2 := fcHarness(t)
	h2.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h2.runner.output[fcShowCirak] = "ActiveState=active\nResult=success\nInactiveEnterTimestamp=\nExecMainStatus=0\n"
	s2 := &service{d: h2.deps(), cfg: h2.cfg}
	if n := s2.previousStopNotice(context.Background(), now); n.Text != "" {
		t.Errorf("the first start produced a notice: %+v", n)
	}
	if n := s2.previousStopNotice(context.Background(), now.Add(time.Hour)); !strings.Contains(n.Text, "without a clean shutdown") {
		t.Errorf("a start after a run with no clean stop: %+v", n)
	}
	s2.recordCleanStop(now.Add(2 * time.Hour))
	if n := s2.previousStopNotice(context.Background(), now.Add(3*time.Hour)); !strings.Contains(n.Text, "clean shutdown") || strings.Contains(n.Text, "without") {
		t.Errorf("a start after a clean stop: %+v", n)
	}
}

// ---- token rotate --restart on a stopped service ----

func TestRotateRestartStartsAStoppedServiceWithoutTheGuard(t *testing.T) {
	h := newRotHarness(t)
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	h.cfg.AdminSocket = "" // the guard would refuse; a stopped service has no execution to lose
	if code := h.rotate("--restart"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") && !h.runner.has("run", "systemctl", "--user", "start", "cirak.service") {
		t.Errorf("the stopped service was not started: %+v", h.runner.calls)
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" && len(c.args) > 1 && c.args[1] == "stop" {
			t.Errorf("a stop ran for a stopped service: %+v", c)
		}
	}
	if out := h.out.String(); !strings.Contains(out, "was not running") || !strings.Contains(out, "Started") || strings.Contains(out, "nothing to restart") {
		t.Errorf("output: %s", out)
	}
	if len(h.tokenFiles()) != 2 {
		t.Errorf("the rotation was not written: %v", h.tokenFiles())
	}
}

func TestRotateWithoutRestartStillDoesNotStartAStoppedService(t *testing.T) {
	h := newRotHarness(t)
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	h.cfg.AdminSocket = ""
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("a command ran without --restart: %+v", c)
		}
	}
}

func TestRotateRestartOnAStoppedServiceThatFailsToStartSaysSo(t *testing.T) {
	h := newRotHarness(t)
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	h.cfg.AdminSocket = ""
	for _, a := range [][]string{{"--user", "enable", "--now", "cirak.service"}, {"--user", "start", "cirak.service"}} {
		h.runner.errs[h.runner.key("systemctl", a)] = context.DeadlineExceeded
	}
	code := h.rotate("--restart")
	if code == 0 || !strings.Contains(h.all(), "did not start") {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if len(h.tokenFiles()) != 2 {
		t.Errorf("the rotation must stay written: %v", h.tokenFiles())
	}
}

func TestRotateRestartForAForegroundBridgeSaysTheOneCommand(t *testing.T) {
	h := newRotHarness(t)
	h.goos = "plan9" // no user manager: the foreground kind
	h.cfg.AdminSocket = ""
	if code := h.rotate("--restart"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if out := h.out.String(); !strings.Contains(out, "cirak start") {
		t.Errorf("the output must name the one command: %s", out)
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("a command ran with no manager: %+v", c)
		}
	}
}

// The operator runbook says what the code says: the property list, the four lines, the Health row and the one command it does not run (root).
func TestTheBridgeDownRunbookMatchesTheCode(t *testing.T) {
	b, err := os.ReadFile("../../docs/runbooks/bridge-down.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{"systemctl --user show -p " + stopShowProps + " cirak.service", "*firewall*-failed.service", "stopped by a fail-closed firewall unit", "ended at <time> with result",
		"stopped normally at", "stopped by cirak <verb>", "ExecStart", "asked=", "never started in this user manager", "FIREWALL_RUNBOOK.md", "section 4", "PASS", "Previous stop", "last-run", "never calls root", "cirak token rotate --restart",
		"does not ask the restart guard", "ADR-029 E", "stops this Bridge's unit", "stopped by a cirak command", "could not be read", "takes the request back out", "<user>@.host"} {
		if !strings.Contains(doc, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	if !strings.Contains(runbookHint, "docs/runbooks/bridge-down.md") || !strings.Contains(runbookHint, "FIREWALL_RUNBOOK.md section 4") {
		t.Errorf("the hint in the status line does not name the runbooks: %q", runbookHint)
	}
	q, err := os.ReadFile("../../docs/QUICKSTART.md")
	if err != nil || !strings.Contains(string(q), "docs/runbooks/bridge-down.md") {
		t.Errorf("QUICKSTART does not point at the runbook (%v)", err)
	}
}
