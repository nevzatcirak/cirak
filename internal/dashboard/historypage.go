package dashboard

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the zone names the reader's browser sends are looked up in the binary itself: an image with no tz database still has the person's day

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S5 (D182, ADR-045; the approved screen `C-History`): the day's tracks, one lane for each agent, from the History store (90 days), and the list of what happened that day below. The store keeps who,
// when, which job and its state: never the conversation, a prompt, an output or code, so this page has none. A day is chosen by `?day=YYYY-MM-DD` (UTC, like the store's files); the page says where the
// History does not know (before it began, a span it lost, lines it could not read). The old list of sessions stays at /sessions as the filter (D178), archived ones too.

// HistoryEntry is one change of state of one job as the store keeps it.
type HistoryEntry struct {
	T                     time.Time
	Session, Title, State string
}

// HistoryGap is a span in which the store lost entries (Why is full, error or busy).
type HistoryGap struct {
	From, To time.Time
	Why      string
}

// HistoryRead is what one reading of a window knows.
type HistoryRead struct {
	Entries   []HistoryEntry // in time order
	Since     time.Time      // when the store was first started; zero when unknown
	Gaps      []HistoryGap
	Skipped   int
	Truncated bool
}

// HistorySource is the read-only reader of the History store. Nil: the History is not kept on this Bridge.
type HistorySource interface {
	ReadHistory(ctx context.Context, from, to time.Time) (HistoryRead, error)
}

const (
	historyRoute   = "/history"
	historyDays    = 90  // the store keeps a day while it is less than 90 days old
	maxHistoryRows = 200 // events listed for one day; more are counted
	histPageDays   = 7   // days listed on a page: the day asked for and the six before it
)

// a day of the list (LAYOUT-4, D254 point 9): a heading and one row for each agent's job of that day
type histDay struct {
	Label string
	Rows  []histRow
}

// histRow is a row of the page's one list row (v6RowDef): who, where (the project), the job, how it went and how long, and the time it began in the person's own day (V6-4).
type histRow struct {
	FaceSrc, Letter, Name, Where, Job string
	NoJob, Running                    bool
	Now, Tone                         string // how it went and how long ("Finished · 10 min"); "act" while it runs, "bad" for a failure
	When, WhenISO, Loc, Href          string // the hour it began, in the zone of the page (the reader's own, as the page was asked)
}

type histChip struct {
	Name, Href string
	Current    bool
}

type histPage struct {
	Title string
	topBar
	Frame            *agentFrame // AGENT-WIDE item 5 (D234): the agents by project at the left of a wide screen; nil: no frame
	DayName, DayDate string
	Min, Max, Value  string
	Project          string // the project switch the form of "another day" keeps ("" for all)
	Off              string // why there is no History to show ("" when there is)
	Notes            []string
	Days             []histDay  // LAYOUT-4: several days under each other, the newest first
	Chips            []histChip // the project switch above the days
	Older            string     // the address of the days before these; "" when there are none
	TZ               string     // the reader's zone by name ("" is UTC): every address of the page carries it
	DayAt            string     // 00:00 UTC of the day, RFC 3339: the time script says when the day starts in the reader's zone
	Empty            bool
}

// historyZone is the reader's own zone (TRUTH-1 item 3, #3176): the day of the History is the person's day, not the store's UTC day. The page's script puts the zone of the browser in ?tz= (an IANA name,
// bounded and of a closed shape); the name is looked up and anything that is not a zone of the database is UTC, as before. name is "" for UTC.
func historyZone(v string) (loc *time.Location, name string) {
	if v == "" || len(v) > 64 || !historyTZShape.MatchString(v) || v == "UTC" || v == "Local" { // "Local" is the server's own zone, never the reader's
		return time.UTC, ""
	}
	l, err := time.LoadLocation(v)
	if err != nil {
		return time.UTC, ""
	}
	return l, v
}

var historyTZShape = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)

// tzQuery carries the zone in every address the page makes (sep is "?" or "&"); UTC has none.
func tzQuery(name, sep string) string {
	if name == "" {
		return ""
	}
	return sep + "tz=" + url.QueryEscape(name)
}

// parseHistoryDay reads ?day=: a date of the reader's zone (loc) within the last 90 days and not in the future. Anything else is today (ok false says the value was refused).
func parseHistoryDay(v string, now time.Time, loc *time.Location) (day time.Time, ok bool) {
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	if v == "" {
		return today, true
	}
	t, err := time.ParseInLocation("2006-01-02", v, loc)
	if err != nil || len(v) != 10 || t.After(today) || t.Before(today.AddDate(0, 0, -(historyDays-1))) {
		return today, false
	}
	return t, true
}

// histWhy are the closed reasons of a gap, as catalogue keys (LANG-2b).
var histWhy = map[string]string{"full": "history.why.full", "error": "history.why.error", "busy": "history.why.busy"}

// weekday is a day's name in the page's language.
func weekday(l i18n.Lang, t time.Time) string {
	return l.T("weekday." + strconv.Itoa(int(t.Weekday())))
}

// dateLong is "2 January 2006" in the page's language.
func dateLong(l i18n.Lang, t time.Time) string {
	return l.T("date.long", t.Day(), l.T("monthLong."+strconv.Itoa(int(t.Month()))), t.Year())
}

type histWho struct{ name, project, workspace, key, face string }

func (d *dash) historyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		loc, tzName := historyZone(r.URL.Query().Get("tz"))
		now := d.now().In(loc)
		day, valid := parseHistoryDay(r.URL.Query().Get("day"), now, loc)
		project := r.URL.Query().Get("project")
		v := histPage{topBar: d.topBarFor(ctx, "history")}
		l := v.Lang
		v.Title = l.T("history.title")
		v.Frame = d.frameFor(ctx, l, ProjectPagesModel{}, "", "", "")
		v.DayName, v.DayDate, v.DayAt = weekday(l, day), day.Format("2006-01-02"), day.Format(time.RFC3339)
		v.TZ = tzName
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		v.Max, v.Min, v.Value = today.Format("2006-01-02"), today.AddDate(0, 0, -(historyDays-1)).Format("2006-01-02"), v.DayDate
		if !valid {
			v.Notes = append(v.Notes, l.T("history.note.outside", historyDays))
		}
		status := http.StatusOK
		switch {
		case d.history == nil:
			v.Off = l.T("history.off.notKept")
		default:
			end := day.AddDate(0, 0, 1)
			first := day.AddDate(0, 0, -(histPageDays - 1)) // LAYOUT-4: the day asked for and the days before it, within what the store keeps
			if first.Before(today.AddDate(0, 0, -(historyDays - 1))) {
				first = today.AddDate(0, 0, -(historyDays - 1))
			}
			if older := first.AddDate(0, 0, -1); !older.Before(today.AddDate(0, 0, -(historyDays - 1))) {
				v.Older = historyRoute + "?day=" + older.Format("2006-01-02") + projectQuery(project) + tzQuery(tzName, "&")
			}
			read, err := d.history.ReadHistory(ctx, first, end.Add(-time.Second))
			if err != nil {
				v.Off, status = l.T("history.off.unread"), http.StatusServiceUnavailable
				break
			}
			d.fillHistory(ctx, &v, read, first, end, now, project, loc)
			for i := range v.Chips {
				q := ""
				if v.DayDate != today.Format("2006-01-02") {
					q = "?day=" + v.DayDate
				}
				if tzName != "" {
					sep := "?"
					if q != "" {
						sep = "&"
					}
					q += tzQuery(tzName, sep)
				}
				if i > 0 { // the first chip is "All"
					sep := "?"
					if q != "" {
						sep = "&"
					}
					q += sep + "project=" + url.QueryEscape(v.Chips[i].Name)
				}
				v.Chips[i].Href = historyRoute + q
			}
		}
		var buf bytes.Buffer
		if histTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// fillHistory turns one reading into the lanes, the list and the notes of what the History does not know.
func (d *dash) fillHistory(ctx context.Context, v *histPage, read HistoryRead, day, end, now time.Time, project string, loc *time.Location) {
	lang := v.Lang
	// who: a session of the list that is an agent's gives the agent's name and project; the link to a job only for a session this Bridge still lists
	who := map[string]histWho{}
	href := map[string]string{}
	if sessions, err := d.src.Sessions(ctx); err == nil {
		rows, _ := d.listRows(sessions)
		var places agentPlaceList
		places, _ = d.agentPlaces(ctx)
		for i, r := range rows {
			k := r.Harness + ":" + r.ID
			if r.Href != "" {
				href[k] = r.Href
			}
			if r.IsAgent && r.AgentLabel != "" && r.AgentLabel != "-" {
				who[k] = histWho{name: displayName(strings.ToLower(r.AgentLabel)), project: r.AgentProject, workspace: places.of(sessions[i].Root), key: "agent:" + strings.ToLower(r.AgentLabel), face: strings.ToLower(r.AgentLabel)}
			}
		}
	}
	// the entries are read in time order whatever the source does (the first entry of a job, "submitting", has no title: the name comes from the first entry that has one)
	entries := append([]HistoryEntry(nil), read.Entries...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].T.Before(entries[j].T) })
	titleOf := map[string]string{}
	for _, e := range entries {
		if t := cleanJobTitle(e.Title); t != "" && titleOf[e.Session] == "" {
			titleOf[e.Session] = t
		}
	}
	whoOf := func(e HistoryEntry) histWho {
		if w, ok := who[e.Session]; ok {
			return w
		}
		name := titleOf[e.Session]
		if name == "" {
			name = lang.T("history.session")
		}
		return histWho{name: capText(name, 40), key: "session:" + e.Session}
	}
	// notes: what the History does not know
	switch {
	case read.Since.IsZero():
	case end.Before(read.Since):
		v.Notes = append(v.Notes, lang.T("history.note.startedDay", dateLong(lang, read.Since.In(loc))))
	case read.Since.After(day) && read.Since.Before(day.AddDate(0, 0, 1)):
		v.Notes = append(v.Notes, lang.T("history.note.startedTime", read.Since.In(loc).Format("15:04")))
	case read.Since.After(day):
		v.Notes = append(v.Notes, lang.T("history.note.startedDay", dateLong(lang, read.Since.In(loc))))
	}
	for i, g := range read.Gaps {
		if i >= 5 {
			v.Notes = append(v.Notes, lang.N("history.note.moreGaps", len(read.Gaps)-5))
			break
		}
		why := histWhy[g.Why]
		if why == "" {
			why = "history.why.error"
		}
		v.Notes = append(v.Notes, lang.T("history.note.gap", g.From.In(loc).Format("15:04"), g.To.In(loc).Format("15:04"), lang.T(why)))
	}
	if read.Skipped > 0 {
		v.Notes = append(v.Notes, lang.N("history.note.skipped", read.Skipped))
	}
	if read.Truncated {
		v.Notes = append(v.Notes, lang.T("history.note.truncated"))
	}
	if len(read.Entries) == 0 {
		v.Empty = true
		return
	}
	v.Days, v.Chips = buildHistDays(lang, entries, who, href, whoOf, day, end, now, project, loc)
	for _, c := range v.Chips {
		if c.Current && project != "" && c.Name == project { // only a project the rows came from is carried
			v.Project = project
		}
	}
	v.Empty = len(v.Days) == 0 && project == ""
}

// buildHistDays is the list of LAYOUT-4 (D254 point 9): days one under the other, the newest first (Today, Yesterday, then a date); a row is an agent's job of that day with how it ended and how long it took.
// project ("" for all) keeps the rows of one project; the chips are the projects the rows came from. At most maxHistoryRows rows are listed.
func buildHistDays(lang i18n.Lang, entries []HistoryEntry, who map[string]histWho, href map[string]string, whoOf func(HistoryEntry) histWho, first, end, now time.Time, project string, loc *time.Location) ([]histDay, []histChip) {
	type key struct {
		day     string
		session string
	}
	type job struct {
		w             histWho
		firstT, lastT time.Time
		state, title  string
		href          string
	}
	jobs := map[key]*job{}
	projects := map[string]bool{}
	var order []key
	for _, e := range entries {
		w := whoOf(e)
		if w.project != "" {
			projects[w.project] = true
		}
		if project != "" && w.project != project {
			continue
		}
		k := key{e.T.In(loc).Format("2006-01-02"), e.Session}
		j := jobs[k]
		if j == nil {
			j = &job{w: w, firstT: e.T, href: href[e.Session]}
			jobs[k] = j
			order = append(order, k)
		}
		j.lastT, j.state = e.T, e.State
		if t := cleanJobTitle(e.Title); t != "" {
			j.title = t
		}
	}
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	var days []histDay
	at := map[string]int{}
	rows := 0
	for i := len(order) - 1; i >= 0 && rows < maxHistoryRows; i-- { // the newest job first
		k := order[i]
		j := jobs[k]
		if j.state == "submitting" && j.title == "" {
			continue
		}
		d, _ := time.ParseInLocation("2006-01-02", k.day, loc)
		idx, ok := at[k.day]
		if !ok {
			label := histDayLabel(lang, d, today)
			days = append(days, histDay{Label: label})
			idx = len(days) - 1
			at[k.day] = idx
		}
		r := histRow{Name: j.w.name, Where: j.w.project, Href: j.href, Job: capText(j.title, 80)}
		if r.Where == "" {
			r.Where = lang.T("v6.nowhere")
		}
		if r.Job == "" || strings.HasPrefix(j.w.key, "session:") && r.Job == j.w.name {
			r.Job, r.NoJob = lang.T("history.session"), true
		}
		if j.w.face == "" {
			r.Letter = strings.ToUpper(string([]rune(j.w.name)[:1]))
		} else {
			r.FaceSrc, r.Letter = agentFace(j.w.face)
		}
		stop := j.lastT
		var out string
		switch j.state {
		case "running", "submitting", "waiting_for_permission":
			stop = now
			if end.Before(now) {
				stop = end
			}
			out, r.Tone, r.Running = lang.T("history.out.running"), "act", true
			if j.state == "waiting_for_permission" {
				out, r.Tone, r.Running = lang.T("history.out.waits"), "", false
			}
		case "completed":
			out = lang.T("history.out.done")
		case "failed":
			out, r.Tone = lang.T("history.out.failed"), "bad"
		case "interrupted":
			out, r.Tone = lang.T("history.out.stopped"), "bad"
		default:
			out, r.Tone = lang.T("history.out.unknown"), "bad"
		}
		r.Now = lang.Capital(out) + " · " + histTook(lang, stop.Sub(j.firstT))
		r.When, r.WhenISO = j.firstT.In(loc).Format("15:04"), j.firstT.UTC().Format(time.RFC3339)
		days[idx].Rows = append(days[idx].Rows, r)
		rows++
	}
	var names []string
	for n := range projects {
		names = append(names, n)
	}
	sort.Strings(names)
	var chips []histChip
	if len(names) > 1 || project != "" {
		chips = append(chips, histChip{Name: lang.T("history.allProjects"), Current: project == ""})
		for _, n := range names {
			chips = append(chips, histChip{Name: n, Current: n == project})
		}
	}
	return days, chips
}

// histDayLabel is Today, Yesterday, else "30 December Wednesday" in the page's language (a date is never broken in the middle: the page keeps it on one line).
func histDayLabel(l i18n.Lang, d, today time.Time) string {
	cal := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) } // calendar days: a day of the reader's zone can be 23 or 25 hours long
	switch int(cal(today).Sub(cal(d)).Hours() / 24) {
	case 0:
		return l.T("history.today")
	case 1:
		return l.T("history.yesterday")
	}
	return l.T("history.dayLabel", d.Day(), l.T("monthLong."+strconv.Itoa(int(d.Month()))), weekday(l, d))
}

// histTook is how long a job took: "42 min", "1 h 5 min"; under a minute is "1 min".
func histTook(l i18n.Lang, d time.Duration) string {
	m := int((d + 59*time.Second) / time.Minute)
	if m < 1 {
		m = 1
	}
	if m < 60 {
		return l.T("history.took.min", m)
	}
	if m%60 == 0 {
		return l.T("history.took.h", m/60)
	}
	return l.T("history.took.hm", m/60, m%60)
}

func (w histWho) where() string {
	if w.workspace != "" {
		return w.workspace
	}
	return w.project
}

type agentPlace struct{ id, dir, name string }

type agentPlaceList []agentPlace

// agentPlaces lists the workspaces of the projects with their agents' directories, to name the workspace a session ran in; a source that cannot be read gives none.
// The second answer are the agents for whom a request to merge waits now, by "<project>/<workspace>/<agent>" (a request of another project never lights a bar: R2559-C P2-1) (CONSOLE-FIT-6: the bar that waits says for what).
func (d *dash) agentPlaces(ctx context.Context) (agentPlaceList, map[string]bool) {
	if d.projects == nil {
		return nil, nil
	}
	m, err := d.projects.ProjectPages(ctx)
	if err != nil {
		return nil, nil
	}
	asks := map[string]bool{}
	for _, a := range m.Merges {
		if askWaits(a, d.now()) {
			asks[a.Project+"/"+a.Workspace+"/"+a.Agent] = true
		}
	}
	var out agentPlaceList
	for _, r := range m.Rows {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Directory != "" && w.Name != "" {
					out = append(out, agentPlace{id: w.ID, dir: path.Clean(a.Directory), name: capText(w.Name, 40)})
				}
			}
		}
	}
	return out, asks
}

// of names the workspace of a session's root: the one whose ID and agent directory end the root (".../<ws id>/work/kindi"), else the one agent directory that ends it when
// exactly one does; "" when none does or several could (a name is never guessed).
func (l agentPlaceList) of(root string) string {
	if !strings.HasPrefix(root, "/") || path.Clean(root) != root {
		return ""
	}
	names := map[string]bool{}
	found := ""
	for _, p := range l {
		if !strings.HasPrefix(p.dir, "/") {
			continue
		}
		if pageWorkspaceID.MatchString(p.id) && strings.HasSuffix(root, "/"+p.id+p.dir) {
			return p.name
		}
		if strings.HasSuffix(root, p.dir) {
			names[p.name], found = true, p.name
		}
	}
	if len(names) != 1 {
		return ""
	}
	return found
}

var histTemplate = template.Must(template.New("history").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<link rel="stylesheet" href="/dashboard-days.css">
<script src="/theme.js"></script>{{with words .Lang}}
<script type="application/json" id="i18n-words">{{.}}</script>{{end}}
<link rel="stylesheet" href="/v6.css">
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + frameOpen + `<main id="content" tabindex="-1" class="wrap v6">
<section aria-labelledby="h-main" class="cards hist">
<div class="hist-top" data-hist data-tz="{{.TZ}}"><h1 id="h-main">{{t .Lang "menu.history"}}</h1></div>
{{range .Notes}}<p class="label hist-note">{{.}}</p>
{{end}}{{if .Off}}<div class="state"><h2>{{t .Lang "history.off.h"}}</h2><p>{{.Off}}</p></div>
{{else}}{{if .Chips}}<nav class="days-switch" aria-label="{{t .Lang "history.switch.aria"}}">{{range .Chips}}<a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Name}}</a>{{end}}</nav>
{{end}}{{if .Days}}{{range .Days}}<section class="days-day"><h2 class="days-h">{{.Label}}</h2>
<ul class="days-rows">
{{range .Rows}}{{template "v6row" .}}
{{end}}</ul></section>
{{end}}{{else}}<p>{{t .Lang "history.empty"}}</p>
{{end}}{{with .Older}}<p class="days-older"><a class="btn" href="{{.}}">{{t $.Lang "history.older"}}</a></p>{{end}}<p class="days-quiet"><a href="/sessions">{{t .Lang "history.everything"}}</a></p>
<details class="hist-pick"><summary>{{t .Lang "history.another"}}</summary><form method="get" action="/history">{{with .TZ}}<input type="hidden" name="tz" value="{{.}}">{{end}}{{with .Project}}<input type="hidden" name="project" value="{{.}}">{{end}}<label for="hday">{{t .Lang "history.day"}}</label> <input id="hday" class="input" type="date" name="day" value="{{.Value}}" min="{{.Min}}" max="{{.Max}}"> <button class="btn" type="submit">{{t .Lang "history.show"}}</button></form></details>{{end}}
</section>
</main>` + frameClose + `
</body>
</html>
` + v6RowDef))

// projectQuery is the "&project=" of a link that keeps the project switch; the name is escaped.
func projectQuery(p string) string {
	if p == "" {
		return ""
	}
	return "&project=" + url.QueryEscape(p)
}
