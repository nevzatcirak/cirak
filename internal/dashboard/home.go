package dashboard

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S4 (D172, D174): Home as the approved `Main` and `A-Desktop` show it. First what waits for a person's yes (yellow), then the agents that work now with their faces and what each does, then
// what was finished today. A block whose data does not exist is left out, never drawn empty. The old Overview (the hero figure, the state bar, the fleet and the repositories) stays below, in a closed
// `Everything since the Bridge started` section, so no figure or link of it is lost; with nothing to show above it, it is open (the page is what it was).

const (
	maxHomeNeeds  = 8
	maxHomeAgents = 12
)

// homeNeed is one thing that waits for a yes: a session that asks for a permission or answers nobody has given. Face is the agent's face when the session is an agent's.
type homeNeed struct {
	FaceSrc, Letter string
	Title, Sub      string
	Href, Link      string
	Merge           *homeMerge // MRG-2: a request from Chat to merge a pull request: Merge, Decline and the files
}

// homeMerge is what a request to merge adds to a need: the buttons and the link are its own.
type homeMerge struct {
	Project, Request, SeeHref, FilesText string
	Commit, Checks                       string
	Shown                                string // always empty on Home: the Changes tab's open file sets it (CONSOLE-FIT-10)
}

// homeAgent is one agent of the blocks "Working now" and "Finished today".
type homeAgent struct {
	FaceSrc, Letter string
	Name, Quiet     string
	Href            string
	When, WhenISO   string // "Finished today": the time of its last run, UTC; "Working now": how long its run has worked ("14 min"), "" when the start is not known
}

type homeView struct {
	Heading  string
	More     string // "4 more are not listed." when more than maxHomeNeeds wait
	Needs    []homeNeed
	Working  []homeAgent
	Finished []homeAgent
	// CONSOLE-LIVE-28 item 2: with nothing waiting, the last things that finished on earlier days (with the day), then the agents that are there with their state, and when there is
	// none at all one sentence on how to start work from Chat.
	Earlier, Idle []homeAgent
	NoAgents      string
	// HOME-ACCOUNT (D199): with nothing waiting Home is the quiet page: Status is its one line on the server, Last the three that finished last (any day), Say the sentence for Chat, Ready the agents
	// that are there and do not work. Quiet is false the moment something waits or a request to merge is open.
	Quiet  bool
	Status string
	Last   []homeAgent
	Say    string
	Ready  []homeAgent
}

// HasMerge says a request from Chat to merge is among the needs: the page then loads the script of its buttons.
func (h homeView) HasMerge() bool {
	for _, n := range h.Needs {
		if n.Merge != nil {
			return true
		}
	}
	return false
}

// Any says the page has something above the old Overview.
func (h homeView) Any() bool {
	return len(h.Needs)+len(h.Working)+len(h.Finished)+len(h.Earlier)+len(h.Idle) > 0 || h.NoAgents != "" || h.Quiet
}

// homeNumbered is how many headings are spelled out ("Two things need your yes"); from there the count is a figure.
const homeNumbered = 10

// homeHeading is the page's one line: how many things wait for the person's yes.
func homeHeading(l i18n.Lang, n int) string {
	switch {
	case n <= 0:
		return l.T("home.heading.0")
	case n < homeNumbered:
		return l.T("home.heading." + strconv.Itoa(n))
	}
	return l.T("home.heading.many", n)
}

// homeNeeds are the sessions that wait for a person: a permission to give, or a question to answer (the two states the console already calls "awaiting a human"). An archived session is not asked about.
func homeNeeds(l i18n.Lang, rows []sessionRow) (out []homeNeed, total int) {
	for _, r := range rows {
		if r.Archived || (r.State != "waiting_for_permission" && r.State != "waiting_for_input") {
			continue
		}
		total++
		if len(out) >= maxHomeNeeds {
			continue
		}
		who := ""
		n := homeNeed{Href: r.Href}
		if r.IsAgent && r.AgentLabel != "" && r.AgentLabel != "-" {
			who = displayName(r.AgentLabel) // Hopper, not hopper (CONSOLE-FIT-4)
			n.FaceSrc, n.Letter = agentFace(strings.ToLower(r.AgentLabel))
		}
		about := ""
		if who == "" {
			who, about = l.T("home.need.session"), capText(cleanJobTitle(r.Title), 60) // the session's own title, already redacted and capped
		}
		if n.FaceSrc == "" && n.Letter == "" {
			n.Letter = "!"
		}
		if r.State == "waiting_for_permission" {
			n.Title = l.T("home.need.permission", who)
			n.Sub = l.T("home.need.permission.sub")
			n.Link = l.T("home.need.permission.link")
		} else {
			n.Title = l.T("home.need.question", who)
			n.Sub = capText(r.WaitingQuestion, 140)
			if n.Sub == "" {
				n.Sub = l.T("home.need.question.sub")
			}
			n.Link = l.T("home.need.question.link")
		}
		if about != "" {
			n.Sub = l.T("home.need.about", about, n.Sub)
		}
		if n.Href == "" {
			n.Link = ""
		}
		out = append(out, n)
	}
	return out, total
}

// homeAgents reads the agents of every project through the same read-only source as the Projects pages: those that run now, and those whose last run was today (the page's own clock, UTC), newest first.
// A source that cannot be read gives neither block.
func (d *dash) homeAgents(l i18n.Lang, m ProjectPagesModel, now time.Time) (working, finished []homeAgent) {
	type dated struct {
		a homeAgent
		t time.Time
	}
	var done []dated
	day := now.UTC().Format("2006-01-02")
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				v := homeAgent{Name: displayName(a.Name), Href: agentHref(p.Name, ws.Name, a.Name)}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				v.Quiet = cleanJobTitle(a.Title)
				if v.Quiet == "" {
					v.Quiet = crafts.Gloss(a.Name)
				}
				switch {
				case a.Running:
					v.When = runWords(l, a.RunStarted, now) // "" when the start is not known: the row says nothing at the right
					working = append(working, v)
				case !a.LastRun.IsZero() && a.LastRun.UTC().Format("2006-01-02") == day:
					v.When, v.WhenISO = a.LastRun.UTC().Format("15:04")+" UTC", a.LastRun.UTC().Format(time.RFC3339)
					done = append(done, dated{v, a.LastRun})
				}
			}
		}
	}
	sort.SliceStable(done, func(i, j int) bool { return done[i].t.After(done[j].t) })
	for _, x := range done {
		finished = append(finished, x.a)
	}
	if len(working) > maxHomeAgents {
		working = working[:maxHomeAgents]
	}
	if len(finished) > maxHomeAgents {
		finished = finished[:maxHomeAgents]
	}
	return working, finished
}

// projectWorkspaceViewsRaw keeps the rows whose names and directories are of the closed shapes (the page's rule), as the source gave them.
func projectWorkspaceViewsRaw(rows []ProjectWorkspaceRow) []ProjectWorkspaceRow {
	var out []ProjectWorkspaceRow
	for i, w := range rows {
		if i >= maxPageWorkspaces || !pageAgentName.MatchString(w.Name) {
			continue
		}
		var as []ProjectAgentRow
		for j, a := range w.Agents {
			if j >= maxPageAgents {
				break
			}
			if pageAgentName.MatchString(a.Name) && pageDir.MatchString(a.Directory) {
				as = append(as, a)
			}
		}
		w.Agents = as
		out = append(out, w)
	}
	return out
}

func (d *dash) buildHome(ctx context.Context, rows []sessionRow, now time.Time) homeView {
	l := langFrom(ctx)
	needs, total := homeNeeds(l, rows)
	h := homeView{Needs: needs}
	if d.projects != nil {
		if m, err := d.projects.ProjectPages(ctx); err == nil { // a source that cannot be read gives neither the agents nor the requests to merge
			m = d.withHomeRows(ctx, m)
			h.Working, h.Finished = d.homeAgents(l, m, now)
			if len(needs) == 0 && !homeHasMerge(m, now) {
				h.Earlier, h.Idle = d.homeQuiet(l, m, now)
				h.Quiet = true
				h.Last = homeLast(h.Finished, h.Earlier)
				h.Ready = h.Idle
				h.Say = homeSay(l, m)
				h.Status = d.homeStatus(ctx, len(h.Working)+len(h.Idle)+len(h.Finished))
				if len(h.Working)+len(h.Finished)+len(h.Earlier)+len(h.Idle) == 0 {
					h.NoAgents = l.T("home.noagents")
				}
			}
			if merges, n := homeMerges(m, now); n > 0 { // a request from Chat waits first: it asks for the heaviest yes
				if room := maxHomeNeeds - len(merges); room < len(needs) {
					needs = needs[:max(room, 0)]
				}
				h.Needs, total = append(merges, needs...), total+n
			}
		}
	}
	h.Heading = homeHeading(l, total) // the count is of everything that waits, not of what is listed
	if total > len(h.Needs) {         // what is listed is h.Needs, requests to merge included (CONSOLE-FIT-4: with one request and one session it said "1 more are not listed")
		h.More = l.T("home.more", total-len(h.Needs))
	}
	return h
}

// maxHomeProjects bounds the projects whose workspaces Home reads.
const maxHomeProjects = 8

// withHomeRows gives Home the rows of each project's workspaces: the list model carries only counts (it never reads a workspace), so a source that can answer for one project is asked for the
// first few, and the rows it gives replace the list's. A project it cannot answer for keeps the list's row (CONSOLE-LIVE-28).
func (d *dash) withHomeRows(ctx context.Context, m ProjectPagesModel) ProjectPagesModel {
	one, ok := d.projects.(ProjectOneSource)
	if !ok {
		return m
	}
	rows := append([]ProjectPageRow(nil), m.Rows...)
	asked := 0
	for i, r := range rows {
		if len(r.Workspaces) > 0 || !projectName(r.Name) || asked >= maxHomeProjects {
			continue
		}
		asked++
		if om, err := one.ProjectPagesOf(ctx, r.Name); err == nil {
			for _, or := range om.Rows {
				if or.Name == r.Name {
					rows[i].Workspaces = or.Workspaces
				}
			}
		}
	}
	m.Rows = rows
	return m
}

func homeHasMerge(m ProjectPagesModel, now time.Time) bool {
	_, n := homeMerges(m, now)
	return n > 0
}

// homeQuiet is what Home shows when nothing waits: the agents that last finished on an earlier day, newest first, each with its day; and the agents that are there and do not work, with the state
// of their workspace in words.
func (d *dash) homeQuiet(l i18n.Lang, m ProjectPagesModel, now time.Time) (earlier, idle []homeAgent) {
	type dated struct {
		a homeAgent
		t time.Time
	}
	var old []dated
	day := now.UTC().Format("2006-01-02")
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				if a.Running {
					continue
				}
				v := homeAgent{Name: displayName(a.Name), Href: agentHref(p.Name, ws.Name, a.Name), Quiet: cleanJobTitle(a.Title)}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				if v.Quiet == "" {
					v.Quiet = crafts.Gloss(a.Name)
				}
				if !a.LastRun.IsZero() && a.LastRun.UTC().Format("2006-01-02") != day {
					ev := v
					ev.When, ev.WhenISO = a.LastRun.UTC().Format("2006-01-02"), a.LastRun.UTC().Format(time.RFC3339)
					old = append(old, dated{ev, a.LastRun})
				}
				if a.LastRun.IsZero() || a.LastRun.UTC().Format("2006-01-02") != day { // those that finished today are in "Finished today"
					stopped := ws.State == "stopped" || ws.State == "dormant"
					switch {
					case stopped && a.LastRun.IsZero():
						v.Quiet = l.T("state.idle.stopped.norun")
					case stopped:
						v.Quiet = l.T("state.idle.stopped")
					case a.LastRun.IsZero():
						v.Quiet = l.T("state.idle.norun")
					default:
						v.Quiet = l.T("state.idle")
					}
					idle = append(idle, v)
				}
			}
		}
	}
	sort.SliceStable(old, func(i, j int) bool { return old[i].t.After(old[j].t) })
	for _, x := range old {
		if len(earlier) == maxHomeEarlier {
			break
		}
		earlier = append(earlier, x.a)
	}
	if len(idle) > maxHomeAgents {
		idle = idle[:maxHomeAgents]
	}
	return earlier, idle
}

const maxHomeEarlier = 3

// homeLast is "Finished last": the three agents whose last run is the newest, today's first (they carry the time of the day), then the earlier days (they carry the day).
func homeLast(today, earlier []homeAgent) []homeAgent {
	out := append([]homeAgent(nil), today...)
	out = append(out, earlier...)
	if len(out) > maxHomeEarlier {
		out = out[:maxHomeEarlier]
	}
	return out
}

// homeSay is the sentence to say in Chat, made of a real project and a real agent (the first agent of the first project that has one); "" when there is none. It is plain text on the page.
func homeSay(l i18n.Lang, m ProjectPagesModel) string {
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				return l.T("home.say", p.Name, displayName(a.Name))
			}
		}
	}
	return ""
}

// homeStatus is the one line on the server's state under the heading: "Server fine, 5 agents ready", or what to look at when a host check says so.
func (d *dash) homeStatus(ctx context.Context, agents int) string {
	l := langFrom(ctx)
	for _, n := range d.notices() {
		if n.Level == "refuse" || n.Level == "warn" {
			return l.T("home.status.look")
		}
	}
	if _, err := d.health(ctx); err != nil {
		return l.T("home.status.unread")
	}
	if agents == 0 {
		return l.T("home.status.fine")
	}
	return l.N("home.status.agents", agents)
}
