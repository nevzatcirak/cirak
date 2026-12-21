package main

import (
	"context"
	cryptorand "crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// Task #1491 (OPS-FAILCLOSED-VISIBILITY). A Bridge that a fail-closed firewall unit stopped stayed down for 16 hours and nothing in Cirak said why. This file answers
// "why is it stopped" from what the user manager can say, read-only: `systemctl --user show` of cirak's own unit and `systemctl list-units` / `show` of system units
// named *firewall*-failed.service (a user may read them). It never calls root, never edits or starts a unit, and never names more than a bounded, closed-shape list.

// stopReport is the explanation of one stop. Kind is a closed word: "" (nothing to say: running, no systemd user manager, or not cirak's unit), "firewall", "failed",
// "normal" or "never". Level is the doctor and console level (warn, ok).
type stopReport struct {
	Kind, Level, Text string
}

const (
	// stopWindow is how close a firewall unit's run must be to the stop to be named as its cause.
	stopWindow = 10 * time.Minute
	// maxFirewallUnits bounds the units asked about, and maxUnitLines the lines of the list that are looked at.
	maxFirewallUnits = 4
	maxUnitLines     = 200
	maxUnitLineLen   = 300

	// stopShowProps is the one property list asked of cirak's own unit (the runbook quotes it; a test keeps the two equal)
	stopShowProps = "ActiveState,Result,InactiveEnterTimestamp,ExecMainStatus"

	runbookHint = "ix-deployment harness-bridge/FIREWALL_RUNBOOK.md section 4; docs/runbooks/BRIDGE_DOWN.md"
)

var (
	// the shape of a unit name that may reach systemctl: closed characters, and the one suffix and word the list was asked for
	fwUnitName  = regexp.MustCompile(`^[A-Za-z0-9:_.@-]{1,120}$`)
	stampLayout = regexp.MustCompile(`(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})( [A-Za-z0-9+:-]{1,12})?`)
	exitStatus  = regexp.MustCompile(`^[0-9]{1,3}$`)
	resultWord  = regexp.MustCompile(`^[a-z-]{1,32}$`)
)

// sysStamp is one timestamp of systemctl: the text to show and the clock reading in the manager's own zone, so two stamps of one run compare without a zone table.
type sysStamp struct {
	text string
	at   time.Time
	ok   bool
}

func parseSysStamp(v string) sysStamp {
	m := stampLayout.FindStringSubmatch(v)
	if m == nil {
		return sysStamp{}
	}
	t, err := time.Parse("2006-01-02 15:04:05", m[1])
	if err != nil {
		return sysStamp{}
	}
	return sysStamp{text: m[1] + m[2], at: t, ok: true}
}

// showProps runs one read-only `systemctl show -p a,b,c unit` and returns the Key=Value lines.
func (s *service) showProps(ctx context.Context, k serviceKind, props, unit string) (map[string]string, bool) {
	args := []string{"show", "-p", props, unit}
	if k == serviceSystemdUser {
		args = systemctlArgs(k, args...)
	}
	out, err := s.d.runner.Output(ctx, "systemctl", args...)
	if err != nil {
		return nil, false
	}
	m := map[string]string{}
	for i, line := range strings.Split(string(out), "\n") {
		if i > 32 {
			break
		}
		if key, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && len(key) < 64 && len(v) < 256 {
			m[key] = v
		}
	}
	return m, true
}

// firewallCause names the system unit *firewall*-failed.service that ran within stopWindow of the stop, or "".
func (s *service) firewallCause(ctx context.Context, stop sysStamp) string {
	if !stop.ok {
		return ""
	}
	out, err := s.d.runner.Output(ctx, "systemctl", "list-units", "--all", "--plain", "--no-legend", "--no-pager", "*firewall*-failed.service")
	if err != nil {
		return ""
	}
	var units []string
	for i, line := range strings.Split(string(out), "\n") {
		if i >= maxUnitLines || len(units) >= maxFirewallUnits {
			break
		}
		if len(line) > maxUnitLineLen {
			continue
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		name := f[0]
		if fwUnitName.MatchString(name) && strings.Contains(name, "firewall") && strings.HasSuffix(name, "-failed.service") {
			units = append(units, name)
		}
	}
	for _, u := range units {
		p, ok := s.showProps(ctx, serviceSystemdSystem, "ActiveEnterTimestamp,InactiveEnterTimestamp", u)
		if !ok {
			continue
		}
		for _, key := range []string{"ActiveEnterTimestamp", "InactiveEnterTimestamp"} {
			if t := parseSysStamp(p[key]); t.ok {
				d := t.at.Sub(stop.at)
				if d < 0 {
					d = -d
				}
				if d <= stopWindow {
					return u
				}
			}
		}
	}
	return ""
}

// stopReason explains why cirak's own user unit is not running. It says nothing ("" kind) for a running unit, for any manager but systemd --user, or for a unit
// cirak did not write.
func (s *service) stopReason(ctx context.Context) stopReport {
	k := s.kind(ctx)
	if k != serviceSystemdUser {
		return stopReport{}
	}
	if _, notOurs := s.notOurs(k); notOurs {
		return stopReport{}
	}
	return s.explainStop(ctx, k, false)
}

// explainStop reads the unit's stop record. previous is true when the unit runs again and the stamp is the stop that came before this run.
func (s *service) explainStop(ctx context.Context, k serviceKind, previous bool) stopReport {
	p, ok := s.showProps(ctx, k, stopShowProps, s.unitFileName(k))
	if !ok {
		return stopReport{}
	}
	if !previous && p["ActiveState"] == "active" {
		return stopReport{}
	}
	stop := parseSysStamp(p["InactiveEnterTimestamp"])
	if !stop.ok {
		if previous {
			return stopReport{}
		}
		return stopReport{Kind: "never", Level: "ok", Text: "never started in this user manager since it came up (systemd has no stop record for it): cirak start brings it up"}
	}
	status := p["ExecMainStatus"]
	if !exitStatus.MatchString(status) {
		status = "?"
	}
	result := p["Result"]
	if !resultWord.MatchString(result) {
		result = "unknown"
	}
	if u := s.firewallCause(ctx, stop); u != "" {
		what := "stopped"
		if previous {
			what = "the previous run was stopped"
		}
		return stopReport{Kind: "firewall", Level: "warn", Text: fmt.Sprintf(
			"%s by a fail-closed firewall unit (%s) at %s: that unit ran within %d minutes of the stop, and the service itself ended with result %s (exit status %s). "+
				"The firewall refresh must PASS before a start keeps running, so look at it first (%s), then run cirak start. Cirak never calls root and edits no unit.",
			what, u, stop.text, int(stopWindow/time.Minute), result, status, runbookHint)}
	}
	if result != "success" {
		return stopReport{Kind: "failed", Level: "warn", Text: fmt.Sprintf("ended at %s with result %s (exit status %s); see journalctl --user -u cirak.service, then cirak start (%s)", stop.text, result, status, runbookHint)}
	}
	return stopReport{Kind: "normal", Level: "ok", Text: fmt.Sprintf("stopped normally at %s (result success): no firewall unit named *-failed ran within %d minutes of it; cirak start brings it back", stop.text, int(stopWindow/time.Minute))}
}

// printStopReason adds the explanation to `cirak status` for a stopped service.
func (s *service) printStopReason(ctx context.Context) {
	if r := s.stopReason(ctx); r.Text != "" {
		fmt.Fprintf(s.d.stdout, "last stop: %s\n", r.Text)
	}
}

// doctorStopReason is the doctor's line for a stopped Bridge: the same text as `cirak status`. A running Bridge adds no line.
func doctorStopReason(rep *report, f func(context.Context) stopReport) {
	if f == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := f(ctx)
	switch r.Kind {
	case "":
	case "firewall", "failed":
		rep.warn("service: %s", r.Text)
	default:
		rep.ok("service: %s", r.Text)
	}
}

// ---- the run record: what the Bridge that comes back says about the stop before it ----

// runRecordPath is the Bridge's own run record next to the start record (state home, mode 0600).
func (s *service) runRecordPath() (string, error) {
	p, err := s.recordPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "last-run"), nil
}

type runRecord struct{ started, stopped time.Time }

func (s *service) readRunRecord() (runRecord, bool) {
	p, err := s.runRecordPath()
	if err != nil {
		return runRecord{}, false
	}
	data, err := readCapped(p, 512)
	if err != nil {
		return runRecord{}, false
	}
	var r runRecord
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "started="); ok {
			r.started, _ = time.Parse(time.RFC3339, v)
		}
		if v, ok := strings.CutPrefix(line, "stopped="); ok {
			r.stopped, _ = time.Parse(time.RFC3339, v)
		}
	}
	return r, !r.started.IsZero()
}

func (s *service) writeRunRecord(r runRecord) {
	p, err := s.runRecordPath()
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	text := "started=" + r.started.UTC().Format(time.RFC3339) + "\n"
	if !r.stopped.IsZero() {
		text += "stopped=" + r.stopped.UTC().Format(time.RFC3339) + "\n"
	}
	_ = putFile(p, []byte(text), 0o600, cryptorand.Reader)
}

// recordCleanStop notes that this run ended through its own shutdown (SIGTERM or SIGINT). A kill, a crash and a power loss leave no such line.
func (s *service) recordCleanStop(now time.Time) {
	if r, ok := s.readRunRecord(); ok {
		r.stopped = now
		s.writeRunRecord(r)
	}
}

// previousStopNotice runs once when the Bridge starts: it reads the record of the run before this one, writes this run's record, and returns the Health row about the
// stop that came before ("" Text when there is nothing to say, as on a first start). The manager's own stop time and the firewall unit are asked as for `cirak status`.
func (s *service) previousStopNotice(ctx context.Context, now time.Time) dashboard.DataNotice {
	prev, had := s.readRunRecord()
	s.writeRunRecord(runRecord{started: now})
	n := dashboard.DataNotice{Label: "Previous stop"}
	if k := s.kind(ctx); k == serviceSystemdUser {
		if _, notOurs := s.notOurs(k); !notOurs {
			if r := s.explainStop(ctx, k, true); r.Kind == "firewall" {
				n.Level, n.Text = r.Level, r.Text
				return n
			}
		}
	}
	switch {
	case !had:
	case prev.stopped.IsZero():
		n.Level = "warn"
		n.Text = fmt.Sprintf("the previous run (started %s) ended without a clean shutdown: it was killed, it crashed or the host lost power", prev.started.UTC().Format("2006-01-02 15:04:05Z"))
	default:
		n.Level = "ok"
		n.Text = fmt.Sprintf("the previous run ended with a clean shutdown at %s", prev.stopped.UTC().Format("2006-01-02 15:04:05Z"))
	}
	return n
}
