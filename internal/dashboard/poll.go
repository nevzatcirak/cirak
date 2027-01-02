package dashboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/access"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Polling JSON (ADR-023 section 4): GET /api/state (the list view model) and
// GET /api/state/session/<harness>/<id> (the detail view model), and the audit feed
// GET /api/audit. Each response carries an ETag (a hash of the body) and
// Last-Modified (the time the body last changed); a request whose If-None-Match
// matches gets 304 with no body. A view model is built at most once a second per key
// and concurrent builds of a key share one read (single-flight).

const (
	modelTTL       = time.Second // ADR-023 section 4: the view model is cached for 1 s
	modelMax       = 64
	maxModelBytes  = maxBodyBytes
	statePrefix    = "/api/state/session/"
	maxINMHeader   = 4096
	maxModTimeKeys = 256
)

// modelResult is one built view model.
type modelResult struct {
	body     []byte
	etag     string
	modified time.Time
}

type apiGuard struct {
	Held  bool   `json:"held"`
	State string `json:"state,omitempty"`
}

// apiSession is a session row of the polling JSON. Every string is the same
// normalized, length-bounded value the HTML shows; the client renders it with
// textContent, never as markup.
type apiSession struct {
	Harness       string   `json:"harness"`
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Root          string   `json:"root"`
	LifecycleRoot string   `json:"lifecycle_root,omitempty"`
	Archived      bool     `json:"archived,omitempty"`
	State         string   `json:"state"`
	Guard         apiGuard `json:"guard"`
	Current       string   `json:"current_execution,omitempty"`
	LastActivity  string   `json:"last_activity"`
	Href          string   `json:"href,omitempty"`
	// Display fields of the sessions table (A1.4): the script sets them with textContent and never decides a label.
	HarnessName string       `json:"harness_name"`
	StateLabel  string       `json:"state_label"`
	StateTone   string       `json:"state_tone"`
	GuardText   string       `json:"guard_text"`
	PathShort   string       `json:"path_short"`
	RootLabel   string       `json:"root_label,omitempty"`
	LastISO     string       `json:"last_activity_iso,omitempty"`
	Liveness    *apiLiveness `json:"liveness,omitempty"`
	// WaitingInput is the question of a waiting_for_input session (D70): the text and when it was asked, never an age (it would change every second and the ETag with it).
	WaitingInput *apiWaiting `json:"waiting_input,omitempty"`
	// D78: set only for a session of a configured agent workspace: the redacted label and project, the harness hint and the workspace's VS Code link. The
	// list script shows such a row in the Agents table and leaves it out of the repository groups.
	AgentLabel   string `json:"agent_label,omitempty"`
	AgentProject string `json:"agent_project,omitempty"`
	AgentHarness string `json:"agent_harness,omitempty"`
	AgentCode    string `json:"agent_code_href,omitempty"`
	// ADR-023 A2 S5: the figures as display text; the dash when the harness declares nothing (never zero, never a guess).
	TokensText string `json:"tokens_text"`
	CostText   string `json:"cost_text"`
	BranchText string `json:"branch_text"`
}

type apiWaiting struct {
	Question string `json:"question"`
	AskedAt  string `json:"asked_at,omitempty"`
}

type apiExec struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Started string `json:"started"`
	Updated string `json:"updated"`
	Ended   string `json:"ended"`
	Current bool   `json:"current"`
	// Model and Agent are the per-prompt selection after the redactor and the caps (ADR-023 A2 S2); omitted when the execution has none.
	Model string `json:"model,omitempty"`
	Agent string `json:"agent,omitempty"`
	// TokensText and CostText are the execution's declared usage, omitted when the harness declares none for it (ADR-023 A2 S5).
	TokensText string `json:"tokens_text,omitempty"`
	CostText   string `json:"cost_text,omitempty"`
	// Report and Permission are the liveness report and the pending-permission row of the CURRENT execution, as the
	// same parts the page renders; the script rebuilds those two blocks from them without deciding any label.
	Report     *reportView `json:"report,omitempty"`
	Permission *permView   `json:"permission,omitempty"`
	// Liveness is the A2.8 optional block and badge set of this execution, for the live poll.
	Liveness *apiLiveness `json:"liveness,omitempty"`
}

type apiBadge struct {
	Label string `json:"label"`
	Tone  string `json:"tone"`
	Title string `json:"title,omitempty"`
}

type apiLivenessTool struct {
	Name         string `json:"name"`
	RunningSince string `json:"running_since,omitempty"`
}

type apiThresholds struct {
	NoProgressS int `json:"no_progress_s"`
	ToolLongS   int `json:"tool_long_s"`
}

// apiLiveness is the optional A2 liveness block of the poll JSON and the public twin: closed words, bounded values
// and absolute timestamps only. Badges carry the same labels as the HTML; Text is the cell's short detail.
type apiLiveness struct {
	NativeStatus         string           `json:"native_status,omitempty"`
	RetryAttempt         *int64           `json:"retry_attempt,omitempty"`
	RetryMax             *int64           `json:"retry_max,omitempty"`
	RetryNextAt          string           `json:"retry_next_at,omitempty"`
	LastNativeProgressAt string           `json:"last_native_progress_at,omitempty"`
	RetryOverdue         bool             `json:"retry_overdue,omitempty"`
	Degraded             bool             `json:"degraded,omitempty"`
	DegradationReason    string           `json:"degradation_reason,omitempty"`
	StallSuspected       bool             `json:"stall_suspected,omitempty"`
	StallReason          string           `json:"stall_reason,omitempty"`
	Tool                 *apiLivenessTool `json:"tool,omitempty"`
	Explanation          string           `json:"explanation,omitempty"`
	CauseHint            string           `json:"cause_hint,omitempty"`
	CauseSource          string           `json:"cause_source,omitempty"`
	ProgressSource       string           `json:"progress_source,omitempty"`
	Thresholds           *apiThresholds   `json:"thresholds,omitempty"`
	ObservedAt           string           `json:"observed_at,omitempty"`
	UnavailableSince     string           `json:"unavailable_since,omitempty"`
	Badges               []apiBadge       `json:"badges,omitempty"`
	Text                 string           `json:"text,omitempty"`
}

func apiLivenessFor(l *Liveness, unavailableSince *time.Time, live livenessCell) *apiLiveness {
	if l == nil && unavailableSince == nil && len(live.Badges) == 0 && live.Text == "" {
		return nil
	}
	out := &apiLiveness{Text: live.Text}
	for _, b := range live.Badges {
		out.Badges = append(out.Badges, apiBadge{Label: b.Label, Tone: b.Tone, Title: b.Title})
	}
	if unavailableSince != nil && !unavailableSince.IsZero() {
		out.UnavailableSince = isoTime(*unavailableSince)
	}
	if l == nil {
		return out
	}
	out.NativeStatus = closedWord(l.NativeStatus, nativeStatuses)
	out.RetryAttempt, out.RetryMax = l.RetryAttempt, l.RetryMax
	if l.RetryNextAt != nil {
		out.RetryNextAt = isoTime(*l.RetryNextAt)
	}
	if l.LastNativeProgressAt != nil {
		out.LastNativeProgressAt = isoTime(*l.LastNativeProgressAt)
	}
	out.RetryOverdue = l.RetryOverdue
	out.Degraded = l.Degraded || l.DegradationReason != ""
	out.DegradationReason = closedReason(l.DegradationReason, degradationReasons)
	out.StallSuspected = l.StallSuspected
	out.StallReason = closedReason(l.StallReason, stallReasons)
	out.Explanation = closedReason(l.Explanation, explanations)
	out.CauseHint = closedString(l.CauseHint, causeHints)
	out.CauseSource = closedString(l.CauseSource, causeSources)
	out.ProgressSource = closedString(l.ProgressSource, progressSources)
	if !l.ObservedAt.IsZero() {
		out.ObservedAt = isoTime(l.ObservedAt)
	}
	if l.Tool != nil {
		out.Tool = &apiLivenessTool{Name: truncRunes(l.Tool.Name, 64)}
		if !l.Tool.RunningSince.IsZero() {
			out.Tool.RunningSince = isoTime(l.Tool.RunningSince)
		}
	}
	if l.Thresholds != nil {
		out.Thresholds = &apiThresholds{NoProgressS: l.Thresholds.NoProgressS, ToolLongS: l.Thresholds.ToolLongS}
	}
	return out
}

func closedReason(word string, m map[string]reasonInfo) string {
	if word == "" {
		return ""
	}
	if _, ok := m[word]; ok {
		return word
	}
	return "unknown"
}

func closedWord(word string, m map[string]chip) string {
	if word == "" {
		return ""
	}
	if _, ok := m[word]; ok {
		return word
	}
	return "unknown"
}

func closedString(word string, m map[string]string) string {
	if word == "" {
		return ""
	}
	if _, ok := m[word]; ok {
		return word
	}
	return "unknown"
}

type apiList struct {
	Kind      string       `json:"kind"`
	Connected bool         `json:"connected"`
	Message   string       `json:"message"`
	Truncated string       `json:"truncated,omitempty"`
	Count     int          `json:"count"`
	CountText string       `json:"count_text"`
	Sessions  []apiSession `json:"sessions"`
}

type apiDetail struct {
	Kind       string     `json:"kind"`
	Sig        string     `json:"sig"`
	Session    apiSession `json:"session"`
	Truncated  string     `json:"truncated,omitempty"`
	Executions []apiExec  `json:"executions"`
	// HumanHolder is the single-writer scan word of a Claude session (ClaudeHolderSource): none, found or unknown. Absent for an OpenCode session and for a
	// source without the capability.
	HumanHolder string `json:"human_holder,omitempty"`
	// HumanHolderPIDs (with "found" only, at most 8) and HumanHolderLabel (the console's text of the verdict) come with it (D74).
	HumanHolderPIDs  []int  `json:"human_holder_pids,omitempty"`
	HumanHolderLabel string `json:"human_holder_label,omitempty"`
}

func toAPISession(r sessionRow) apiSession {
	g := apiGuard{Held: r.Guard.Held}
	if g.Held {
		g.State = r.Guard.State
	}
	return apiSession{Harness: r.Harness, ID: r.ID, Title: r.Title, Root: r.Root, LifecycleRoot: r.LifecycleRoot, Archived: r.Archived, State: r.State, Guard: g, Current: r.Current, LastActivity: r.LastActivity, Href: r.Href,
		HarnessName: r.HarnessName, StateLabel: r.StateLabel, StateTone: r.StateTone, GuardText: r.GuardText, PathShort: r.PathShort, RootLabel: r.RootLabel, LastISO: r.LastISO,
		Liveness: apiLivenessFor(r.Liveness, r.UnavailableSince, r.Live), WaitingInput: apiWaitingFor(r),
		AgentLabel: r.AgentLabel, AgentProject: r.AgentProject, AgentHarness: r.AgentHarness, AgentCode: r.AgentCodeHref,
		TokensText: r.TokensText, CostText: r.CostText, BranchText: r.BranchText}
}

func apiWaitingFor(r sessionRow) *apiWaiting {
	if r.WaitingQuestion == "" {
		return nil
	}
	return &apiWaiting{Question: r.WaitingQuestion, AskedAt: r.WaitingISO}
}

// listRows applies the list cap and the row normalization once, for the HTML and
// the JSON alike. Every row goes through the page's redactor and the display caps (ADR-023 A2 S3, DQ6) before the paths are disambiguated and
// before the rows are grouped, so the group key and heading are built from the redacted root. A nil redactor only caps.
func listRows(rows []Session, red *Redactor) (out []sessionRow, truncated string) {
	if len(rows) > maxListRows {
		truncated = fmt.Sprintf("Showing the first %d of %d sessions.", maxListRows, len(rows))
		rows = rows[:maxListRows]
	}
	for _, s := range rows {
		row := toRow(s)
		redactRow(red, &row)
		out = append(out, row)
	}
	disambiguatePaths(out)
	rootLabels(out)
	return out, truncated
}

// rootLabels sets the group label of every row (the root relative to the lifecycle root when it lies under one, else
// the short path of A1.4) and disambiguates two roots whose labels would be identical, with the same 6-hex suffix the
// short paths use. groupRows and the list script both read the label, so a heading is never ambiguous.
func rootLabels(rows []sessionRow) {
	shared := map[string]map[string]bool{}
	for i := range rows {
		rows[i].RootLabel = groupLabel(rows[i].Root, rows[i].LifecycleRoot)
		if rows[i].RootLabel != rows[i].Root {
			if shared[rows[i].RootLabel] == nil {
				shared[rows[i].RootLabel] = map[string]bool{}
			}
			shared[rows[i].RootLabel][rows[i].Root] = true
		}
	}
	for i := range rows {
		if len(shared[rows[i].RootLabel]) > 1 && rows[i].RootLabel != rows[i].Root {
			rows[i].RootLabel += " (" + pathSuffix(rows[i].Root) + ")"
		}
	}
}

// disambiguatePaths gives a stable 6-hex suffix to the rows of one list whose shortened paths would render
// identically although their full paths differ (A1.4 item 1). Rows with the very same full path are the same
// place and get nothing; a path shown whole is never ambiguous.
func disambiguatePaths(rows []sessionRow) {
	full := map[string]map[string]bool{} // shortened form -> the distinct full paths that share it
	for _, r := range rows {
		if r.PathShort == r.Root {
			continue
		}
		if full[r.PathShort] == nil {
			full[r.PathShort] = map[string]bool{}
		}
		full[r.PathShort][r.Root] = true
	}
	for i := range rows {
		if len(full[rows[i].PathShort]) > 1 && rows[i].PathShort != rows[i].Root {
			rows[i].PathShort += " (" + pathSuffix(rows[i].Root) + ")"
		}
	}
}

// execRows applies the detail cap and normalization once, for the HTML and the JSON. The liveness report and the
// pending-permission row are built for the current execution only (A1.4 item 2).
func execRows(execs []Execution, red *Redactor) (out []execRow, truncated string) {
	if len(execs) > maxDetailRows {
		truncated = fmt.Sprintf("Showing the first %d of %d executions.", maxDetailRows, len(execs))
		execs = execs[:maxDetailRows]
	}
	seen := map[string]bool{}
	for _, e := range execs {
		state := normExecutionState(e.State)
		c := stateChip(state)
		id := truncRunes(e.ID, 128)
		row := execRow{
			ID: id, State: state, Current: e.Current,
			Started: fmtTime(e.Started), Updated: fmtTime(e.Updated), Ended: fmtTimePtr(e.Ended),
			StateLabel: c.Label, StateClass: chipClass(c.Tone), StartedISO: isoTime(e.Started), Live: cellFor(e),
			startedAt: e.Started, endedAt: e.Ended, updatedAt: e.Updated, Liveness: e.Liveness, UnavailableSince: e.UnavailableSince,
			Anchor: anchorFor(id, seen), Model: displayText(red, e.Model, maxModelRunes), Agent: displayText(red, e.Agent, maxAgentRunes),
		}
		if u := e.Usage.sanitized(); u != nil {
			row.TokensText, row.CostText = declaredText(tokensText(u)), declaredText(costText(u))
		}
		row.StopText = displayText(red, e.Stop, maxStopRunes)
		row.TroubleText = displayText(red, e.Trouble, maxStopRunes)
		if e.Current {
			row.Report = buildReport(e.Liveness, e.UnavailableSince)
			row.Perm = permissionRow(e.Permission)
		}
		out = append(out, row)
	}
	return out, truncated
}

// clockRows sets the fields of the HTML timeline that depend on the clock: the relative start, the duration of an
// ended execution, and the running time of one that has not ended. They never reach the JSON.
func clockRows(rows []execRow, now time.Time) {
	for i := range rows {
		r := &rows[i]
		r.StartedRel = relTime(now, r.startedAt)
		switch {
		case r.startedAt.IsZero():
			r.Duration = "-"
		case r.endedAt != nil:
			r.Duration = durationText(r.endedAt.Sub(r.startedAt))
		case terminalState(r.State):
			r.Duration = "-"
		case r.UnavailableSince != nil && !r.UnavailableSince.IsZero():
			// TRUTH-1 item 1 (#3176): a run whose end is not known because the Bridge's reads of the native server fail has no running time to show: the clock stands still at the last news, and the
			// words say so. "Running for 42 min" would be a number nobody measured.
			r.Duration = "No answer since " + r.UnavailableSince.UTC().Format("15:04Z")
		default:
			r.Duration = "Running for " + durationText(now.Sub(r.startedAt))
		}
		if r.Report != nil {
			stampReport(r.Report, now)
		}
		if r.Perm != nil {
			for j := range r.Perm.Parts {
				stampPart(&r.Perm.Parts[j], now)
			}
		}
	}
}

// stampReport sets the relative text of every time part of a report (HTML only).
func stampReport(v *reportView, now time.Time) {
	for i := range v.Rows {
		for j := range v.Rows[i].Parts {
			stampPart(&v.Rows[i].Parts[j], now)
		}
	}
}

func stampPart(p *part, now time.Time) {
	if p.Kind == "time" {
		p.Rel = relTimeISO(now, p.ISO)
	}
}

// execSignature identifies the shape of the timeline: which executions exist, their states, which is current and
// which blocks it carries. The script reloads the page when the polled model's signature differs from the one the
// page was rendered with, and updates the report and the permission row in place otherwise.
func execSignature(rows []execRow) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(r.ID + ":" + r.State)
		if r.Current {
			b.WriteString(":c")
		}
		if r.Report != nil {
			b.WriteString("r")
		}
		if r.Perm != nil {
			b.WriteString("p")
		}
	}
	return b.String()
}

func (d *dash) buildList(ctx context.Context) ([]byte, error) {
	m := apiList{Kind: "list", Sessions: []apiSession{}}
	if _, none := d.src.(NullSource); none {
		m.Message = "No data source is connected."
		return json.Marshal(m)
	}
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	m.Connected = true
	m.Message = fmt.Sprintf("%d sessions.", len(rows))
	m.Count, m.CountText = len(rows), sessionsCountText(len(rows))
	shown, trunc := d.listRows(rows)
	agentCodeHrefs(shown, d.codeLink)
	m.Truncated = trunc
	for _, r := range shown {
		m.Sessions = append(m.Sessions, toAPISession(r))
	}
	return json.Marshal(m)
}

func (d *dash) buildDetail(ctx context.Context, harness, id string) ([]byte, error) {
	det, err := d.src.SessionDetail(ctx, harness, id)
	if err != nil {
		return nil, err
	}
	if det.Harness != harness || det.ID != id {
		return nil, ErrNotFound // never a session other than the one requested
	}
	row := toRow(det.Session)
	redactRow(d.red, &row)
	m := apiDetail{Kind: "detail", Session: toAPISession(row), Executions: []apiExec{}}
	execs, trunc := execRows(det.Executions, d.red)
	m.Truncated = trunc
	for _, e := range execs {
		m.Executions = append(m.Executions, apiExec{ID: e.ID, State: e.State, Started: e.Started, Updated: e.Updated, Ended: e.Ended, Current: e.Current,
			Model: e.Model, Agent: e.Agent, TokensText: e.TokensText, CostText: e.CostText,
			Report: e.Report, Permission: e.Perm, Liveness: apiLivenessFor(e.Liveness, e.UnavailableSince, e.Live)})
	}
	m.Sig = execSignature(execs)
	if v, ok := d.claudeHolder(ctx, harness, id); ok {
		m.HumanHolder, m.HumanHolderPIDs, m.HumanHolderLabel = v.Word, v.PIDs, v.Label()
	}
	return json.Marshal(m)
}

// holderVerdict is the single-writer answer as the console shows it: one of the three words, and the holders' pids with "found" only.
type holderVerdict struct {
	Word string
	PIDs []int
}

// Label is the verdict as the console detail page shows it (D74). It names no path and no command line: only the word and, for "found", the pids.
func (v holderVerdict) Label() string {
	switch v.Word {
	case "none":
		return "single writer: no other claude holds it"
	case "found":
		if len(v.PIDs) == 0 {
			return "single writer: held by another claude (watch-only)"
		}
		ids := make([]string, len(v.PIDs))
		for i, p := range v.PIDs {
			ids[i] = strconv.Itoa(p)
		}
		return "single writer: held by another claude, pid " + strings.Join(ids, ", ") + " (watch-only)"
	}
	return "single writer: unknown (scan did not finish)"
}

// claudeHolder asks the optional ClaudeHolderSource for a Claude session (false for another harness or a source without the capability).
func (d *dash) claudeHolder(ctx context.Context, harness, id string) (holderVerdict, bool) {
	src, ok := d.src.(ClaudeHolderSource)
	if !ok || harness != harnessClaudeCode {
		return holderVerdict{}, false
	}
	w, pids := src.ClaudeHolder(ctx, harness, id)
	return holderVerdict{Word: holderWord(w), PIDs: holderPIDs(holderWord(w), pids)}, true
}

// holderWord keeps the three words of the scan and reads anything else as unknown, so a source can never put its own text in the JSON.
func holderWord(w string) string {
	switch w {
	case "none", "found":
		return w
	}
	return "unknown"
}

// maxHolderPIDs bounds the pids the page and the JSON carry.
const maxHolderPIDs = 8

// holderPIDs keeps, for "found" only, at most maxHolderPIDs positive pids, sorted and without repeats.
func holderPIDs(word string, pids []int) []int {
	if word != "found" {
		return nil
	}
	var out []int
	seen := map[int]bool{}
	for _, p := range pids {
		if p > 0 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Ints(out)
	if len(out) > maxHolderPIDs {
		out = out[:maxHolderPIDs]
	}
	return out
}

type apiAudit struct {
	Enabled bool         `json:"enabled"`
	Limit   int          `json:"limit"`
	Entries []AuditEntry `json:"entries"`
}

func (d *dash) buildAudit(ctx context.Context) ([]byte, error) {
	m := apiAudit{Limit: AuditRingSize, Entries: []AuditEntry{}}
	if d.audit != nil {
		m.Enabled = true
		if e := d.auditFor(ctx); len(e) > 0 {
			m.Entries = e
		}
	}
	return json.Marshal(m)
}

// model returns the view model for key, built at most once a second and shared by
// concurrent callers. The build uses its own 5 s bound, detached from the caller, so a
// client that disconnects cannot hand its cancellation to the callers sharing the read.
func (d *dash) model(ctx context.Context, key string, build func(context.Context) ([]byte, error)) (modelResult, error) {
	// ADR-044 P1: a model is one person's. The cache is keyed by the person as well, so that the build of one person's list is never the answer of another's; a request with no person
	// has a key of its own (and builds nothing that is anybody's: the Source gives it an empty list).
	person, _ := access.PersonFrom(ctx)
	key = person + "\x01" + key
	return d.models.get(ctx, key, func(c context.Context) (modelResult, error) {
		bctx, cancel := context.WithTimeout(context.WithoutCancel(c), requestBound)
		defer cancel()
		body, err := build(bctx)
		if err != nil {
			return modelResult{}, err
		}
		if len(body) > maxModelBytes {
			return modelResult{}, errors.New("view model over its size bound")
		}
		sum := sha256.Sum256(body)
		etag := `"` + hex.EncodeToString(sum[:16]) + `"`
		return modelResult{body: body, etag: etag, modified: d.modifiedAt(key, etag)}, nil
	})
}

// modifiedAt is the time the model of key last changed: unchanged while the ETag is.
func (d *dash) modifiedAt(key, etag string) time.Time {
	d.modMu.Lock()
	defer d.modMu.Unlock()
	if p, ok := d.mod[key]; ok && p.etag == etag {
		return p.at
	}
	if len(d.mod) >= maxModTimeKeys {
		clear(d.mod) // bounded; the worst case is a Last-Modified that moves forward
	}
	now := d.now().UTC().Truncate(time.Second)
	d.mod[key] = modStamp{etag: etag, at: now}
	return now
}

type modStamp struct {
	etag string
	at   time.Time
}

// etagMatches implements If-None-Match for a strong or weak validator list or "*".
func etagMatches(header, etag string) bool {
	if len(header) > maxINMHeader {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == "*" || part == etag {
			return true
		}
	}
	return false
}

func notModified(r *http.Request, m modelResult) bool {
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		return etagMatches(inm, m.etag)
	}
	if ims := r.Header.Get("If-Modified-Since"); ims != "" {
		if t, err := http.ParseTime(ims); err == nil && !m.modified.After(t) {
			return true
		}
	}
	return false
}

func writeModel(w http.ResponseWriter, r *http.Request, m modelResult) {
	h := w.Header()
	h.Set("ETag", m.etag)
	h.Set("Last-Modified", m.modified.UTC().Format(http.TimeFormat))
	if notModified(r, m) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(m.body)
}

// writeJSONError answers a failed view model with a closed, fixed body.
func writeJSONError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if errors.Is(err, ErrNotFound) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"session not found"}`))
		return
	}
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"error":"data source unavailable"}`))
}

// archivedCacheKey separates the cached models of a request that asked for archived sessions from
// the others: one model must never answer both (D17 Q7: hidden by default).
func archivedCacheKey(ctx context.Context) string {
	if ArchivedShown(ctx) {
		return "\x00archived"
	}
	return ""
}

func (d *dash) stateListHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "state\x00list"+archivedCacheKey(r.Context()), d.buildList)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}

func (d *dash) stateDetailHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, statePrefix), "/")
		if len(parts) == 4 && parts[2] == transcriptSegment && parts[3] == trTailSegment && knownHarness[parts[0]] && idPattern.MatchString(parts[1]) {
			d.transcriptTail(w, r, parts[0], parts[1]) // ADR-041 T5
			return
		}
		if len(parts) != 2 || !knownHarness[parts[0]] || !idPattern.MatchString(parts[1]) {
			writeJSONError(w, ErrNotFound)
			return
		}
		harness, id := parts[0], parts[1]
		m, err := d.model(r.Context(), "state\x00detail\x00"+harness+"\x00"+id+archivedCacheKey(r.Context()), func(c context.Context) ([]byte, error) {
			return d.buildDetail(c, harness, id)
		})
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}

func (d *dash) auditJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "audit", d.buildAudit)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}

// maxStopRunes caps the stop text of an execution row (D93 item 1: a reason and at most eight processes).
const maxStopRunes = 400
