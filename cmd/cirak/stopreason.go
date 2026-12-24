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
// "asked" (a cirak command stopped it), "normal" or "never". Level is the doctor and console level (warn, ok).
type stopReport struct {
	Kind, Level, Text string
}

const (
	// stopWindow is how close a firewall unit's run must be to the stop to be named as its cause.
	stopWindow = 10 * time.Minute
	// askWindow is how long after a cirak command asked for a stop the Bridge may take to end its run cleanly (the restart guard waits for an execution in flight).
	askWindow = 5 * time.Minute
	// maxFirewallUnits bounds the units asked about, and maxUnitLines the lines of the list that are looked at.
	maxFirewallUnits = 4
	maxUnitLines     = 200
	maxUnitLineLen   = 300
	// fwValueMax: an Exec* value of a firewall unit that is this long or longer is dropped, never cut
	fwValueMax = 1024

	// stopShowProps is the one property list asked of cirak's own unit (the runbook quotes it; a test keeps the two equal)
	stopShowProps = "ActiveState,Result,InactiveEnterTimestamp,ExecMainStatus"

	runbookHint = "ix-deployment harness-bridge/FIREWALL_RUNBOOK.md section 4; docs/runbooks/bridge-down.md"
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
	abs  time.Time // the same reading as an instant: UTC when systemctl printed UTC or GMT, else the zone of this process (systemctl ran in it)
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
	loc := time.Local
	if z := strings.TrimSpace(m[2]); z == "UTC" || z == "GMT" {
		loc = time.UTC
	}
	abs, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], loc)
	if err != nil {
		return sysStamp{}
	}
	return sysStamp{text: m[1] + m[2], at: t, abs: abs, ok: true}
}

// showProps runs one read-only `systemctl show -p a,b,c unit` and returns the Key=Value lines.
func (s *service) showProps(ctx context.Context, k serviceKind, props, unit string) (map[string]string, bool) {
	return s.showPropsMax(ctx, k, props, unit, 256)
}

// showPropsMax is showProps with the longest value kept: an ExecStart line is longer than a timestamp, and a value over the bound is dropped, never cut.
func (s *service) showPropsMax(ctx context.Context, k serviceKind, props, unit string, maxValue int) (map[string]string, bool) {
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
		if key, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && len(key) < 64 && len(v) < maxValue {
			m[key] = v
		}
	}
	return m, true
}

// fwCause is the firewall unit that ran near a stop. Acts is true when the unit's own ExecStart (or ExecStartPre/Post) names this Bridge's user unit: only then is it a cause.
type fwCause struct {
	Unit   string
	Acts   bool
	Unread bool // the unit's ExecStart is absent or was longer than the bound: nothing could be read of what it runs
}

// fwProps is what is asked of a firewall unit: when it ran, and what it runs. A normal user can read both (`systemctl show` of a system unit). What it runs is the argv of
// its ExecStart: a unit whose ExecStart is a script shows the script's path only, so what the script stops is NOT readable here, and such a unit is information, not a cause.
const fwProps = "ActiveEnterTimestamp,InactiveEnterTimestamp,ExecStart,ExecStartPre,ExecStartPost"

// stopVerbs are the systemctl verbs that end (or restart) a unit. Everything else (is-active, status, show, cat, start, reload) is information.
var stopVerbs = map[string]bool{"stop": true, "kill": true, "restart": true, "try-restart": true, "reload-or-restart": true, "try-reload-or-restart": true, "isolate": true}

var argvOf = regexp.MustCompile(`argv\[\]=([^;}]*)`)

// actsOn reports whether an Exec* value of a firewall unit stops THIS Bridge's user unit: in one argv, `--user`, a stopping verb (or `disable`/`mask` with `--now`) that comes before
// a word that is the unit's name, and no other manager's address (`--machine`/`-M` other than <user>@.host, any `--host`/`-H`). A user name that is not known cannot be compared,
// so any `--machine` is then not ours. Naming the unit (to read it, to ask whether it is active) is information, not an act.
func actsOn(v, unit, user string) bool {
	argvs := []string{v}
	if m := argvOf.FindAllStringSubmatch(v, -1); len(m) > 0 {
		argvs = argvs[:0]
		for _, x := range m {
			argvs = append(argvs, x[1])
		}
	}
	for _, a := range argvs {
		if namesUnit(a, unit) && argvActs(strings.Fields(a), unit, user) {
			return true
		}
	}
	return false
}

func argvActs(f []string, unit, user string) bool {
	var hasUser, now, needNow bool
	verb, at := -1, -1
	machine := ""
	for i := 0; i < len(f); i++ {
		w := f[i]
		switch {
		case w == "--user":
			hasUser = true
		case strings.HasPrefix(w, "--machine="):
			machine = strings.TrimPrefix(w, "--machine=")
		case w == "--machine" || w == "-M":
			if i+1 < len(f) {
				i++
				machine = f[i]
			}
		case strings.HasPrefix(w, "-M") && !strings.HasPrefix(w, "--") && len(w) > 2:
			machine = w[2:]
		case w == "--host" || w == "-H" || strings.HasPrefix(w, "--host=") || (strings.HasPrefix(w, "-H") && !strings.HasPrefix(w, "--")):
			return false // another host
		case w == "--now":
			now = true
		case w == "disable" || w == "mask":
			needNow = true
			if verb < 0 {
				verb = i
			}
		case stopVerbs[w]:
			if verb < 0 {
				verb = i
			}
		case at < 0 && namesUnit(w, unit):
			at = i
		}
	}
	if machine != "" && (user == "" || machine != user+"@.host") {
		return false
	}
	if !hasUser || verb < 0 || at < 0 || verb > at {
		return false
	}
	return !needNow || now
}

// namesUnit reports whether an Exec* value names the unit as a word (cirak.service, not cirak-console.service, mycirak.service or cirak.service.bak).
func namesUnit(v, unit string) bool {
	for i := 0; ; {
		j := strings.Index(v[i:], unit)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(unit)
		before := start == 0 || !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.@-:", rune(v[start-1]))
		after := end == len(v) || !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.@-:", rune(v[end]))
		if before && after {
			return true
		}
		i = end
	}
}

// firewallCause finds a system unit *firewall*-failed.service that ran within stopWindow of the stop. A unit that names this Bridge's unit is a cause (Acts); the first one
// that does not is returned as information only. "" Unit: none ran near the stop.
func (s *service) firewallCause(ctx context.Context, k serviceKind, stop sysStamp) fwCause {
	if !stop.ok {
		return fwCause{}
	}
	out, err := s.d.runner.Output(ctx, "systemctl", "list-units", "--all", "--plain", "--no-legend", "--no-pager", "*firewall*-failed.service")
	if err != nil {
		return fwCause{}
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
	var near fwCause
	mine := s.unitFileName(k)
	for _, u := range units {
		p, ok := s.showPropsMax(ctx, serviceSystemdSystem, fwProps, u, fwValueMax)
		if !ok {
			continue
		}
		close := false
		for _, key := range []string{"ActiveEnterTimestamp", "InactiveEnterTimestamp"} {
			if t := parseSysStamp(p[key]); t.ok {
				d := t.at.Sub(stop.at)
				if d < 0 {
					d = -d
				}
				close = close || d <= stopWindow
			}
		}
		if !close {
			continue
		}
		for _, key := range []string{"ExecStart", "ExecStartPre", "ExecStartPost"} {
			if actsOn(p[key], mine, s.d.userName) {
				return fwCause{Unit: u, Acts: true}
			}
		}
		if near.Unit == "" {
			near = fwCause{Unit: u, Unread: p["ExecStart"] == ""}
		}
	}
	return near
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
	rec, _ := s.readRunRecord()
	return s.explainStop(ctx, k, false, rec)
}

// explainStop reads the unit's stop record. previous is true when the unit runs again and the stamp is the stop that came before this run.
func (s *service) explainStop(ctx context.Context, k serviceKind, previous bool, rec runRecord) stopReport {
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
	// A stop that cirak itself asked for (cirak stop, restart, upgrade) is that, whatever ran near it: an own firewall unit also ends the service with result success, so the
	// result cannot tell them apart, but only cirak's own commands write a request into the run record.
	if verb, ok := rec.askedStop(stop); ok {
		who := "cirak " + verb
		if verb == "cirak" { // the command could not be told from its arguments
			who = "a cirak command"
		}
		return stopReport{Kind: "asked", Level: "ok", Text: fmt.Sprintf("stopped by %s at %s (the run record): not a firewall unit; cirak start brings it back", who, rec.asked.UTC().Format("2006-01-02 15:04:05Z"))}
	}
	cause := s.firewallCause(ctx, k, stop)
	if cause.Acts {
		what := "stopped"
		if previous {
			// the Health page shows 200 characters: say it short, and keep the long text for status and doctor
			return stopReport{Kind: "firewall", Level: "warn", Text: fmt.Sprintf("the previous run was stopped by a fail-closed firewall unit (%s) at %s: see docs/runbooks/bridge-down.md, then cirak start",
				shortUnit(cause.Unit), stop.text)}
		}
		return stopReport{Kind: "firewall", Level: "warn", Text: fmt.Sprintf(
			"%s by a fail-closed firewall unit (%s) at %s: that unit ran within %d minutes of the stop and its ExecStart names %s, and the service itself ended with result %s (exit status %s). "+
				"The firewall refresh must PASS before a start keeps running, so look at it first (%s), then run cirak start. Cirak never calls root and edits no unit.",
			what, cause.Unit, stop.text, int(stopWindow/time.Minute), s.unitFileName(k), result, status, runbookHint)}
	}
	info := ""
	if cause.Unit != "" { // information, not a cause: nothing readable shows that it acts on this Bridge
		info = fmt.Sprintf("; a firewall unit (%s) ran near the stop, but its ExecStart does not stop %s, so nothing shows that it acts on this Bridge", cause.Unit, s.unitFileName(k))
		if cause.Unread {
			info = fmt.Sprintf("; a firewall unit (%s) ran near the stop, but its ExecStart could not be read here (absent, or longer than %d characters), so nothing shows whether it acts on this Bridge", cause.Unit, fwValueMax-1)
		}
	}
	if result != "success" {
		return stopReport{Kind: "failed", Level: "warn", Text: fmt.Sprintf("ended at %s with result %s (exit status %s); see journalctl --user -u cirak.service, then cirak start (%s)%s", stop.text, result, status, runbookHint, info)}
	}
	if info == "" {
		info = fmt.Sprintf(": no firewall unit named *-failed ran within %d minutes of it", int(stopWindow/time.Minute))
	}
	return stopReport{Kind: "normal", Level: "ok", Text: fmt.Sprintf("stopped normally at %s (result success)%s; cirak start brings it back", stop.text, info)}
}

// shortUnit bounds a unit name for the Health row.
func shortUnit(u string) string {
	if r := []rune(u); len(r) > 40 {
		return string(r[:37]) + "..."
	}
	return u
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
	case "asked":
		rep.ok("service: %s", r.Text)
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

// runRecord is the Bridge's own record of a run: when it started, when it ended through its own shutdown, and the stop a cirak command asked for (verb and time).
type runRecord struct {
	started, stopped, asked time.Time
	verb                    string
}

var askVerb = regexp.MustCompile(`^[a-z-]{1,16}$`)

// askedStop says whether this run ended because a cirak command asked it to: the request was written before the stop, and the Bridge's own clean shutdown followed within a few
// minutes. A request on a run that was then killed, or that kept running, is not the cause of a later stop.
func (r runRecord) askedStop(stop sysStamp) (string, bool) {
	if r.asked.IsZero() || r.stopped.IsZero() || r.verb == "" || !stop.ok {
		return "", false
	}
	if d := r.stopped.Sub(r.asked); d < -2*time.Second || d > askWindow {
		return "", false
	}
	if d := stop.abs.Sub(r.asked); d < -2*time.Second || d > askWindow { // the manager's own stop time must be inside the window of the request too
		return "", false
	}
	return r.verb, true
}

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
		if v, ok := strings.CutPrefix(line, "asked="); ok {
			if verb, at, found := strings.Cut(v, " "); found && askVerb.MatchString(verb) {
				if t, err := time.Parse(time.RFC3339, at); err == nil {
					r.verb, r.asked = verb, t
				}
			}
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
	if !r.asked.IsZero() && askVerb.MatchString(r.verb) {
		text += "asked=" + r.verb + " " + r.asked.UTC().Format(time.RFC3339) + "\n"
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

// withdrawStopRequest takes the request back out of the record when the stop it announced failed: nothing was stopped, so a later stop is not this one.
func (s *service) withdrawStopRequest() {
	if r, ok := s.readRunRecord(); ok && !r.asked.IsZero() {
		r.asked, r.verb = time.Time{}, ""
		s.writeRunRecord(r)
	}
}

// requesterVerb is the cirak command that is stopping the service ("upgrade", "restart", "stop", ...), from its own argument list; "cirak" when it cannot be told.
var requesterArgs = func() []string { return os.Args }

func requesterVerb() string {
	if a := requesterArgs(); len(a) > 1 && askVerb.MatchString(a[1]) {
		return a[1]
	}
	return "cirak"
}

// recordStopRequest writes into the run record that a cirak command is about to stop the service. It is called before the stop is sent, only when there is a record of a
// running Bridge, and it never fails a stop.
func (s *service) recordStopRequest(now time.Time) {
	if r, ok := s.readRunRecord(); ok {
		r.asked, r.verb = now, requesterVerb()
		r.stopped = time.Time{}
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
			if r := s.explainStop(ctx, k, true, prev); r.Kind == "firewall" || (had && r.Kind == "asked") {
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
