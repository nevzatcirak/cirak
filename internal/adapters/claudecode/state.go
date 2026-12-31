package claudecode

import (
	"sort"
	"strconv"
	"strings"
)

// This file is ADR-021 §3 as a pure function: events, exit status and the
// Bridge's own records (interrupts it sent, deadlines that fired) in, a verdict
// out. It never does I/O, reads no clock and starts nothing.

// Config is what the verdict depends on besides the stream.
type Config struct {
	RequestedUUID   string   // exact session the Bridge resumed
	CanonicalRoot   string   // the session's approved root, after ADR-014 checks
	AllowedVersions []string // exact claude_code_version strings (§8.5)
	Tools           []string // the configured built-in tool profile
	// PermissionMode is the permissionMode the init event must report: empty means "default" (every resume shape). The
	// create bootstrap of ADR-035 S1 sets "dontAsk", the mode its argv pins.
	PermissionMode string
	// Extensions is the D81 approved-set policy of a worker run. Nil keeps the older rule (no plugin and no MCP server at all), which every other
	// profile uses; non-nil replaces the plugins and mcp_servers count checks by names within the baseline and the approved set.
	Extensions *ExtensionPolicy
	// FailOnExtensionRefusal makes a refusal that is ONLY about the D81 extension set a definite failure: state failed, code EXTENSIONS_UNAPPROVED, the guard released once
	// the child is reaped. It is set for a worker start (a send_prompt) and, with ReleaseRefusalByCheck, for a create bootstrap (D89 item 1.2).
	FailOnExtensionRefusal bool
	// ReleaseRefusalByCheck keeps GuardReleased false on that definite failure: the guard is freed by the create auto-release (#1284: the live check that the child exited
	// and its process group is empty, a settle window, a re-check and the audit line), not by the verdict. Set for a create bootstrap only.
	ReleaseRefusalByCheck bool
}

// StepKind is the kind of one input to the machine, in the order it happened.
type StepKind int

const (
	StepLine                StepKind = iota + 1 // one stdout line (Event)
	StepStreamBroken                            // decoder bound or read error: the stream is unusable
	StepEOF                                     // stdout reached EOF
	StepExit                                    // the child was waited (ExitCode / ExitSignal / ExitUnknown)
	StepUserInterrupt                           // interrupt_execution sent SIGINT (reason user)
	StepCap                                     // the wall-clock cap fired
	StepGraceExpired                            // the exit grace after a result ended
	StepShutdown                                // Bridge Close while the run is live
	StepEscalationExhausted                     // SIGINT and SIGTERM waits ended with the child alive
	StepSpawnFailed                             // fork/exec failed
	StepStdinFailed                             // the stdin write failed; Accepted bytes were taken
)

// Step is one input. Only the fields of its Kind are read. The runner (slice 2)
// must feed StepStreamBroken, if the decoder stopped on a bound, BEFORE StepEOF
// and StepExit: a broken stream after a result is row 8, and the machine decides
// when both EOF and the exit were fed.
type Step struct {
	Kind        StepKind
	Event       Event  // StepLine
	ExitCode    int    // StepExit
	ExitSignal  string // StepExit: non-empty when the child died of a signal
	ExitUnknown bool   // StepExit: wait failed or the status could not be obtained
	Accepted    int    // StepStdinFailed
}

// Action is what the Bridge must do after a Feed.
type Action struct {
	// Interrupt is the reason of an interrupt (SIGINT, then the §4 escalation)
	// the Bridge must send now: "latch", "cap", "grace" or "shutdown".
	Interrupt string
}

// Verdict is the machine's output. State is one of running, submitting,
// completed, failed, interrupted, unknown.
type Verdict struct {
	Decided bool
	Row     string // the §3 row that decided: 0 9 6a 9s 6b 1 1s 2 8 3 4 5 6 7 10
	State   string
	Code    string // failure code for failed
	Reason  string // unresolved reason for unknown
	Detail  string // enum string for audit, never free text

	GuardReleased    bool
	ChildUnconfirmed bool
	Retryable        bool

	InterruptReasons []string // ordered, one entry per interrupt the Bridge sent
	LateLines        int      // late_lines_after_verdict
	LateResult       bool     // late_result_seen
	ForeignEvents    int      // events of another session, counted only
	Violations       []string // init verification failures (row 0)
	// InitDetail names the failed init checks as closed words and counts ("session_id,mcp_servers=31,tools_extra=2"), never a
	// value the CLI reported (R3-LIVE #809): it is how a live IDENTITY_MISMATCH is read without a debugger.
	InitDetail string
	// ExtensionNames are the new or denied plugin and MCP names of an EXTENSIONS_UNAPPROVED refusal, cleaned (CleanExtensionName); names only.
	ExtensionNames []string
	// ObservedPlugins and ObservedMCP are every name the refused init event reported (cleaned, at most 256 each): what `cirak claude extensions approve` shows.
	ObservedPlugins, ObservedMCP []string

	// LoginEnded says the run ended, or could not go on, because the Claude login ended: the CLI's own fields said so (LOGIN-ENDED, #2951), not a word of the agent.
	LoginEnded bool

	Subtype           string
	TerminalReason    string
	NumTurns          int
	ExitClass         string // zero, nonzero, signal, unknown, none
	CostUSD           float64
	PermissionDenials []Denial
}

// ignorableTrailers are event types that do NOT count as an event after the final
// result. It starts EMPTY and is extended only from a live multi-run capture of
// the post-result stream (a slice 1 operator acceptance item, ADR-021 §3 row 8).
var ignorableTrailers = map[string]struct{}{}

func ignorable(e Event) bool {
	if e.Undecodable {
		return false
	}
	key := e.Type
	if e.Subtype != "" {
		key += "/" + e.Subtype
	}
	_, ok := ignorableTrailers[key]
	return ok
}

var hookEvents = map[string]bool{"hook_started": true, "hook_progress": true, "hook_response": true, "plugin_install": true}

// Machine accumulates steps. Use Decide for the one-shot form.
type Machine struct {
	cfg Config

	decided, latched bool
	v                Verdict
	extFinding       ExtensionFinding // the D81 init finding of the refused init event
	evidence         *StartEvidence   // ADR-041 T4: the checked init facts of this run (nil before the init, or for one that cannot be read)

	initSeen, initOK bool
	results          int
	last             *ResultInfo
	loginEnded       bool // LOGIN-ENDED (#2951): the stream said, in the CLI's own fields, that the login ended
	after            int
	abortedSeen      bool
	resultBeforeInit bool // a correlated result preceded the valid init (§3 row 3: init, THEN one result)
	userInterrupt    bool
	broken           bool
	eof, exited      bool
	exit             Step
	interrupts       []string
	foreign          int
}

// NewMachine starts a run that has been spawned and fed its prompt.
func NewMachine(cfg Config) *Machine { return &Machine{cfg: cfg} }

// Decide feeds every step and returns the verdict (Decided is false if the steps
// do not settle the run).
func Decide(cfg Config, steps []Step) Verdict {
	m := NewMachine(cfg)
	for _, s := range steps {
		m.Feed(s)
	}
	return m.Verdict()
}

// Verdict returns the current verdict; a run that is not decided is reported as
// submitting (no init yet) or running (init correlated).
func (m *Machine) Verdict() Verdict {
	v := m.v
	v.InterruptReasons = append([]string(nil), m.interrupts...)
	v.ForeignEvents = m.foreign
	if v.ExitClass == "" {
		v.ExitClass = "none"
	}
	if !m.decided {
		v.State = "submitting"
		if m.initOK {
			v.State = "running"
		}
	}
	return v
}

// Feed advances the machine by one step.
func (m *Machine) Feed(s Step) Action {
	if m.decided {
		m.audit(s)
		return Action{}
	}
	switch s.Kind {
	case StepLine:
		return m.line(s.Event)
	case StepStreamBroken:
		m.broken = true
	case StepEOF:
		m.eof = true
		m.settle()
	case StepExit:
		m.recordExit(s)
		if s.ExitUnknown && m.results > 0 {
			m.latch("6a", "unknown", "EXIT_UNCONFIRMED", "exit_status_unavailable")
			m.v.ChildUnconfirmed = true
			return Action{}
		}
		m.exited = true
		m.settle()
	case StepUserInterrupt:
		if !m.userInterrupt {
			m.userInterrupt = true
			m.interrupts = append(m.interrupts, "user")
		}
	case StepCap:
		m.interrupts = append(m.interrupts, "cap")
		m.latch("9", "unknown", "MONITOR_EXPIRED", "wall_clock_cap")
		return Action{Interrupt: "cap"}
	case StepGraceExpired:
		if m.results > 0 {
			m.interrupts = append(m.interrupts, "grace")
			m.latch("6a", "unknown", "EXIT_UNCONFIRMED", "exit_grace_expired")
			m.v.ChildUnconfirmed = true
			return Action{Interrupt: "grace"}
		}
	case StepShutdown:
		m.interrupts = append(m.interrupts, "shutdown")
		m.latch("9s", "unknown", "MANAGER_CLOSED", "bridge_shutdown")
		return Action{Interrupt: "shutdown"}
	case StepEscalationExhausted:
		if m.userInterrupt && !m.abortedSeen {
			m.latch("6b", "unknown", "ABORT_UNCONFIRMED", "user_interrupt_escalation_exhausted")
			m.v.ChildUnconfirmed = true
		}
	case StepSpawnFailed:
		m.decide("1", "failed", "PRE_SUBMISSION_UNAVAILABLE", "", "spawn_failed", true)
	case StepStdinFailed:
		if s.Accepted <= 0 {
			m.decide("1", "failed", "PRE_SUBMISSION_UNAVAILABLE", "", "stdin_rejected_all_bytes", true)
		} else {
			m.latch("1s", "unknown", "SUBMISSION_UNCONFIRMED", "stdin_failed_after_partial_write")
		}
	}
	return Action{}
}

func (m *Machine) correlated(e Event) bool { return e.SessionID == m.cfg.RequestedUUID }

func (m *Machine) line(e Event) Action {
	if e.Undecodable {
		m.countAfter(e)
		return Action{}
	}
	if !m.initSeen && e.Type == "system" && hookEvents[e.Subtype] {
		m.v.Violations = append(m.v.Violations, "pre_init_hook_event")
		m.interrupts = append(m.interrupts, "latch")
		m.latch("0", "unknown", "IDENTITY_MISMATCH", "init_verification")
		return Action{Interrupt: "latch"}
	}
	if e.Type == "system" && e.Subtype == "init" && !m.initSeen {
		m.initSeen = true
		viol := m.checkInit(e.Init)
		m.recordEvidence(e.Init, viol)
		if len(viol) > 0 {
			m.v.Violations = viol
			m.v.InitDetail = m.initDetail(e.Init, viol)
			m.interrupts = append(m.interrupts, "latch")
			reason := "IDENTITY_MISMATCH"
			if onlyExtensionViolations(viol) {
				reason = "EXTENSIONS_UNAPPROVED" // D81: a distinct reason, so the operator reads "approve the set", not "wrong session"
			}
			if definiteStartRefusal(viol) && m.cfg.FailOnExtensionRefusal {
				// Live S4 (rc.14): the refusal is decided at system/init, before any model turn, with every identity fact verified (the session id, the directory, the mode,
				// the login, the version, the tools): nothing ran, nothing is uncertain. A definite failure frees the session.
				m.decide("0", "failed", reason, reason, "init_verification", !m.cfg.ReleaseRefusalByCheck)
				m.latched = true
				return Action{Interrupt: "latch"}
			}
			m.latch("0", "unknown", reason, "init_verification")
			return Action{Interrupt: "latch"}
		}
		m.initOK = true
		if m.results > 0 {
			// ADR-021 §3 row 3: "init correlated, then exactly one result". A result
			// that came first is never terminal proof (rows 3, 4, 5, 7): row 10.
			m.resultBeforeInit = true
		}
		return Action{}
	}
	if e.Type == "result" {
		if e.Result == nil || !m.correlated(e) {
			m.foreign++
			m.countAfter(e)
			return Action{}
		}
		m.results++
		m.last = e.Result
		if r := e.Result; r.IsError != nil && *r.IsError && loginResult(r) {
			m.loginEnded = true
		}
		if r := e.Result; r.IsError != nil && *r.IsError && abortedReason(r.TerminalReason) {
			m.abortedSeen = true
		}
		return Action{}
	}
	if e.SessionID != "" && !m.correlated(e) {
		m.foreign++
	}
	if e.Type == "assistant" && e.AssistantError == loginAssistantError && m.correlated(e) {
		m.loginEnded = true
	} else if m.results == 0 && (e.Type == "assistant" || e.Type == "user") && m.correlated(e) {
		// FIX-2960 (A's P2-1 in #2963): the run's own session went on after an authentication_failed (an assistant turn or a tool result): the login worked after it, so a later ending for
		// another reason is not the login's. Only the assistant error is cleared; the result's own evidence (set above) is read after the last event.
		m.loginEnded = false
	}
	m.countAfter(e)
	return Action{}
}

// countAfter counts a line that arrived after the final correlated result: every
// non-empty line counts, decodable or not, unless its type is on the (empty)
// ignorable list.
func (m *Machine) countAfter(e Event) {
	if m.results > 0 && !ignorable(e) {
		m.after++
	}
}

func cleanNames(l []string) []string {
	if len(l) > maxExtNames {
		l = l[:maxExtNames]
	}
	out := make([]string, 0, len(l))
	for _, n := range l {
		if ValidExtensionName(n) { // a name that cannot be approved is left out of the list approve shows; it stays "new" at every init
			out = append(out, n)
		}
	}
	return uniqSorted(out)
}

// onlyExtensionViolations reports a refusal that is about the D81 extension set alone: every other init check passed.
func onlyExtensionViolations(viol []string) bool {
	for _, v := range viol {
		switch v {
		case "extensions_unapproved", "extensions_denied", "extensions_unknown":
		default:
			return false
		}
	}
	return len(viol) > 0
}

// definiteStartRefusal is the one rule of which init refusals are definite: only the ones that name an unapproved or denied extension and nothing else (every other check
// of the init event held, so the run is the right session, in the right directory, under the right mode, login, version and tools, and the CLI reported the lists that
// were refused). Any other violation, alone or beside those, keeps ADR-021 row 0: unknown, guard kept (a wrong session, directory, mode or login says the child may have
// been something else; lists the CLI did not report say nothing about what it loaded).
func definiteStartRefusal(viol []string) bool {
	if len(viol) == 0 {
		return false
	}
	for _, v := range viol {
		if v != "extensions_unapproved" && v != "extensions_denied" {
			return false
		}
	}
	return true
}

func (m *Machine) checkInit(i *InitInfo) []string {
	if i == nil {
		return []string{"init_unreadable"}
	}
	var v []string
	wantMode := m.cfg.PermissionMode
	if wantMode == "" {
		wantMode = "default"
	}
	if i.PermissionMode != wantMode {
		v = append(v, "permission_mode")
	}
	if i.APIKeySource != "none" {
		v = append(v, "api_key_source")
	}
	if i.CWD != m.cfg.CanonicalRoot || m.cfg.CanonicalRoot == "" {
		v = append(v, "cwd")
	}
	if i.SessionID != m.cfg.RequestedUUID {
		v = append(v, "session_id")
	}
	if !contains(m.cfg.AllowedVersions, i.Version) {
		v = append(v, "claude_code_version")
	}
	if m.cfg.Extensions == nil {
		if !i.MCPServersKnown || i.MCPServers != 0 {
			v = append(v, "mcp_servers")
		}
		if !i.PluginsKnown || i.Plugins != 0 {
			v = append(v, "plugins")
		}
	} else {
		// D81: the observed names must be within the baseline and the approved set; the status of a server is never read.
		if !i.MCPNamesKnown || !i.PluginNamesKnown {
			v = append(v, "extensions_unknown")
		} else if f := m.cfg.Extensions.Compare(i.PluginNames, i.MCPNames); !f.Empty() {
			if len(f.Denied) > 0 {
				v = append(v, "extensions_denied")
			}
			if len(f.NewPlugins)+len(f.NewMCP) > 0 {
				v = append(v, "extensions_unapproved")
			}
			m.v.ExtensionNames = f.Names()
			m.v.ObservedPlugins, m.v.ObservedMCP = cleanNames(i.PluginNames), cleanNames(i.MCPNames)
			m.extFinding = f
		}
	}
	tools := i.Tools
	if m.cfg.Extensions != nil && m.cfg.Extensions.Account {
		// D81: a connector's tools are listed in init as mcp__<server>__<tool>; the names of the servers are checked by the extension check above
		// (and the deny rules keep the Cirak connector out), so the built-in tools are compared exactly and the mcp__ ones are not. Only when the policy can approve an MCP
		// server at all (the account opt-in): with it off, and in a container (an empty policy), no server is approved, so an mcp__ tool is an extra tool and the run is refused
		// (FIX-2007, review #2008 P2-1).
		tools = withoutMCPTools(i.Tools)
	}
	if !i.ToolsKnown || !sameSet(tools, m.cfg.Tools) {
		v = append(v, "tools")
	}
	return v
}

// initDetail renders the failed checks of the init event as a closed list: the check name and, for the three count checks,
// the number of entries the CLI reported (never a name, id, path or version it reported).
func (m *Machine) initDetail(i *InitInfo, viol []string) string {
	var out []string
	for _, v := range viol {
		switch v {
		case "claude_code_version":
			out = append(out, "version")
		case "mcp_servers":
			out = append(out, countWord("mcp_servers", i != nil && i.MCPServersKnown, func() int { return i.MCPServers }))
		case "plugins":
			out = append(out, countWord("plugins", i != nil && i.PluginsKnown, func() int { return i.Plugins }))
		case "extensions_unapproved":
			out = append(out, "extensions_unapproved=plugins"+intWord(len(m.extFinding.NewPlugins))+"_mcp"+intWord(len(m.extFinding.NewMCP)))
		case "extensions_denied":
			out = append(out, "extensions_denied="+intWord(len(m.extFinding.Denied)))
		case "extensions_unknown":
			out = append(out, "extensions=unknown")
		case "tools":
			if i == nil || !i.ToolsKnown {
				out = append(out, "tools=unknown")
				continue
			}
			extra, missing := toolDiff(i.Tools, m.cfg.Tools)
			if extra > 0 {
				out = append(out, "tools_extra="+intWord(extra))
			}
			if missing > 0 {
				out = append(out, "tools_missing="+intWord(missing))
			}
			if extra == 0 && missing == 0 {
				out = append(out, "tools_duplicates")
			}
		default:
			out = append(out, v)
		}
	}
	return strings.Join(out, ",")
}

func countWord(name string, known bool, n func() int) string {
	if !known {
		return name + "=unknown"
	}
	return name + "=" + intWord(n())
}

func intWord(n int) string { return strconv.Itoa(n) }

// toolDiff counts the reported tools that are not in the allowed set and the allowed tools that were not reported.
func toolDiff(got, want []string) (extra, missing int) {
	g, w := map[string]bool{}, map[string]bool{}
	for _, x := range got {
		g[x] = true
	}
	for _, x := range want {
		w[x] = true
	}
	for x := range g {
		if !w[x] {
			extra++
		}
	}
	for x := range w {
		if !g[x] {
			missing++
		}
	}
	return extra, missing
}

func contains(list []string, s string) bool {
	if s == "" {
		return false
	}
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// withoutMCPTools drops the connector tool names (mcp__<server>__<tool>) of an init tools list; every other name stays, duplicates included.
func withoutMCPTools(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		if !strings.HasPrefix(t, "mcp__") {
			out = append(out, t)
		}
	}
	return out
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] || (i > 0 && x[i] == x[i-1]) {
			return false
		}
	}
	return true
}

func (m *Machine) recordExit(s Step) {
	m.exit = s
	switch {
	case s.ExitUnknown:
		m.v.ExitClass = "unknown"
	case s.ExitSignal != "":
		m.v.ExitClass = "signal"
	case s.ExitCode == 0:
		m.v.ExitClass = "zero"
	default:
		m.v.ExitClass = "nonzero"
	}
}

// audit records what arrives after the verdict was decided. A latched verdict
// keeps counting late lines and results; nothing can change the verdict.
func (m *Machine) audit(s Step) {
	switch s.Kind {
	case StepLine:
		if !m.latched {
			return
		}
		m.v.LateLines++
		if s.Event.Type == "result" && !s.Event.Undecodable {
			m.v.LateResult = true
		}
	case StepExit:
		if m.latched {
			m.recordExit(s)
		}
	case StepEscalationExhausted:
		if m.latched && (m.v.Row == "0" || m.v.Row == "9" || m.v.Row == "6a") {
			m.v.ChildUnconfirmed = true
		}
	}
}

func (m *Machine) fillResult() {
	if r := m.last; r != nil {
		m.v.Subtype, m.v.TerminalReason, m.v.CostUSD = r.Subtype, r.TerminalReason, r.CostUSD
		if r.NumTurns != nil {
			m.v.NumTurns = *r.NumTurns
		}
		m.v.PermissionDenials = append([]Denial(nil), r.Denials...)
	}
}

func (m *Machine) decide(row, state, code, reason, detail string, released bool) {
	m.fillResult()
	m.v.LoginEnded = m.loginEnded && state != "completed"
	m.decided = true
	m.v.Decided, m.v.Row, m.v.State, m.v.Code, m.v.Reason, m.v.Detail, m.v.GuardReleased = true, row, state, code, reason, detail, released
}

// latch decides at the moment the event happens; later input is audit-only.
func (m *Machine) latch(row, state, reason, detail string) {
	m.decide(row, state, "", reason, detail, false)
	m.latched = true
}

func (m *Machine) exitZero() bool {
	return m.exited && !m.exit.ExitUnknown && m.exit.ExitSignal == "" && m.exit.ExitCode == 0
}
func (m *Machine) exitNonZero() bool {
	return m.exited && !m.exit.ExitUnknown && (m.exit.ExitSignal != "" || m.exit.ExitCode != 0)
}

// settle runs the non-latched part of the table once stdout reached EOF and the
// child was waited. Order: 1 2 8 3 4 5 6 7 10 (rows 0 9 6a 9s 6b are latches).
func (m *Machine) settle() {
	if !m.eof || !m.exited {
		return
	}
	r := m.last
	isErr := r != nil && r.IsError != nil && *r.IsError
	aborted := isErr && abortedReason(r.TerminalReason)
	switch {
	case m.exit.ExitUnknown:
		m.decide("10", "unknown", "", "", "exit_status_unavailable", false)
	case m.broken && m.results >= 1:
		// The stream ended on a bound (oversized line or total) after a correlated
		// result. The line that broke it was never decoded, so it cannot be
		// counted by countAfter; a non-empty line after the final result counts
		// (row 8), decodable or not. Without a result the run stays row 6.
		m.decide("8", "unknown", "", "", "stream_broken_after_result", false)
	case m.row2():
		m.decide("2", "failed", "NOT_FOUND", "", "session_not_found", true)
	case m.results >= 2:
		m.decide("8", "unknown", "", "", "multiple_results", false)
	case m.results >= 1 && m.after > 0:
		m.decide("8", "unknown", "", "", "event_after_final_result", false)
	case m.resultBeforeInit:
		m.decide("10", "unknown", "", "", "result_before_init", false)
	case m.results == 1 && m.initOK && r.Subtype == "success" && r.IsError != nil && !*r.IsError && m.exitZero():
		if r.TerminalReason == "completed" {
			m.decide("3", "completed", "", "", "", true)
		} else {
			m.decide("10", "unknown", "", "", "terminal_reason_unlisted", false)
		}
	case m.results == 1 && isErr && len(m.interrupts) == 0 && (m.exitNonZero() || aborted):
		m.decide("4", "failed", failureCode(r.Subtype), "", "", true)
	case m.results == 1 && m.userInterrupt && aborted:
		m.decide("5", "interrupted", "", "", "", true)
	case m.results == 0:
		reason := "PROCESS_ENDED_WITHOUT_RESULT"
		if m.userInterrupt {
			reason = "ABORT_UNCONFIRMED"
		}
		m.decide("6", "unknown", "", reason, "no_result", false)
	case m.results == 1 && r.Subtype == "success" && r.IsError != nil && !*r.IsError && m.exitNonZero():
		m.decide("7", "unknown", "", "", "success_result_exit_nonzero", false)
	default:
		m.decide("10", "unknown", "", "", "default", false)
	}
}

// row2 is the OBSERVED unknown-session shape (spike step 4): no init, one result
// of error_during_execution with num_turns 0 and the not-found message, exit 1,
// and no event after it.
func (m *Machine) row2() bool {
	r := m.last
	if m.initSeen || m.results != 1 || m.after != 0 || r == nil || r.Subtype != "error_during_execution" {
		return false
	}
	if r.NumTurns == nil || *r.NumTurns != 0 || m.exit.ExitSignal != "" || m.exit.ExitCode != 1 {
		return false
	}
	for _, e := range r.Errors {
		if strings.Contains(e, "No conversation found with session ID") {
			return true
		}
	}
	return false
}

// abortedReason is the closed set ADR-021 §3 row 5 accepts: the CLI's own
// terminal_reason for an interrupted turn. Any other aborted_* value is not an
// acknowledgement.
func abortedReason(r string) bool { return r == "aborted_tools" || r == "aborted_streaming" }

func failureCode(subtype string) string {
	if subtype == "" || len(subtype) > 64 {
		return "ERROR_UNKNOWN"
	}
	var b strings.Builder
	for _, c := range strings.ToUpper(subtype) {
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
