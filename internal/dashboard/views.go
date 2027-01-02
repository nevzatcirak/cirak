package dashboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Rendering bounds (ADR-023 section 3).
const (
	maxListRows        = 200
	maxDetailRows      = 100
	maxTitleRunes      = 120
	maxModelRunes      = 128 // the model and agent of an execution (the send_prompt schema caps are 128 and 64)
	maxAgentRunes      = 64
	maxRootRunes       = 256
	maxTranscriptRunes = 280
	maxBodyBytes       = 2 << 20
	unavailableText    = "data source unavailable"
	notFoundText       = "session not found"
	harnessOpenCode    = "opencode"
	harnessClaudeCode  = "claudecode"
)

// idPattern is the conservative shape of a session ID in a path (it starts
// with an alphanumeric, so "." and ".." are refused). It is a
// request-side filter only: nothing built from it ever touches the filesystem
// or a native query (T4).
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

var knownHarness = map[string]bool{harnessOpenCode: true, harnessClaudeCode: true}

// Session state is one of idle|running|waiting_for_permission|unknown;
// "completed" is an execution state and never a session state (section 5.1).
var sessionStates = map[string]bool{"idle": true, "running": true, "waiting_for_permission": true, "waiting_for_input": true, "active": true, "unknown": true}

var executionStates = map[string]bool{"submitting": true, "running": true, "waiting_for_permission": true,
	"completed": true, "failed": true, "interrupted": true, "unknown": true}

func normSessionState(s string) string {
	if sessionStates[s] {
		return s
	}
	return "unknown"
}

func normExecutionState(s string) string {
	if executionStates[s] {
		return s
	}
	return "unknown"
}

// truncRunes cuts s to at most n runes on a rune boundary, marking the cut.
func truncRunes(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04:05Z")
}

func fmtTimePtr(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return fmtTime(*t)
}

// sessionHref is the detail link, built from escaped path segments, and only
// for an identifier the detail route would accept. Anything else is shown
// without a link.
func sessionHref(harness, id string) string {
	if !knownHarness[harness] || !idPattern.MatchString(id) {
		return ""
	}
	return "/session/" + url.PathEscape(harness) + "/" + url.PathEscape(id)
}

// rowHref is the detail link; an archived session's link keeps the filter, or its detail page
// would be a 404 (D17 Q7).
func rowHref(s Session) string {
	h := sessionHref(s.Harness, s.ID)
	if h != "" && s.Archived {
		h += "?archived=1"
	}
	return h
}

type guardRow struct {
	Held  bool
	State string
}

type sessionRow struct {
	Harness, HarnessClass string
	HarnessName           string // the badge text: OpenCode, Claude Code, Other
	ID, Title, Root       string
	PathShort             string // the shortened path of the Repository and path column (A1.4 item 1)
	RootLabel             string // the group label (the root relative to the lifecycle root, else the short path; disambiguated)
	LifecycleRoot         string // the ADR-022 lifecycle root label ("" when none)
	RightsLabel           string // the workspace session's rights as a sentence ("" for any other session): the detail page only
	Archived              bool
	State                 string // the closed session state word (also the title of the chip and the JSON)
	StateLabel            string // the sentence-case label of the chip
	StateTone             string
	StateClass            string // the class attribute of the chip
	Guard                 guardRow
	GuardText             string
	Current               string
	LastActivity          string // the absolute time ("-" when unknown)
	LastISO               string // the datetime attribute ("" when unknown)
	LastRel               string // set for the HTML only: the JSON must not change every second (its ETag)
	Href                  string
	// Live is the liveness cell of the current execution (A2.8); the list shows its badges only.
	Live livenessCell
	// Liveness and UnavailableSince are the raw optional fields of the current execution for the JSON twin.
	Liveness         *Liveness
	UnavailableSince *time.Time
	// The question of a waiting_for_input session (D70): the redacted, capped text, its time (JSON and HTML) and the relative text (HTML only: it depends on the clock).
	WaitingQuestion, WaitingAt, WaitingISO, WaitingRel string
	// D78: an agent workspace row (console.agent_workspaces): the redacted label and project of the workspace whose path is exactly this row's root, the
	// harness hint, and the VS Code link of the workspace (the Sessions page's Agents table).
	IsAgent                                bool
	AgentLabel, AgentProject, AgentHarness string
	AgentCodeHref                          string
	// ADR-023 A2 S5: the figures of the header chips, the list line and the JSON twin. Each is the dash when the harness declares nothing.
	// Branch and Head are the raw (capped) values; BranchText is rebuilt from the redacted values by redactRow.
	Branch, Head                     string
	TokensText, CostText, BranchText string
}

func harnessLabel(h string) (label, class string) {
	if knownHarness[h] {
		return h, "harness-" + h
	}
	return "other", "harness-other"
}

func toRow(s Session) sessionRow {
	label, class := harnessLabel(s.Harness)
	g := guardRow{Held: s.Guard.Held}
	if s.Guard.Held {
		g.State = normExecutionState(s.Guard.State)
	}
	state := normSessionState(s.State)
	c := stateChip(state)
	root := truncRunes(s.Root, maxRootRunes)
	return sessionRow{
		Harness: label, HarnessClass: class, HarnessName: harnessName(label),
		ID: truncRunes(s.ID, 128), Title: sessionTitle(s.Title, s.Root, s.ID), Root: root, PathShort: shortPath(root),
		LifecycleRoot: truncRunes(s.LifecycleRoot, maxRootRunes), Archived: s.Archived, RightsLabel: rightsLabel(s.Rights),
		State: state, StateLabel: c.Label, StateTone: c.Tone, StateClass: chipClass(c.Tone), Guard: g, GuardText: guardText(g),
		Current:      truncRunes(s.CurrentExecution, 128),
		LastActivity: fmtTime(s.LastActivity), LastISO: isoTime(s.LastActivity),
		Href: rowHref(s), Live: cellForLiveness(s.Liveness, s.UnavailableSince),
		Liveness: s.Liveness, UnavailableSince: s.UnavailableSince,
		WaitingQuestion: waitingQuestion(state, s.WaitingQuestion), WaitingAt: waitingAt(state, s.WaitingSince), WaitingISO: waitingISO(state, s.WaitingSince),
		Branch: truncRunes(s.Branch, maxBranchRunes), Head: truncRunes(s.Head, maxHeadRunes),
		TokensText: tokensText(s.Usage), CostText: costText(s.Usage), BranchText: branchText(truncRunes(s.Branch, maxBranchRunes), truncRunes(s.Head, maxHeadRunes)),
	}
}

// maxBranchRunes and maxHeadRunes bound the branch name and the HEAD revision the page keeps (a full SHA-256 is 64 characters).
const (
	maxBranchRunes = 80
	maxHeadRunes   = 64
)

// maxWaitingRunes caps the question shown on a page: the source caps it too, and this is the bound the page itself keeps.
const maxWaitingRunes = 1500

// waitingQuestion, waitingAt and waitingISO fill the question block only for the state waiting_for_input: stale text on any other state is never believed.
func waitingQuestion(state, q string) string {
	if state != "waiting_for_input" {
		return ""
	}
	return truncRunes(q, maxWaitingRunes)
}

func waitingAt(state string, t time.Time) string {
	if state != "waiting_for_input" || t.IsZero() {
		return ""
	}
	return fmtTime(t)
}

func waitingISO(state string, t time.Time) string {
	if state != "waiting_for_input" || t.IsZero() {
		return ""
	}
	return isoTime(t)
}

type execRow struct {
	ID, State, Started, Updated, Ended string
	Current                            bool
	// The timeline row (A1.4 item 2): the state chip, the start as a datetime, the liveness cell, and, for the
	// current execution only, the liveness report and the pending-permission row. Duration and StartedRel depend on
	// the clock, so they are set for the HTML only and never reach the JSON (its ETag).
	StateLabel, StateClass string
	StartedISO             string
	StartedRel, Duration   string
	startedAt              time.Time // the clock-dependent fields below are derived from these (clockRows)
	endedAt                *time.Time
	Live                   livenessCell
	Report                 *reportView
	Perm                   *permView
	Liveness               *Liveness
	UnavailableSince       *time.Time
	// ADR-023 A2 S2: Anchor is the id of the table row and the target of the chart's bar link; Model and Agent are the execution's
	// per-prompt selection after the redactor and the caps; updatedAt ends a terminal bar that has no Ended.
	Anchor, Model, Agent string
	// TokensText and CostText are the execution's declared usage (ADR-023 A2 S5), empty (not the dash) when the harness declares none for it.
	TokensText, CostText string
	updatedAt            time.Time
	// StopText is why the Bridge stopped the run (D93 item 1), after the redactor and its cap; "" when it did not.
	StopText string `json:"-"`
	// TroubleText is the run's plain sentence when the person must act (OOM-SENTENCE), after the redactor and its cap; "" otherwise.
	TroubleText string `json:"-"`
}

// stateBlock is an empty, error or not-connected state of a data region (A1.4 item 7): a heading, a sentence
// and the one action that fills it.
type stateBlock struct {
	Class, Heading, Text, LinkHref, LinkText string
}

// filterNote is the line of a filtered Sessions page: what is filtered and the one link that clears it.
type filterNote struct {
	Text      string
	ClearHref string
}

type page struct {
	// Lang is the language of the page (LANG-1), copied from the top bar by decorate.
	Lang i18n.Lang
	// FilterNote is set on the Sessions page when the request carries a repository or state filter (rc.6 hotfix).
	FilterNote *filterNote
	Title      string
	Active     string // the current destination of the top bar: sessions or audit
	Truncate   string
	Rows       []sessionRow
	// Groups are the rows of the sessions list grouped by repository (ADR-023 A2 S3); the list script groups the JSON model the same way.
	SessionGroups []sessionGroup
	// AgentRows are the rows of the configured agent workspaces (D78), shown in their own table above the repository groups; they are not in SessionGroups.
	AgentRows []sessionRow
	// The sessions screen (A1.4 item 1).
	ListPage                            bool
	State                               *stateBlock
	CountText                           string
	StatusISO, StatusAbs, StatusRel     string
	ToggleHref, ToggleText, RefreshHref string
	// Detail view
	Detail     *sessionRow
	Executions []execRow
	// ClaudeTranscript is the compact, redacted transcript of a Claude session's history (the read_session_history
	// source), newest last, for the detail page; empty for a non-Claude session or an unreadable history.
	ClaudeTranscript []transcriptLine
	// HolderLabel is the D74 single-writer verdict of a Claude session (ClaudeHolderSource), "" without the capability.
	HolderLabel string
	// Chart is the visual execution timeline of the session page (nil when no execution has a start time); HeadModel and HeadAgent are the
	// model and agent of the newest execution that has them, for the header chips.
	Chart                *tlChart
	HeadModel, HeadAgent string

	Diff     *diffSection
	BackHref string
	// The session timeline and its per-item expand page (ADR-031 slice S4).
	Timeline     *tlView
	TimelineItem *tlExpand
	// Transcript is the ADR-041 transcript page (T1).
	Transcript *trView
	// TranscriptPart is the ADR-041 T3 per-item input or output page.
	TranscriptPart *trPartView
	TimelineHref   string // the detail page's link to the timeline
	// TranscriptHref is the detail page's link to the ADR-041 transcript page; set only when the Source can serve it.
	TranscriptHref string
	// The deep link and the terminal commands of the session page (ADR-031 S5).
	CodeHref string
	Terminal []termLine
	// Polling: the client script polls the JSON model of this view (data-poll). Sig is the signature of the
	// timeline (see execSignature): when the polled model's signature differs, the page is reloaded.
	Poll, PollHarness, PollID, Sig string
	// Audit feed
	AuditPage  bool
	AuditOn    bool
	AuditMsg   string
	Audit      []auditRow
	AuditPager auditPager
	// The top bar of every page (A1.3): the instance label and, in remote mode, the token-expiry badge.
	TopLabel string
	// Operator is the gate's X-Cirak-Operator display value (ADR-031 section 3): empty on a
	// loopback request, escaped by the template.
	Operator string
	// Initials (HOME-ACCOUNT) are the letters in the square beside the name at the top right: up to two, of the operator's name.
	Initials string
	// Waits is the number of what waits for the person's yes, drawn on Home's icon in the bar of a phone (PHONE-BAR, D236).
	Waits      int
	waitsExact bool // Waits is Home's own figure (it read the sessions for its page), not the cached one
	TopBadge   *topBadge
	// DiskBadge: see topBar.DiskBadge (START-SPACE).
	DiskBadge *topBadge
	// Profiles: the profile store is configured, so the menu has the Profiles item (task #1646).
	Profiles bool
	// Workspaces: the workspace pages exist, so the menu has the Workspaces item (ADR-038 A6 TF1b).
	Workspaces bool
	// Projects: the project pages exist, so the menu has the Projects item (LIMITS-FORM).
	Projects bool
	Signin   bool      // the menu has a Sign-in item (LOGIN-L2b-page)
	Side     *sideMenu // the menu of the settings frame (task #2845); nil on the pages that do not stand in it
	// The executions, catalog and health screens (A1.4 items 3, 4 and 6).
	ExecPage    bool
	ExecRows    []execListRow
	CatalogPage bool
	Groups      []catalogGroup
	HealthPage  bool
	HealthRows  []healthRow
	// The Overview (ADR-023 A2 S4): the hero, the stacked state bar, the fleet timeline and the repositories table.
	OverviewPage bool
	Overview     overviewView
	Home         homeView // CONSOLE-S4: what waits for a yes, who works now, what finished today
}

// renderPage executes the template into a buffer and never serves a partial page. The
// 2 MiB bound applies to the escaped body: html/template can expand a capped diff
// (a '<' becomes four bytes), so a page over the bound is not an error (review #243
// P3-2). It is degraded with a written notice instead: the patches that would not fit
// are hidden, in order from the last file, and the page says so. Only a page that is
// still over the bound without any patch is refused.
func renderPage(w http.ResponseWriter, status int, p page) {
	var buf bytes.Buffer
	if pageTemplate.Execute(&buf, p) != nil {
		http.Error(w, "page unavailable", http.StatusInternalServerError)
		return
	}
	if buf.Len() > maxBodyBytes {
		for _, budget := range []int{maxBodyBytes - pageChromeBytes, 0} {
			fitPatches(&p, budget)
			buf.Reset()
			if pageTemplate.Execute(&buf, p) != nil {
				http.Error(w, "page unavailable", http.StatusInternalServerError)
				return
			}
			if buf.Len() <= maxBodyBytes {
				break
			}
		}
		if buf.Len() > maxBodyBytes {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	// The template source carries trailing newlines (the {{define}} sub-templates after </html>), which would put
	// blank lines at the end of every page and trip git diff --check on the goldens. Trim them: every page ends
	// exactly at </html>.
	_, _ = w.Write(bytes.TrimRight(buf.Bytes(), " \t\r\n"))
}

// pageChromeBytes is the headroom kept for everything that is not patch text.
const pageChromeBytes = 256 << 10

// lineMarkupBytes bounds the markup one diff line adds around its text: <span class="ln hunk"></span> and a margin.
const lineMarkupBytes = 40

const patchHiddenNote = "patch not shown: the escaped page would exceed the 2 MiB page bound"

// fitPatches hides every shown patch that does not fit in budget bytes (measured
// escaped), keeping the earlier files, and marks each hidden patch.
func fitPatches(p *page, budget int) {
	if p.Diff == nil {
		return
	}
	used := 0
	for _, v := range []*diffView{p.Diff.Working, p.Diff.Single} {
		if v == nil {
			continue
		}
		for i := range v.Files {
			f := &v.Files[i]
			if !f.ShowPatch {
				continue
			}
			// the escaped text, a margin for escapes the string form leaves out, and the span markup of every line
			size := len(template.HTMLEscapeString(f.Patch)) + len(f.Patch)/16 + len(f.Lines)*lineMarkupBytes
			if used+size > budget {
				f.ShowPatch, f.Patch, f.Lines = false, "", nil
				if f.Note != "" {
					f.Note += "; "
				}
				f.Note += patchHiddenNote
				continue
			}
			used += size
		}
	}
}

// dash carries what the handlers share: the read-only Source, the redactor and
// the diff cache. It holds no state of a session and writes nothing.
type dash struct {
	src           Source
	audit         AuditSource // read-only; nil when the audit feed is not enabled
	red           *Redactor
	cache         *diffCache
	models        *flightCache[modelResult]
	now           func() time.Time
	modMu         sync.Mutex
	mod           map[string]modStamp
	label         string // the instance label of the top bar
	codeToStarter bool   // the profile page may draw a device code for its starter (the socket listener only)
	hc            healthCache
	waits         waitsCache
	// codeLink builds the deep link of a session's root (Options.CodeLink); nil when the feature is not configured.
	codeLink func(admittedRoots []string, root string) (string, bool)
	// wsCodeLink is Options.WorkspaceCodeLink (CONSOLE-S3b).
	wsCodeLink func(id string) (string, bool)
	// dataNotice is Options.DataNotice (task #1090).
	dataNotice func() []DataNotice
	// sessionLink is Options.SessionLink (ADR-037 S1).
	sessionLink func(admittedRoots []string, root, harness, id string) (string, bool)
	// agents are the configured agent workspaces by exact path (Options.AgentWorkspaces, D78); nil without the key.
	agents map[string]AgentWorkspace
	// extensions is the worker extension page's reader (nil: not enabled).
	extensions ExtensionsSource
	// profiles is the harness profile pages' reader (nil: not enabled).
	profiles ProfilesSource
	// workspaces is the workspace pages' reader (nil: no docker provider, the routes are 404).
	workspaces WorkspacesSource
	// projects is the project pages' reader (nil: the routes are 404).
	projects ProjectPagesSource
	// live and liveMachine (LIVE-1, #3001) are the steps of the agents and the name of the machine they work on; nil and "" give agents with no steps and no machine.
	live        LiveSource
	liveOC      SessionLiveSource // OPENCODE-LIVE (#3089): the steps of OpenCode sessions, nil for none
	liveMachine string
	history     HistorySource // CONSOLE-S5: nil when the History is not kept
	signin      LoginPageSource
	logins      LoginsSource // LOGIN-ENDED (#2951): the logins that ended, for Home; nil says none
	// settingsList is the read-only list of the free settings (SETTINGS-S4; nil: the route is 404).
	settingsList SettingsListSource
	machines     MachinesSource
	archives     ArchivesSource // ARCHIVE-DOWNLOAD: nil when not wired
	// workerAdd is the add-worker page's reader (nil: not enabled).
	workerAdd WorkerAddSource
	// settingsChangeOn says the settings socket is open (SETTINGS-S5); nil: it is not.
	settingsChangeOn func() bool
}

func newDash(src Source, opts Options) *dash {
	red := opts.Redactor
	if red == nil {
		red = DefaultRedactor()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &dash{src: src, audit: opts.Audit, red: red, cache: newDiffCache(opts.Now), now: now, mod: map[string]modStamp{}, label: opts.Label, codeToStarter: opts.CodeToStarter,
		models: newFlightCache[modelResult](opts.Now, modelTTL, modelMax), live: opts.Live, liveOC: opts.LiveOpenCode, liveMachine: opts.LiveMachine, codeLink: opts.CodeLink, wsCodeLink: opts.WorkspaceCodeLink, sessionLink: opts.SessionLink, archives: opts.Archives, dataNotice: opts.DataNotice, agents: agentIndex(opts.AgentWorkspaces), extensions: opts.Extensions, workerAdd: opts.WorkerAdd, workspaces: opts.Workspaces, projects: opts.Projects, history: opts.History, signin: opts.Signin, settingsList: opts.SettingsList, logins: opts.Logins, settingsChangeOn: opts.SettingsChangeOn, machines: opts.Machines, profiles: opts.Profiles}
}

// Scripts returns the script files of this page, in load order (ADR-023 A1.6, D34): the core on every page, then
// only the script of the page kind. The sessions page polls and filters; the session page polls; the audit page
// filters its rows (only when there is a filter and rows to filter). The executions, catalog, health and turn pages
// need the core alone. theme.js is not in this list: it is blocking in the head of every page (the template).
func (p page) Scripts() []string {
	out := []string{"/" + scriptCore}
	switch {
	case p.ListPage:
		out = append(out, "/"+scriptList)
	case p.Poll == "detail":
		out = append(out, "/"+scriptDetail)
	case p.AuditPage && p.AuditOn && len(p.Audit) > 0:
		out = append(out, "/"+scriptAudit)
	case p.Transcript != nil && p.Transcript.Follow: // ADR-041 T5: the unfiltered transcript page only
		out = append(out, "/"+scriptTranscript)
	}
	if p.OverviewPage && p.Home.LiveOn() { // LIVE-2: the live map
		out = append(out, "/"+scriptLive)
	}
	if p.OverviewPage && p.Home.HasMerge() { // MRG-2: the buttons of a request to merge
		out = append(out, "/"+scriptMerge)
	}
	if p.OverviewPage && p.Home.HasCleanup() { // CLEAN-UP-REQUEST: the buttons of a request to clean up
		out = append(out, "/"+scriptCleanup)
	}
	if p.OverviewPage && (len(p.Home.Finished)+len(p.Home.Last)+len(p.Home.Rows) > 0 || p.Home.V6.HasTimes) { // CONSOLE-S4 + V6-1: the times of Home in the reader's own zone
		out = append(out, "/"+scriptTime)
	}
	return out
}

// unavailablePage answers a data source that failed: HTTP 503 with Retry-After,
// for the list and the detail alike (review #223 P3-1: one semantics). The page
// states it; the error text is never shown. The top bar stays as on every page: the label is process
// configuration and the token badge is memory only (#576 P3-4).
func (d *dash) unavailablePage(ctx context.Context, w http.ResponseWriter, p page) {
	d.decorate(ctx, &p)
	w.Header().Set("Retry-After", "5")
	renderPage(w, http.StatusServiceUnavailable, p)
}

// sessionsHandler serves the grouped session list at /sessions (ADR-023 A2 S3, D50). / is the Overview of S4.
func (d *dash) sessionsHandler() http.Handler { return d.listHandler("/sessions", "sessions") }

func (d *dash) listHandler(base, active string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestBound)
		defer cancel()
		now := d.now().UTC()
		p := page{Title: "Sessions - Cirak", Active: active, ListPage: true, Poll: "list"}
		flt := parseSessionFilter(r.URL.Query())
		archived := ArchivedShown(ctx)
		here := base
		if flt.active() {
			here = sessionsHref(flt.repo, flt.state, false)
		}
		p.RefreshHref, p.ToggleHref, p.ToggleText = here, sessionsHrefArchived(flt, true), "Show archived"
		if archived {
			p.RefreshHref, p.ToggleHref, p.ToggleText = sessionsHrefArchived(flt, true), here, "Hide archived"
		}
		if _, none := d.src.(NullSource); none {
			p.State = &stateBlock{Class: "state", Heading: langFrom(ctx).T("health.nosource.h"), Text: langFrom(ctx).T("health.nosource")}
			d.render(ctx, w, http.StatusOK, p)
			return
		}
		rows, err := d.src.Sessions(ctx)
		if err != nil {
			p.State = &stateBlock{Class: "state state--error", Heading: "Data source unavailable",
				Text: "The Bridge could not read its sessions just now. Nothing was changed. Try again in a few seconds.", LinkHref: p.RefreshHref, LinkText: "Try again"}
			d.unavailablePage(ctx, w, p)
			return
		}
		p.Rows, p.Truncate = d.listRows(rows)
		total := len(p.Rows)
		if flt.active() {
			p.Rows, p.FilterNote = flt.apply(p.Rows, sessionsHref("", "", archived))
			// The live poll rebuilds the list from the unfiltered JSON model, which would drop a filter the script cannot see (a repository
			// key or the stalled state): a filtered page is a snapshot, and Refresh reloads it with its filter.
			p.Poll = ""
		}
		p.CountText = sessionsCountText(len(p.Rows))
		if flt.active() {
			p.CountText = fmt.Sprintf("%d of %d sessions", len(p.Rows), total)
		}
		p.StatusISO, p.StatusAbs, p.StatusRel = isoTime(now), fmtTime(now), relTime(now, now)
		for i := range p.Rows {
			p.Rows[i].LastRel = relTimeISO(now, p.Rows[i].LastISO)
		}
		var groupable []sessionRow
		groupable, p.AgentRows = splitAgentRows(p.Rows)
		agentCodeHrefs(p.AgentRows, d.codeLink)
		p.SessionGroups = groupRows(groupable)
		switch {
		case len(p.Rows) == 0 && flt.active():
			p.State = &stateBlock{Class: "state", Heading: "No matching sessions", Text: "No session this Bridge lists matches this filter.",
				LinkHref: sessionsHref("", "", archived), LinkText: "Clear filter"}
		case len(p.Rows) == 0:
			p.State = &stateBlock{Class: "state", Heading: "No sessions", Text: "This Bridge lists no session you may see. Archived sessions are hidden unless you ask for them.",
				LinkHref: p.ToggleHref, LinkText: p.ToggleText}
		}
		d.render(ctx, w, http.StatusOK, p)
	})
}

// diffSection is the "Changes" part of a detail or turn page.
type diffSection struct {
	Working   *diffView
	Single    *diffView
	Turns     []turnRow
	TurnsNote string
}

type turnRow struct {
	ID, Time, Label, Href string
}

var labelClass = map[string]string{LabelChanges: "changes", LabelComputedEmpty: "computed-empty", LabelNotComputed: "not-computed", LabelUnavailable: "unavailable"}

func finishView(v diffView) *diffView {
	v.LabelClass = labelClass[v.Label]
	return &v
}

const workingScope = "working tree (not per turn)"

// workingView reads the default diff (native /vcs/diff, D17 Q2 and Q9) through the
// cache. An empty answer is NOT "no changes": OpenCode returns [] for a non-git
// project and for the default branch too (ADR-023 section 1.2).
func (d *dash) workingView(ctx context.Context, harness, id string) *diffView {
	res, err := d.cache.get(ctx, "wt\x00"+harness+"\x00"+id, func(c context.Context) (DiffResult, error) {
		return d.src.WorkingTreeDiff(c, harness, id)
	})
	switch {
	case err != nil:
		return finishView(unavailableView(workingScope, err))
	case len(res.Files) == 0:
		return finishView(diffView{Label: LabelComputedEmpty, Scope: workingScope,
			Reason: "an empty answer is also what OpenCode returns for a non-git project or the default branch"})
	}
	return finishView(buildDiffView(LabelChanges, workingScope, res, d.red))
}

func turnLabel(s TurnState) string {
	switch s {
	case TurnComputedEmpty:
		return LabelComputedEmpty
	case TurnChanges:
		return LabelChanges
	}
	return LabelNotComputed // an unknown state is never "no changes"
}

func (d *dash) detailSection(ctx context.Context, harness, id string) *diffSection {
	if harness == harnessClaudeCode {
		// The working tree is read with a bounded git diff; a Claude turn has no per-message diff (the history record keeps
		// no diff), so the turn list is a note, not a list of empty rows.
		return &diffSection{Working: d.workingView(ctx, harness, id), TurnsNote: "turn diffs unavailable (the Claude history record has no per-message diff)"}
	}
	sec := &diffSection{}
	var wg sync.WaitGroup
	var turns []Turn
	var terr error
	wg.Add(2)
	go func() { defer wg.Done(); sec.Working = d.workingView(ctx, harness, id) }()
	go func() { defer wg.Done(); turns, terr = d.src.SessionTurns(ctx, harness, id) }()
	wg.Wait()
	if terr != nil {
		sec.TurnsNote = "turn list unavailable (" + unavailableReason(terr) + ")"
		return sec
	}
	if len(turns) > maxTurnsShown {
		sec.TurnsNote = fmt.Sprintf("Showing the last %d of %d turns.", maxTurnsShown, len(turns))
		turns = turns[len(turns)-maxTurnsShown:]
	}
	for _, t := range turns {
		row := turnRow{ID: truncRunes(t.MessageID, 128), Time: fmtTime(t.Created), Label: turnLabel(t.State)}
		if t.State == TurnChanges && idPattern.MatchString(t.MessageID) {
			row.Href = sessionHref(harness, id) + "/turn/" + url.PathEscape(t.MessageID)
		}
		sec.Turns = append(sec.Turns, row)
	}
	return sec
}

// detailHandler serves GET /session/<harness>/<id> and the per-turn diff
// GET /session/<harness>/<id>/turn/<messageID>. Every identifier is validated
// before the Source is asked; an invalid or unknown one is 404 with a fixed text
// that never echoes the request.
func (d *dash) detailHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, sessionPrefix), "/")
		turn := len(parts) == 4 && parts[2] == "turn"
		// ADR-031 S4: /timeline and /timeline/item/<message id>[:<part id>] under a session
		tlPage := len(parts) == 3 && parts[2] == timelineSegment
		tlItem := len(parts) == 5 && parts[2] == timelineSegment && parts[3] == "item" && validItemID(parts[4])
		trPage := len(parts) == 3 && parts[2] == transcriptSegment // ADR-041 T1
		// ADR-041 T3: /transcript/output/<execution_id>:<seq>/{input|output} under a session (the item and the word are checked by the page)
		trPart := len(parts) == 6 && parts[2] == transcriptSegment && parts[3] == "output"
		details := len(parts) == 3 && parts[2] == detailsSegment // task #1455: the old session page, reachable as a link
		if (len(parts) != 2 && !turn && !tlPage && !tlItem && !trPage && !trPart && !details) || !knownHarness[parts[0]] || !idPattern.MatchString(parts[1]) || (turn && !idPattern.MatchString(parts[3])) {
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		}
		harness, id := parts[0], parts[1]
		if len(parts) == 2 && harness == harnessOpenCode && !ArchivedShown(r.Context()) { // ONE-AGENT-2 (#3257): an OpenCode agent has the agent's page; the old session page is its Technical details
			d.openCodeAgentPage(w, r, id)
			return
		}
		// task #1455: the transcript is a Claude session's main view, so the session URL renders it; the details page keeps the old content, for every harness
		if len(parts) == 2 && harness == harnessClaudeCode {
			if _, ok := d.src.(TranscriptModelSource); ok {
				d.transcriptPage(w, r, harness, id, true)
				return
			}
		}
		switch {
		case trPage:
			d.transcriptPage(w, r, harness, id, false)
			return
		case tlPage:
			d.timelinePage(w, r, harness, id)
			return
		case tlItem:
			d.itemPage(w, r, harness, id, parts[4])
			return
		case trPart:
			d.transcriptPartPage(w, r, harness, id, parts[4], parts[5])
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestBound)
		defer cancel()
		det, err := d.src.SessionDetail(ctx, harness, id)
		switch {
		case errors.Is(err, ErrNotFound):
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		case err != nil:
			// Same semantics as the list (#223 P3-1, #243 P3-1): 503 with Retry-After.
			w.Header().Set("Retry-After", "5")
			http.Error(w, unavailableText, http.StatusServiceUnavailable)
			return
		case det.Harness != harness || det.ID != id:
			// Never render a session other than the one requested.
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		}
		row := toRow(det.Session)
		redactRow(d.red, &row)
		row.LastRel = relTimeISO(d.now().UTC(), row.LastISO)
		row.WaitingRel = relTimeISO(d.now().UTC(), row.WaitingISO)
		p := page{Title: "Session " + truncRunes(det.ID, 128) + " - Cirak", Active: "sessions", Detail: &row}
		if !turn {
			p.TimelineHref = timelineHref(harness, id)
			if _, ok := d.src.(TranscriptModelSource); ok && harness == harnessClaudeCode {
				p.TranscriptHref = transcriptHref(harness, id)
			}
		}
		if turn {
			d.turnPage(ctx, w, p, harness, id, parts[3])
			return
		}
		p.Executions, p.Truncate = execRows(det.Executions, d.red)
		p.ClaudeTranscript = transcriptRows(d.claudeTranscript(ctx, harness, id), d.red)
		if v, ok := d.claudeHolder(ctx, harness, id); ok {
			p.HolderLabel = v.Label()
		}
		p.Sig = execSignature(p.Executions)
		clockRows(p.Executions, d.now().UTC())
		p.Chart = buildChart(p.Executions, d.now().UTC())
		p.HeadModel, p.HeadAgent = headModelAgent(p.Executions)
		p.Poll, p.PollHarness, p.PollID = "detail", harness, id
		p.Diff = d.detailSection(ctx, harness, id)
		d.sessionExtras(ctx, harness, id, &p)
		d.render(ctx, w, http.StatusOK, p)
	})
}

// turnPage renders the diff of one user turn, on demand. The presence state of
// info.summary.diffs decides first: "not computed" and "computed, no changes" make
// no native diff call, and "not computed" is never shown as "no changes".
func (d *dash) turnPage(ctx context.Context, w http.ResponseWriter, p page, harness, id, messageID string) {
	p.BackHref = sessionHref(harness, id)
	if harness == harnessClaudeCode {
		p.Diff = &diffSection{TurnsNote: "turn diffs unavailable (the Claude history record has no per-message diff)"}
		d.render(ctx, w, http.StatusOK, p)
		return
	}
	scope := "turn " + truncRunes(messageID, 128)
	turns, err := d.src.SessionTurns(ctx, harness, id)
	if errors.Is(err, ErrNotFound) {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	if err != nil {
		p.Diff = &diffSection{Single: finishView(unavailableView(scope, err))}
		d.render(ctx, w, http.StatusOK, p)
		return
	}
	var found *Turn
	for i := range turns {
		if turns[i].MessageID == messageID {
			found = &turns[i]
		}
	}
	if found == nil {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	var v *diffView
	switch found.State {
	case TurnNotComputed:
		v = finishView(diffView{Label: LabelNotComputed, Scope: scope, Reason: "OpenCode has not computed a diff for this turn"})
	case TurnComputedEmpty:
		v = finishView(diffView{Label: LabelComputedEmpty, Scope: scope})
	case TurnChanges:
		res, derr := d.cache.get(ctx, "turn\x00"+harness+"\x00"+id+"\x00"+messageID, func(c context.Context) (DiffResult, error) {
			return d.src.TurnDiff(c, harness, id, messageID)
		})
		switch {
		case errors.Is(derr, ErrNotFound):
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		case derr != nil:
			v = finishView(unavailableView(scope, derr))
		case len(res.Files) == 0:
			v = finishView(unavailableView(scope, errors.New("empty answer for a computed diff")))
			v.Reason = "empty answer for a diff OpenCode reported as computed"
		default:
			v = finishView(buildDiffView(LabelChanges, scope, res, d.red))
		}
	default:
		v = finishView(diffView{Label: LabelNotComputed, Scope: scope, Reason: "unknown state"})
	}
	p.Diff = &diffSection{Single: v}
	d.render(ctx, w, http.StatusOK, p)
}

// displayText is a received text as the page may show it: bounded first (so the redactor never reads an unbounded input), redacted, then cut
// to n runes on a rune boundary with a marker. A nil redactor leaves the text as received (callers always pass the page's).
func displayText(red *Redactor, s string, n int) string {
	if s == "" {
		return ""
	}
	s = truncRunes(s, 4*n)
	if red != nil {
		s, _ = red.Redact(s)
	}
	return truncRunes(s, n)
}

// redactRow passes the free-text fields of a session row through the page's redactor (ADR-023 A2 section 7: a session title or a path that
// reaches the new header, the chart text or the JSON twin goes through the existing redactor and caps). The short path is derived again from
// the redacted root.
func redactRow(red *Redactor, r *sessionRow) {
	r.Title = displayText(red, r.Title, titleRunes) // sessionTitle left 4*titleRunes: cut at 4n, redact, cut at n
	r.Root = displayText(red, r.Root, maxRootRunes)
	r.PathShort = shortPath(r.Root)
	r.LifecycleRoot = displayText(red, r.LifecycleRoot, maxRootRunes)
	r.WaitingQuestion = displayText(red, r.WaitingQuestion, maxWaitingRunes)
	r.Branch = displayText(red, r.Branch, maxBranchRunes)
	r.Head = displayText(red, r.Head, maxHeadRunes)
	r.BranchText = branchText(r.Branch, r.Head)
}

// transcriptLine is one rendered line of the Claude transcript on the detail page: a role word ("user" or "assistant")
// and the redacted, capped text with its record time (HTML only, so the relative text is fine).
type transcriptLine struct {
	Role  string
	Text  string
	HTML  rendered // Text as the closed Markdown subset (markdown.go)
	At    string
	AtISO string
}

// transcriptRows redacts and caps each line of the Claude transcript for the detail page, newest last. Each text is bounded
// first (so the redactor never reads an unbounded input), redacted, then cut to maxTranscriptRunes; an empty text after the cut
// is dropped.
func transcriptRows(lines []TranscriptLine, red *Redactor) []transcriptLine {
	out := make([]transcriptLine, 0, len(lines))
	for _, l := range lines {
		text := displayText(red, l.Text, maxTranscriptRunes)
		if text == "" {
			continue
		}
		out = append(out, transcriptLine{Role: l.Role, Text: text, HTML: renderMarkdown(text), At: fmtTime(l.At), AtISO: isoTime(l.At)})
	}
	return out
}

// claudeTranscript asks the Source for the compact Claude transcript, read on the HTML detail route only. A Source without
// the optional capability (or a non-Claude session, or an unreadable history) contributes no transcript section.
func (d *dash) claudeTranscript(ctx context.Context, harness, id string) []TranscriptLine {
	if harness != harnessClaudeCode {
		return nil
	}
	src, ok := d.src.(ClaudeTranscriptSource)
	if !ok {
		return nil
	}
	lines, err := src.ClaudeTranscript(ctx, harness, id)
	if err != nil {
		return nil
	}
	return lines
}

// headModelAgent is the model and agent of the newest execution that has either, for the header chips of the session page.
func headModelAgent(rows []execRow) (model, agent string) {
	var newest time.Time
	picked := false
	for _, r := range rows {
		if r.Model == "" && r.Agent == "" {
			continue
		}
		if !picked || r.startedAt.After(newest) {
			model, agent, newest, picked = r.Model, r.Agent, r.startedAt, true
		}
	}
	return model, agent
}

// rightsLabel is the sentence the detail page shows for a workspace session's rights (WS-WRITE, D119); any other word, the empty one included, shows nothing.
func rightsLabel(w string) string {
	switch w {
	case "read":
		return "Read only: the session reads files and cannot run commands"
	case "work":
		return "Work: the session may write files and run commands in its workspace; the container is the only boundary"
	}
	return ""
}
