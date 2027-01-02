package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ADR-023 Amendment A1, slice S3a: the top bar's instance label and token-expiry badge, /executions, /catalog,
// /health and their JSON twins. Every page is server-rendered and needs no script (the dashboard.js size cap is not
// touched); the Refresh link is the no-JS refresh of A1.7. Everything that comes from a Source is escaped by
// html/template, and the JSON twins carry no clock-dependent text, so their ETags stay stable.

// ---- the top bar (A1.3, A1.8) ---------------------------------------------------------------------------------

// topBadge is the connector-token expiry badge of the top bar: remote mode only, neutral, warn under 60 minutes,
// error once expired (A1.3). The absolute time is in the title.
type topBadge struct {
	Text, Class, Title string
	// Left (CONSOLE-LIVE-28) is the time the token has left in words for Settings: "27 days left", "5 hours left", "52 minutes left", "Expired".
	Left string
	Soon bool
}

// expiryBadge turns the token's expiry into the badge text.
func expiryBadge(now, expires time.Time) topBadge { return expiryBadgeIn(i18n.EN, now, expires) }

// expiryBadgeIn is expiryBadge with the short words ("3 days left") in the language l; the long text and its title stay English until the header is converted.
func expiryBadgeIn(l i18n.Lang, now, expires time.Time) topBadge {
	left := expires.Sub(now)
	// Soon: it expires within a week or already has. On a phone only such a token stays in the top row; the rest waits in the menu.
	b := topBadge{Title: "Connector token expiry " + fmtTime(expires), Soon: left < 7*24*time.Hour}
	switch {
	case left <= 0:
		b.Text, b.Class, b.Left = "Token expired", chipClass("error"), l.T("tok.expired")
	case left < time.Hour:
		m := int((left + time.Minute - 1) / time.Minute)
		b.Text, b.Class, b.Left = "Token expires in "+strconv.Itoa(m)+" min", chipClass("warn"), l.N("tok.minutes", m)
	default:
		b.Text, b.Class = "Token expires in "+tokenLeft(left), chipClass("neutral")
		if left >= 48*time.Hour {
			b.Left = l.N("tok.days", int(left/(24*time.Hour)))
		} else {
			b.Left = l.N("tok.hours", int(left/time.Hour))
		}
	}
	return b
}

// tokenLeft is a remaining lifetime of at least one hour: "5 h 02 min" or "3 d 4 h".
func tokenLeft(d time.Duration) string {
	s := int64(d / time.Second)
	if s >= 86400 {
		return fmt.Sprintf("%d d %d h", s/86400, (s%86400)/3600)
	}
	return fmt.Sprintf("%d h %02d min", s/3600, (s%3600)/60)
}

// healthCache keeps the last Source.Health answer for one second: the top bar asks for it on every page, and
// Health is memory only, so this only keeps the page cost flat under a refresh storm.
type healthCache struct {
	mu  sync.Mutex
	at  time.Time
	h   Health
	err error
	ok  bool
}

func (d *dash) health(ctx context.Context) (Health, error) {
	if _, none := d.src.(NullSource); none {
		return Health{}, nil
	}
	d.hc.mu.Lock()
	defer d.hc.mu.Unlock()
	if d.hc.ok && d.now().Sub(d.hc.at) < modelTTL {
		return d.hc.h, d.hc.err
	}
	d.hc.h, d.hc.err = d.src.Health(ctx)
	d.hc.at, d.hc.ok = d.now(), true
	return d.hc.h, d.hc.err
}

// decorate sets what the top bar shows on every page: the instance label (a plain-text variable) and, in remote
// mode, the token-expiry badge. A Source that cannot answer just leaves the badge out: the page never fails for it.
func (d *dash) decorate(ctx context.Context, p *page) {
	tb := d.topBarFor(ctx, p.Active)
	p.Initials = tb.Initials
	if !p.waitsExact {
		p.Waits = tb.Waits // Home sets its own, exact, count: every other page uses the cached one
	}
	p.TopLabel, p.Operator, p.TopBadge, p.Profiles, p.Workspaces, p.Projects, p.Signin = tb.TopLabel, tb.Operator, tb.TopBadge, tb.Profiles, tb.Workspaces, tb.Projects, tb.Signin
	p.DiskBadge = tb.DiskBadge
	p.Lang = tb.Lang
	switch p.Active { // the audit and the health pages stand in the settings frame
	case "audit":
		p.Side = d.sideFor(ctx, tb.Lang, "/audit")
	case "health":
		p.Side = d.sideFor(ctx, tb.Lang, "/health")
	}
}

// topBar is what the header of every page needs (task #1646): the one header template (siteHeader) reads these names, so the pages that are not the shell's
// (the profile, extension and worker pages) embed it and have the same header, with the same current item and token chip.
type topBar struct {
	Active   string // the current item of the main menu; empty: none
	TopLabel string
	Operator string
	Initials string
	// Waits is how many sessions wait for the person's yes (PHONE-BAR): see waitsCache. Home's own page says its own, exact, figure.
	Waits    int
	TopBadge *topBadge
	// DiskBadge is the chip that says the disk holding the workspaces is too full for agents (START-SPACE, task #2505); nil when it is not, or when nothing says so.
	DiskBadge *topBadge
	Profiles  bool // the profile store is configured: the menu has a Profiles item
	// Workspaces: the docker provider is there (ADR-038 A6 TF1b): the menu has a Workspaces item
	Workspaces bool
	// Projects: the project pages exist (LIMITS-FORM): the menu has a Projects item
	Projects bool
	// Signin: the console's login is configured or its socket is set (LOGIN-L2b-page): the menu has a Sign-in item
	Signin bool
	// Side is the menu of the settings frame (SETTINGS-FRAME, task #2845); nil on a page that does not stand in it
	Side *sideMenu
	// Lang is the language of the page (LANG-1): the gate's choice from the cookie and Accept-Language, English where it sent none. Every template's <html lang> and every word of the frame read it.
	Lang i18n.Lang
}

// diskBadge is the chip of the disk that holds the workspaces: "Disk too full for agents" when the host check says refuse, "Disk nearly full" when it says warn; nothing otherwise. Shown
// on every page, on a phone too, so that a person learns it before pressing Start.
func (d *dash) diskBadge() *topBadge {
	for _, n := range d.notices() {
		if n.Label != diskNoticeLabel {
			continue
		}
		switch n.Level {
		case "refuse":
			return &topBadge{Text: "Disk too full for agents", Title: "The disk that holds the workspaces has too little free space to start one: see Server health", Class: chipClass("error"), Soon: true}
		case "warn":
			return &topBadge{Text: "Disk nearly full", Title: "The disk that holds the workspaces has too little free space to make a new workspace: see Server health", Class: chipClass("warn"), Soon: true}
		}
	}
	return nil
}

// topBarIn is topBarFor for a page of the settings frame: current is the address of its row in the side menu ("" for none).
func (d *dash) topBarIn(ctx context.Context, active, current string) topBar {
	tb := d.topBarFor(ctx, active)
	tb.Side = d.sideFor(ctx, tb.Lang, current)
	return tb
}

func (d *dash) topBarFor(ctx context.Context, active string) topBar {
	tb := topBar{Active: active, TopLabel: d.label, Operator: operatorFrom(ctx), Initials: initialsOf(operatorFrom(ctx)), Profiles: d.profiles != nil, Workspaces: d.workspaces != nil, Projects: d.projects != nil, Signin: d.signin != nil && d.signin.InMenu(), Lang: langFrom(ctx)}
	tb.DiskBadge = d.diskBadge()
	tb.Waits = d.waitsFor(ctx)
	if h, err := d.health(ctx); err == nil && h.TokenExpires != nil {
		b := expiryBadgeIn(langFrom(ctx), d.now().UTC(), *h.TokenExpires)
		tb.TopBadge = &b
	}
	return tb
}

// page decorates and renders. Every handler of the dashboard renders through it.
func (d *dash) render(ctx context.Context, w http.ResponseWriter, status int, p page) {
	d.decorate(ctx, &p)
	renderPage(w, status, p)
}

// ---- /executions (A1.4 item 3) --------------------------------------------------------------------------------

// maxExecListRows is the cap of the /executions page and its twin. The Source already caps after its scope filter;
// this bounds a Source that does not.
const maxExecListRows = 200

type execListRow struct {
	ID, State, StateLabel, StateClass string
	Started, StartedISO, StartedRel   string
	Duration                          string
	SessionID, SessionText            string // the harness-qualified ID, and the part after the first colon
	SessionHref                       string
	Current                           bool
	Live                              livenessCell
	Liveness                          *Liveness
	UnavailableSince                  *time.Time
	startedAt                         time.Time
	endedAt                           *time.Time
}

// splitSessionID splits a harness-qualified session ID at its FIRST colon ("opencode:ses_x" is harness "opencode"
// and ID "ses_x"; an ID may itself hold a colon). Nothing else about it is trusted.
func splitSessionID(q string) (harness, id string, ok bool) {
	return strings.Cut(q, ":")
}

func (d *dash) execListRows(ctx context.Context) (rows []execListRow, capped bool, err error) {
	execs, err := d.src.Executions(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(execs) > maxExecListRows {
		execs, capped = execs[:maxExecListRows], true
	}
	suffix := ""
	if ArchivedShown(ctx) {
		suffix = "?archived=1" // an archived session's page is a 404 without the filter (D17 Q7)
	}
	for _, e := range execs {
		state := normExecutionState(e.State)
		c := stateChip(state)
		r := execListRow{ID: truncRunes(e.ID, 128), State: state, StateLabel: c.Label, StateClass: chipClass(c.Tone), Current: e.Current,
			Started: fmtTime(e.Started), StartedISO: isoTime(e.Started), Live: cellFor(e), startedAt: e.Started, endedAt: e.Ended,
			SessionID: truncRunes(e.SessionID, 160), Liveness: e.Liveness, UnavailableSince: e.UnavailableSince}
		if h, id, ok := splitSessionID(e.SessionID); ok {
			r.SessionText = truncRunes(id, 128)
			if href := sessionHref(h, id); href != "" {
				r.SessionHref = href + suffix
			}
		} else {
			r.SessionText = truncRunes(e.SessionID, 128) // not a qualified ID: shown, never linked
		}
		rows = append(rows, r)
	}
	return rows, capped, nil
}

// clockExecRows sets the clock-dependent text of the HTML table (relative start, duration); never the JSON.
func clockExecRows(rows []execListRow, now time.Time) {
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
		default:
			r.Duration = "Running for " + durationText(now.Sub(r.startedAt))
		}
	}
}

func (d *dash) executionsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p := page{Title: "Executions - Cirak", Active: "executions", ExecPage: true}
		p.RefreshHref, p.ToggleHref, p.ToggleText = "/executions", "/executions?archived=1", "Show archived"
		if ArchivedShown(ctx) {
			p.RefreshHref, p.ToggleHref, p.ToggleText = "/executions?archived=1", "/executions", "Hide archived"
		}
		if _, none := d.src.(NullSource); none {
			p.State = &stateBlock{Class: "state", Heading: langFrom(ctx).T("health.nosource.h"), Text: langFrom(ctx).T("health.nosource")}
			d.render(ctx, w, http.StatusOK, p)
			return
		}
		rows, capped, err := d.execListRows(ctx)
		if err != nil {
			p.State = &stateBlock{Class: "state state--error", Heading: "Data source unavailable",
				Text: "The Bridge could not read its executions just now. Nothing was changed. Try again in a few seconds.", LinkHref: p.RefreshHref, LinkText: "Try again"}
			d.unavailablePage(ctx, w, p)
			return
		}
		now := d.now().UTC()
		clockExecRows(rows, now)
		p.ExecRows = rows
		p.StatusISO, p.StatusAbs, p.StatusRel = isoTime(now), fmtTime(now), relTime(now, now)
		p.CountText = executionsCountText(len(rows), capped)
		if len(rows) == 0 {
			p.State = &stateBlock{Class: "state", Heading: "No executions", Text: "This Bridge process has recorded no execution for a session you may see. A restart empties the list. Executions of archived sessions are shown only when you ask for them.",
				LinkHref: p.ToggleHref, LinkText: p.ToggleText}
		}
		d.render(ctx, w, http.StatusOK, p)
	})
}

func executionsCountText(n int, capped bool) string {
	if capped {
		return fmt.Sprintf("the newest %d executions", n)
	}
	if n == 1 {
		return "1 execution"
	}
	return fmt.Sprintf("%d executions", n)
}

type apiExecRow struct {
	ID          string       `json:"id"`
	State       string       `json:"state"`
	StateLabel  string       `json:"state_label"`
	StateTone   string       `json:"state_tone"`
	Started     string       `json:"started"`
	StartedISO  string       `json:"started_iso,omitempty"`
	Ended       string       `json:"ended"`
	SessionID   string       `json:"session_id"`
	SessionHref string       `json:"session_href,omitempty"`
	Current     bool         `json:"current,omitempty"`
	Liveness    *apiLiveness `json:"liveness,omitempty"`
}

type apiExecList struct {
	Kind       string       `json:"kind"`
	Connected  bool         `json:"connected"`
	Count      int          `json:"count"`
	Capped     bool         `json:"capped,omitempty"`
	Executions []apiExecRow `json:"executions"`
}

func (d *dash) buildExecutions(ctx context.Context) ([]byte, error) {
	m := apiExecList{Kind: "executions", Executions: []apiExecRow{}}
	if _, none := d.src.(NullSource); none {
		return json.Marshal(m)
	}
	rows, capped, err := d.execListRows(ctx)
	if err != nil {
		return nil, err
	}
	m.Connected, m.Count, m.Capped = true, len(rows), capped
	for _, r := range rows {
		x := apiExecRow{ID: r.ID, State: r.State, StateLabel: r.StateLabel, StateTone: toneOfClass(r.StateClass), Started: r.Started, StartedISO: r.StartedISO,
			SessionID: r.SessionID, SessionHref: r.SessionHref, Current: r.Current}
		x.Ended = fmtTimePtr(r.endedAt)
		x.Liveness = apiLivenessFor(r.Liveness, r.UnavailableSince, r.Live)
		m.Executions = append(m.Executions, x)
	}
	return json.Marshal(m)
}

// toneOfClass is the tone of a chip class: "chip chip--ok" is "ok", "chip" is "neutral".
func toneOfClass(class string) string {
	if t, ok := strings.CutPrefix(class, "chip chip--"); ok {
		return t
	}
	return "neutral"
}

func (d *dash) executionsJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "state\x00executions"+archivedCacheKey(r.Context()), d.buildExecutions)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}

// ---- /catalog (A1.4 item 4) -----------------------------------------------------------------------------------

// catalogGroup is the sessions of one lifecycle root. The root is a LABEL only: it widens nothing (ADR-022 6.1).
type catalogGroup struct {
	Root     string // "" for sessions under no lifecycle root
	Rows     []sessionRow
	Anchor   string
	Heading  string
	CountTxt string
}

// groupCatalog groups the rows by lifecycle root: the roots in alphabetical order, then the sessions with none. The
// 200-row cap of the Sessions page applies to the whole catalog, so a hidden session never appears and the page stays
// as small as the list.
func groupCatalog(rows []Session, red *Redactor) (groups []catalogGroup, truncated string) {
	shown, trunc := listRows(rows, red)
	byRoot := map[string][]sessionRow{}
	var roots []string
	for _, r := range shown {
		if _, seen := byRoot[r.LifecycleRoot]; !seen && r.LifecycleRoot != "" {
			roots = append(roots, r.LifecycleRoot)
		}
		byRoot[r.LifecycleRoot] = append(byRoot[r.LifecycleRoot], r)
	}
	sort.Strings(roots)
	for i, root := range roots {
		groups = append(groups, catalogGroup{Root: root, Rows: byRoot[root], Anchor: "g" + strconv.Itoa(i), CountTxt: sessionsCountText(len(byRoot[root]))})
	}
	if none := byRoot[""]; len(none) > 0 {
		groups = append(groups, catalogGroup{Rows: none, Anchor: "g-none", CountTxt: sessionsCountText(len(none))})
	}
	return groups, trunc
}

func (d *dash) catalogHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		now := d.now().UTC()
		p := page{Title: "Catalog and archived - Cirak", Active: "catalog", CatalogPage: true}
		p.RefreshHref, p.ToggleHref, p.ToggleText = "/catalog", "/catalog?archived=1", "Show archived"
		if ArchivedShown(ctx) {
			p.RefreshHref, p.ToggleHref, p.ToggleText = "/catalog?archived=1", "/catalog", "Hide archived"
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
		p.Groups, p.Truncate = groupCatalog(rows, d.red)
		for gi := range p.Groups {
			for i := range p.Groups[gi].Rows {
				p.Groups[gi].Rows[i].LastRel = relTimeISO(now, p.Groups[gi].Rows[i].LastISO)
			}
		}
		p.CountText = sessionsCountText(len(rows))
		p.StatusISO, p.StatusAbs, p.StatusRel = isoTime(now), fmtTime(now), relTime(now, now)
		if len(p.Groups) == 0 {
			p.State = &stateBlock{Class: "state", Heading: "No sessions", Text: "This Bridge lists no session you may see. Archived sessions are hidden unless you ask for them.",
				LinkHref: p.ToggleHref, LinkText: p.ToggleText}
		}
		d.render(ctx, w, http.StatusOK, p)
	})
}

type apiCatalogGroup struct {
	Root     string       `json:"lifecycle_root"`
	Sessions []apiSession `json:"sessions"`
}

type apiCatalog struct {
	Kind      string            `json:"kind"`
	Connected bool              `json:"connected"`
	Count     int               `json:"count"`
	Truncated string            `json:"truncated,omitempty"`
	Groups    []apiCatalogGroup `json:"groups"`
}

func (d *dash) buildCatalog(ctx context.Context) ([]byte, error) {
	m := apiCatalog{Kind: "catalog", Groups: []apiCatalogGroup{}}
	if _, none := d.src.(NullSource); none {
		return json.Marshal(m)
	}
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	m.Connected, m.Count = true, len(rows)
	groups, trunc := groupCatalog(rows, d.red)
	m.Truncated = trunc
	for _, g := range groups {
		ag := apiCatalogGroup{Root: g.Root, Sessions: []apiSession{}}
		for _, r := range g.Rows {
			ag.Sessions = append(ag.Sessions, toAPISession(r))
		}
		m.Groups = append(m.Groups, ag)
	}
	return json.Marshal(m)
}

func (d *dash) catalogJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "state\x00catalog"+archivedCacheKey(r.Context()), d.buildCatalog)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}

// ---- /health (A1.4 item 6) ------------------------------------------------------------------------------------

// healthRow is one key/value row of the About and health page: a label and parts (the same part kinds the detail
// page renders).
type healthRow struct {
	Label string `json:"label"`
	Parts []part `json:"parts"`
}

var onOff = map[bool]chip{true: {Label: "On", Tone: "ok", Raw: "on"}, false: {Label: "Off", Tone: "neutral", Raw: "off"}}

// noticeTones and noticeLabels map the level of a DataNotice to the chip tone and word; an unknown level is neutral.
var noticeTones = map[string]string{"ok": "ok", "warn": "warn", "refuse": "error"}
var noticeLabels = map[string]string{"ok": "OK", "warn": "Warning", "refuse": "Refused", "unverified": "Unverified"}

var reachChips = map[string]chip{
	"reachable":   {Label: "Reachable", Tone: "ok", Raw: "reachable"},
	"unreachable": {Label: "Unreachable", Tone: "error", Raw: "unreachable"},
	"not read":    {Label: "Not read", Tone: "neutral", Raw: "not_read"},
}

var harnessNames = map[string]string{"opencode": "OpenCode", "claudecode": "Claude Code"}

// buildHealthRows turns the Source's Health, the instance label and the audit feed into the rows of the page. A field
// the Source does not know is left out, never defaulted (A1.8): the build row is the one exception, which says
// "unknown" because the ADR says so.
func buildHealthRows(l i18n.Lang, h Health, label string, audit AuditSource, notices ...DataNotice) []healthRow {
	var rows []healthRow
	text := func(lab, v string) { rows = append(rows, healthRow{Label: lab, Parts: []part{textPart(v)}}) }
	// a chip says its word in the page's language: the catalogue's "chip.<raw>", the chip's own label for a raw value the catalogue does not know
	say := func(c chip) chip {
		if _, ok := i18n.Raw(l, "chip."+c.Raw); ok {
			c.Label = l.T("chip." + c.Raw)
		}
		return c
	}
	if label != "" {
		rows = append(rows, healthRow{Label: l.T("health.instance"), Parts: []part{textPart(label)}})
	}
	version := truncRunes(h.Version, 64)
	if version == "" {
		version = l.T("health.unknown")
	}
	text(l.T("health.version"), version)
	if h.Build != "" { // the whole VCS revision (40 hex characters), bounded (#576 P3-5)
		rows = append(rows, healthRow{Label: l.T("health.build"), Parts: []part{codePart(truncRunes(h.Build, 64))}})
	} else {
		text(l.T("health.build"), l.T("health.unknown"))
	}
	if h.TokenExpires != nil {
		rows = append(rows, healthRow{Label: l.T("health.token"), Parts: []part{absTimePart(*h.TokenExpires)}})
	}
	for _, f := range h.Features {
		rows = append(rows, healthRow{Label: truncRunes(f.Name, 40), Parts: []part{chipPart(say(onOff[f.On]))}})
	}
	for _, r := range h.Reach {
		c, ok := reachChips[r.State]
		if !ok {
			c = unknownChip
		}
		c = say(c)
		name := harnessNames[r.Harness]
		if name == "" {
			name = l.T("health.otherharness")
		}
		parts := []part{chipPart(c)}
		if !r.At.IsZero() {
			parts = append(parts, textPart(l.T("health.lastread")), timePart(r.At))
		}
		rows = append(rows, healthRow{Label: l.T("health.reach", name), Parts: parts})
	}
	for _, n := range notices {
		tone := noticeTones[n.Level]
		rows = append(rows, healthRow{Label: truncRunes(n.Label, 40), Parts: []part{
			chipPart(say(chip{Label: noticeLabels[n.Level], Tone: tone, Raw: n.Level})), textPart(" " + truncRunes(n.Text, 200))}})
	}
	if audit == nil {
		rows = append(rows, healthRow{Label: l.T("health.audit"), Parts: []part{chipPart(say(onOff[false]))}})
	} else {
		rows = append(rows, healthRow{Label: l.T("health.audit"), Parts: []part{chipPart(say(onOff[true])), textPart(l.T("health.audit.n", len(audit.Entries()), AuditRingSize))}})
	}
	return rows
}

// notices are the host-check rows of Options.DataNotice (none when it is not set).
func (d *dash) notices() []DataNotice {
	if d.dataNotice == nil {
		return nil
	}
	return d.dataNotice()
}

func (d *dash) healthHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		l := langFrom(ctx)
		p := page{Title: l.T("health.pagetitle"), Active: "health", HealthPage: true}
		p.RefreshHref = "/health"
		if _, none := d.src.(NullSource); none {
			p.State = &stateBlock{Class: "state", Heading: l.T("health.nosource.h"), Text: l.T("health.nosource")}
			d.render(ctx, w, http.StatusOK, p)
			return
		}
		h, err := d.health(ctx)
		if err != nil {
			p.State = &stateBlock{Class: "state state--error", Heading: l.T("health.unavail.h"),
				Text: l.T("health.unavail"), LinkHref: p.RefreshHref, LinkText: l.T("health.retry")}
			d.unavailablePage(ctx, w, p)
			return
		}
		now := d.now().UTC()
		p.HealthRows = buildHealthRows(langFrom(ctx), h, d.label, d.audit, d.notices()...)
		for i := range p.HealthRows {
			for j := range p.HealthRows[i].Parts {
				stampPart(&p.HealthRows[i].Parts[j], now)
			}
		}
		p.StatusISO, p.StatusAbs, p.StatusRel = isoTime(now), fmtTime(now), l.T("time.ago.s", 0)
		d.render(ctx, w, http.StatusOK, p)
	})
}

type apiHealth struct {
	Kind      string      `json:"kind"`
	Connected bool        `json:"connected"`
	Rows      []healthRow `json:"rows"`
}

func (d *dash) buildHealth(ctx context.Context) ([]byte, error) {
	m := apiHealth{Kind: "health", Rows: []healthRow{}}
	if _, none := d.src.(NullSource); none {
		return json.Marshal(m)
	}
	h, err := d.health(ctx)
	if err != nil {
		return nil, err
	}
	m.Connected = true
	m.Rows = buildHealthRows(langFrom(ctx), h, d.label, d.audit, d.notices()...)
	return json.Marshal(m)
}

func (d *dash) healthJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "state\x00health\x00"+string(langFrom(r.Context())), d.buildHealth)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}
