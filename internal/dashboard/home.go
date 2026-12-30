package dashboard

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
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
	NoAgents string
	// HOME-ACCOUNT (D199): with nothing waiting Home is the quiet page: Status is its one line on the server, Last the three that finished last (any day), Say the sentence for Chat, Ready the agents
	// that are there and do not work. Quiet is false the moment something waits or a request to merge is open.
	Quiet  bool
	Status string
	Last   []homeAgent // the three that finished last, any day: what each did, and its day
	Say    string
	Ready  []homeAgent // at most three agents that are not in Last: project and workspace, and Asleep
	// ReadyMore is how many more agents are ready than Ready lists.
	ReadyMore int
}

// StatusWarn says the server's line is not the plain "Server fine": its square is yellow.
func (h homeView) StatusWarn() bool {
	return h.Status != "" && !strings.HasPrefix(h.Status, "Server fine")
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
	return len(h.Needs)+len(h.Working)+len(h.Finished)+len(h.Last)+len(h.Ready) > 0 || h.NoAgents != "" || h.Quiet
}

var numberWords = []string{"Nothing", "One thing waits", "Two things wait", "Three things wait", "Four things wait", "Five things wait", "Six things wait", "Seven things wait", "Eight things wait", "Nine things wait"}

// homeHeading is the page's one line: how many things wait for the person.
func homeHeading(n int) string {
	switch {
	case n <= 0:
		return "Nothing waits for you"
	case n < len(numberWords):
		return numberWords[n] + " for you"
	}
	return strconv.Itoa(n) + " things wait for you"
}

// homeNeeds are the sessions that wait for a person: a permission to give, or a question to answer (the two states the console already calls "awaiting a human"). An archived session is not asked about.
func homeNeeds(rows []sessionRow) (out []homeNeed, total int) {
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
			who, about = "A session", capText(cleanJobTitle(r.Title), 60) // the session's own title, already redacted and capped
		}
		if n.FaceSrc == "" && n.Letter == "" {
			n.Letter = "!"
		}
		if r.State == "waiting_for_permission" {
			n.Title = who + " asks for a permission"
			n.Sub = "It does not go on until you answer."
			n.Link = "See what it asks"
		} else {
			n.Title = who + " has a question"
			n.Sub = capText(r.WaitingQuestion, 140)
			if n.Sub == "" {
				n.Sub = "It waits for your answer."
			}
			n.Link = "Answer it"
		}
		if about != "" {
			n.Sub = "About \u201c" + about + "\u201d. " + n.Sub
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
func (d *dash) homeAgents(m ProjectPagesModel, now time.Time) (working, finished []homeAgent) {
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
					v.Quiet = kindWord(a.Name)
				}
				switch {
				case a.Running:
					v.When = runWords(a.RunStarted, now) // "" when the start is not known: the row says nothing at the right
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
	needs, total := homeNeeds(rows)
	h := homeView{Needs: needs}
	if d.projects != nil {
		if m, err := d.projects.ProjectPages(ctx); err == nil { // a source that cannot be read gives neither the agents nor the requests to merge
			m = d.withHomeRows(ctx, m)
			h.Working, h.Finished = d.homeAgents(m, now)
			if len(needs) == 0 && !homeHasMerge(m, now) {
				var agents int
				h.Last, h.Ready, h.ReadyMore, agents = d.homeQuiet(m, now)
				h.Quiet = true
				h.Say = homeSay(m)
				h.Status = d.homeStatus(ctx, agents)
				if len(h.Working)+len(h.Last)+len(h.Ready) == 0 && agents == 0 {
					h.NoAgents = "No agent has worked yet. Start work from Chat: ask it to give a job to an agent in one of your projects, and the agent appears here."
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
	h.Heading = homeHeading(total) // the count is of everything that waits, not of what is listed
	if total > len(h.Needs) {      // what is listed is h.Needs, requests to merge included (CONSOLE-FIT-4: with one request and one session it said "1 more are not listed")
		h.More = strconv.Itoa(total-len(h.Needs)) + " more are not listed."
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

// homeQuiet is what Home shows when nothing waits (F-Home): the three agents that finished last on any day, each with what it did and its day; then at most three that are there, do not work and
// are not among those, each with its project and workspace and "Asleep"; and how many agents are there that do not work. No agent comes twice.
func (d *dash) homeQuiet(m ProjectPagesModel, now time.Time) (last, ready []homeAgent, more, agents int) {
	type dated struct {
		a homeAgent
		t time.Time
	}
	var done []dated
	var rest []homeAgent
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				if a.Running {
					continue
				}
				agents++
				v := homeAgent{Name: displayName(a.Name), Href: agentHref(p.Name, ws.Name, a.Name), Quiet: d.agentDid(a)}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				if !a.LastRun.IsZero() {
					ev := v
					ev.When, ev.WhenISO = dayWord(a.LastRun, now), a.LastRun.UTC().Format(time.RFC3339)
					done = append(done, dated{ev, a.LastRun})
				}
				v.Quiet, v.When = p.Name+", "+ws.Name, "Idle"
				if ws.State == "stopped" || ws.State == "dormant" {
					v.When = "Asleep"
				}
				rest = append(rest, v)
			}
		}
	}
	sort.SliceStable(done, func(i, j int) bool { return done[i].t.After(done[j].t) })
	shown := map[string]bool{}
	for _, x := range done {
		if len(last) == maxHomeEarlier {
			break
		}
		last = append(last, x.a)
		shown[x.a.Href] = true
	}
	for _, v := range rest {
		if shown[v.Href] {
			continue
		}
		if len(ready) == maxHomeEarlier {
			more++
			continue
		}
		ready = append(ready, v)
	}
	return last, ready, more, agents
}

// agentDid is what an agent did, in a few words, for the second line of a row: the first sentence of its last answer (read from the host for a stopped workspace), else its job from Chat;
// "" when neither is known. The answer goes through the same cleaning and redaction as the agent's own page (control characters and overrides out, secret-looking values and the operator's extra words hidden)
// BEFORE the sentence is cut, so a secret cannot be cut in two and slip through.
func (d *dash) agentDid(a ProjectAgentRow) string {
	if a.Last != nil {
		t, _ := d.transcriptText(a.Last.Answer, 4*agentAnswerRunes)
		for _, l := range strings.Split(t, "\n") {
			if l = strings.TrimLeft(strings.TrimSpace(l), "#*->` "); l != "" {
				return capText(firstSentence(l), 80)
			}
		}
	}
	if t := cleanJobTitle(a.Title); t != "" {
		return t
	}
	return kindWord(a.Name)
}

// abbreviations end in a full stop without ending a sentence.
var abbreviations = map[string]bool{"e.g.": true, "i.e.": true, "etc.": true, "vs.": true, "cf.": true, "approx.": true}

// firstSentence is l up to its first full stop followed by a space, not counting an abbreviation ("e.g. ").
func firstSentence(l string) string {
	for from := 0; ; {
		i := strings.Index(l[from:], ". ")
		if i < 0 {
			return l
		}
		i += from
		start := strings.LastIndexByte(l[:i], ' ') + 1
		if !abbreviations[strings.ToLower(l[start:i+1])] {
			return l[:i+1]
		}
		from = i + 2
	}
}

// dayWord is the day of an event as a row says it: "Today", "Yesterday", else "28 Dec" (with the year when it is not this one), by the page's clock in UTC. The reader's own zone replaces it by script.
func dayWord(t, now time.Time) string {
	t, now = t.UTC(), now.UTC()
	k := int(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Sub(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)).Hours() / 24)
	switch {
	case k == 0:
		return "Today"
	case k == 1:
		return "Yesterday"
	case t.Year() != now.Year():
		return t.Format("2 Jan 2006")
	}
	return t.Format("2 Jan")
}

const maxHomeEarlier = 3

// homeSay is the sentence to say in Chat, made of a real project and a real agent (the first agent of the first project that has one); "" when there is none. It is plain text on the page.
func homeSay(m ProjectPagesModel) string {
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				return "In " + p.Name + ", ask " + displayName(a.Name) + " to tell you what is open in this project."
			}
		}
	}
	return ""
}

// homeStatus is the one line on the server's state under the heading: "Server fine, 5 agents ready", or what to look at when a host check says so.
func (d *dash) homeStatus(ctx context.Context, agents int) string {
	for _, n := range d.notices() {
		if n.Level == "refuse" || n.Level == "warn" {
			return "Server needs a look: see Server health"
		}
	}
	if _, err := d.health(ctx); err != nil {
		return "The server could not be read just now"
	}
	switch agents {
	case 0:
		return "Server fine"
	case 1:
		return "Server fine, 1 agent ready"
	}
	return "Server fine, " + strconv.Itoa(agents) + " agents ready"
}

// kindWord is an agent's kind of work as a second line ("Tests"), for an agent that has said nothing yet, so the rows are alike; "" for a name that is no craft.
func kindWord(name string) string {
	g := crafts.Gloss(name)
	if g == "" {
		return ""
	}
	return strings.ToUpper(g[:1]) + g[1:]
}
