package dashboard

import (
	"context"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	AgentHref       string       // the agent's page, when the model knows whose session asks: Home lists the agent once
	SessionID       string       // the session that asks (a permission or a question): V6-1b names its agent on the card when the model knows whose session it is
	Permission      bool         // the session asks for a permission (else a question)
	BaseSub         string       // the card's second line without the session's title before it
	About           string       // the session's own title, for a card that cannot name an agent
	Merge           *homeMerge   // MRG-2: a request from Chat to merge a pull request: Merge, Decline and the files
	Cleanup         *homeCleanup // CLEAN-UP-REQUEST: a request from Chat to remove an agent, a workspace or a project: Remove and No
}

// homeMerge is what a request to merge adds to a need: the buttons and the link are its own.
type homeMerge struct {
	Project, Request, SeeHref, FilesText string
	Commit, Checks                       string
	Shown                                string    // always empty on Home: the Changes tab's open file sets it (CONSOLE-FIT-10)
	Lang                                 i18n.Lang // LANG-2b: the language of "What Cirak checks" and Decline
}

// homeAgent is one agent of the blocks "Working now" and "Finished today".
type homeAgent struct {
	FaceSrc, Letter string
	Name, Quiet     string
	Kind            string // AGENT-PAGE item 4: the craft's gloss beside the name ("Security"); "" for a name that is not a craft's
	Href            string
	When, WhenISO   string // "Finished today": the time of its last run, UTC; "Working now": how long its run has worked ("14 min"), "" when the start is not known
}

type homeView struct {
	// V6 is Home as the v6 drawing has it (V6-1, D265); pm is the projects model it was made from.
	V6 homeV6
	pm *ProjectPagesModel
	// Total is how many things wait for the person's yes (the heading's number, whatever Needs lists).
	Total   int
	Heading string
	// FIX-2921 (D241): how many of Total are requests to merge, and whether they could be read; the cache for the bar of the other pages keeps the figure of a part that could not be read
	merges      int
	mergesKnown bool
	More        string // "4 more are not listed." when more than maxHomeNeeds wait
	Needs       []homeNeed
	Working     []homeAgent
	Finished    []homeAgent
	// CONSOLE-LIVE-28 item 2: with nothing waiting, the last things that finished on earlier days (with the day), then the agents that are there with their state, and when there is
	// none at all one sentence on how to start work from Chat.
	NoAgents string
	// HOME-ACCOUNT (D199): with nothing waiting Home is the quiet page: Status is its one line on the server, Last the three that finished last (any day), Say the sentence for Chat, Ready the agents
	// that are there and do not work. Quiet is false the moment something waits or a request to merge is open.
	Quiet  bool
	Status string
	// StatusFine says Status is the plain "server fine" line, whatever the language it is in.
	StatusFine bool
	Last       []homeAgent // the three that finished last, any day: what each did, and its day
	Say        string
	Ready      []homeAgent // at most three agents that are not in Last: project and workspace, and the state word (Ready, Stopped ...)
	// ReadyMore is how many more agents are ready than Ready lists.
	ReadyMore int
	// ReadyMoreText is that count in the page's language ("2 more are ready."), "" when there is none.
	ReadyMoreText string
	// HOME-LIST (D234): from about 1000 px Home is one table of every agent that is not archived. Rows is what the table shows (at most maxHomeRows unless the address says all), RowsTotal how many agents
	// the filter holds, Filters the links of the projects (a query of the address, so it works without a script), ShowAll the link that lifts the bound, "" when nothing is cut.
	Rows        []homeRow
	live        bool // LIVE-2: Home draws the live section (see LiveOn)
	RowsTotal   int
	Filters     []homeFilter
	ShowAll     string
	ShowAllText string
}

// homeRow is one row of the wide table: an agent with its project, its job, its state, its work and its last change.
type homeRow struct {
	FaceSrc, Letter string
	Name, Kind      string
	Href            string
	Project         string
	Job             string // the title the agent has, cut at a word; "No job yet" when there is none
	NoJob           bool
	State           string
	Working         bool
	Waiting         bool // LAYOUT-5: a request of Chat or a permission of its run waits for the person: the row carries its own class and its mark is yellow
	When, WhenISO   string
	rank            int
	at              time.Time
}

// homeFilter is one link of the project filter: "All agents" or a project.
type homeFilter struct {
	Text, Href string
	Current    bool
}

// homeQuery is what the address says of the table: the project to show (a name the page knows, else all) and whether to lift the bound of rows.
type homeQuery struct {
	Project string
	All     bool
}

// maxHomeRows is the most rows the table draws before "Show all".
const maxHomeRows = 50

// maxHomeJob is the most characters of a job in a row, cut at a word.
const maxHomeJob = 90

// StatusWarn says the server's line is not the plain "Server fine": its square is yellow.
func (h homeView) StatusWarn() bool {
	return h.Status != "" && !h.StatusFine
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

// HasCleanup says a request from Chat to clean up is among the needs: the page then loads the script of its buttons.
func (h homeView) HasCleanup() bool {
	for _, n := range h.Needs {
		if n.Cleanup != nil {
			return true
		}
	}
	return false
}

// Any says the page has something above the old Overview.
func (h homeView) Any() bool {
	return len(h.Needs)+len(h.Working)+len(h.Finished)+len(h.Last)+len(h.Ready) > 0 || h.NoAgents != "" || h.Quiet
}

// homeNumbered is how many headings are spelled out ("Two things wait for you"); from there the count is a figure.
const homeNumbered = 10

// homeHeading is the page's one line: how many things wait for the person.
func homeHeading(l i18n.Lang, n int) string {
	switch {
	case n <= 0:
		return l.T("home.heading.0")
	case n < homeNumbered:
		return l.T("home.heading." + strconv.Itoa(n))
	}
	return l.T("home.heading.many", n)
}

// waitsForYou says a session waits for a person: a permission to give or a question to answer. An archived session is not asked about. Home's list and the number on Home's icon share it.
func waitsForYou(r sessionRow) bool {
	return waitsForAPerson(r.State, r.Archived)
}

// waitsForAPerson is the one rule of "waits for you" for a session: not archived, and a permission to give or a question to answer. Home (waitsForYou) and the live view, the agent page and
// its list (waitingSessions) all ask it (#3111, D's nit (a) of #3108).
func waitsForAPerson(state string, archived bool) bool {
	return !archived && (state == "waiting_for_permission" || state == "waiting_for_input")
}

// homeNeeds are the sessions that wait for a person: a permission to give, or a question to answer (the two states the console already calls "awaiting a human"). An archived session is not asked about.
func homeNeeds(l i18n.Lang, rows []sessionRow) (out []homeNeed, total int) {
	for _, r := range rows {
		if !waitsForYou(r) {
			continue
		}
		total++
		if len(out) >= maxHomeNeeds {
			continue
		}
		who := ""
		n := homeNeed{Href: r.Href, SessionID: r.ID, Permission: r.State == "waiting_for_permission"}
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
			n.About, n.BaseSub = about, n.Sub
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
				v := homeAgent{Name: displayName(a.Name), Href: agentHref(p.Name, ws.Name, a.Name), Kind: displayName(crafts.Gloss(a.Name))}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				v.Quiet = agentJob(a) // the kind is beside the name: the line under it is the job only; a branch or a path is no job (FIX-REMOVE-PAGE part 3, #2949); HOME-WORDS: else the first request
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

func (d *dash) buildHome(ctx context.Context, rows []sessionRow, now time.Time, q homeQuery) homeView {
	l := langFrom(ctx)
	needs, total := homeNeeds(l, rows)
	if logins := d.loginNeeds(ctx, l); len(logins) > 0 { // a login that ended stands still every agent of it: first, once for each login
		total += len(logins)
		needs = append(logins, needs...)
		if len(needs) > maxHomeNeeds {
			needs = needs[:maxHomeNeeds]
		}
	}
	h := homeView{Needs: needs}
	if d.projects != nil {
		if m, err := d.projects.ProjectPages(ctx); err == nil { // a source that cannot be read gives neither the agents nor the requests to merge
			m = d.withHomeRows(ctx, m)
			h.pm = &m
			h.Working, h.Finished = d.homeAgents(l, m, now)
			h.Rows, h.RowsTotal, h.Filters, h.ShowAll, h.ShowAllText = homeTable(l, m, now, q)
			if len(needs) == 0 && !homeHasMerge(m, now) && !homeHasCleanup(l, m, now) {
				var agents int
				h.Last, h.Ready, h.ReadyMore, agents = d.homeQuiet(l, m, now)
				if h.ReadyMore > 0 {
					h.ReadyMoreText = l.N("home.ready.more", h.ReadyMore)
				}
				h.Quiet = true
				h.Say = homeSay(l, m)
				h.Status, h.StatusFine = d.homeStatus(ctx, agents)
				if len(h.Working)+len(h.Last)+len(h.Ready) == 0 && agents == 0 {
					h.NoAgents = l.T("home.noagents")
				}
			}
			h.merges, h.mergesKnown = 0, true
			if cleans, n := homeCleanups(l, m, now); n > 0 { // a request to clean up waits after the merge: it asks for a yes of its own
				if room := maxHomeNeeds - len(cleans); room < len(needs) {
					needs = needs[:max(room, 0)]
				}
				needs, total = append(cleans, needs...), total+n
				h.Needs = needs
			}
			if merges, n := homeMerges(l, m, now); n > 0 { // a request from Chat waits first: it asks for the heaviest yes
				if room := maxHomeNeeds - len(merges); room < len(needs) {
					needs = needs[:max(room, 0)]
				}
				h.Needs, total = append(merges, needs...), total+n
				h.merges = n
			}
		}
	}
	pm := ProjectPagesModel{}
	if h.pm != nil {
		pm = *h.pm
	}
	nameNeeds(l, pm, h.Needs)
	h.V6 = d.buildHomeV6(ctx, l, rows, pm, total, now, h.Needs)
	total = max(total, h.V6.WaitsTotal)
	h.Total = total
	h.Heading = homeHeading(l, total)                                // the count is of everything that waits, not of what is listed
	if listed := len(h.V6.Cards) + len(h.V6.Waits); total > listed { // what is listed is the cards and the rows under "Waits for you", requests to merge included (CONSOLE-FIT-4: with one request and one session it said "1 more are not listed")
		h.More = l.N("home.more", total-listed)
	}
	return h
}

// maxRowProjects bounds the projects whose workspaces a page reads: Home and the page of workspaces ask the same number.
const maxRowProjects = 24

// maxHomeProjects is the bound as Home says it.
const maxHomeProjects = maxRowProjects

// withHomeRows gives Home the rows of each project's workspaces (see withWorkspaceRows).
// The reads are made whatever the screen: the server cannot know a phone from a desktop (the width is the page's CSS), and the rows are not only the wide table's: the quiet cards that every
// width shows (the agents that finished last, the ones that are asleep) are made from the same rows (FIX-2859-2, P3-1 of E's review: asked and answered here, not skipped).
func (d *dash) withHomeRows(ctx context.Context, m ProjectPagesModel) ProjectPagesModel {
	return d.withWorkspaceRows(ctx, m)
}

// withWorkspaceRows gives a page the rows of each project's workspaces: the list model carries only counts (it never reads a workspace), so a source that can answer for the projects is asked for the
// first few (maxRowProjects), and the rows it gives replace the list's. The batch (ProjectRowsSource, one call for all: the registry is not walked once per project) comes first; a source with only
// ProjectOneSource is asked a project at a time. A project that already has rows, one whose name is not a name, and one the list says holds no workspace are not asked. A project the source cannot
// answer for keeps the list's row (CONSOLE-LIVE-28; FIX-2979, D's P2-1 of #2971: /workspaces shares this with Home).
func (d *dash) withWorkspaceRows(ctx context.Context, m ProjectPagesModel) ProjectPagesModel {
	many, isMany := d.projects.(ProjectRowsSource)
	one, isOne := d.projects.(ProjectOneSource)
	if !isMany && !isOne {
		return m
	}
	rows := append([]ProjectPageRow(nil), m.Rows...)
	var idx []int
	var names []string
	for i, r := range rows {
		if len(r.Workspaces) > 0 || !projectName(r.Name) || (r.Held != nil && r.Held.Workspaces == 0) || len(idx) >= maxRowProjects {
			continue
		}
		idx = append(idx, i)
		names = append(names, r.Name)
	}
	if isMany { // one call for all of them: the registry is not walked once per project
		if got := many.ProjectWorkspacesOf(ctx, names); got != nil {
			for _, i := range idx {
				if ws, ok := got[rows[i].Name]; ok {
					rows[i].Workspaces = ws
				}
			}
		}
		m.Rows = rows
		return m
	}
	for _, i := range idx {
		r := rows[i]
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

func homeHasCleanup(l i18n.Lang, m ProjectPagesModel, now time.Time) bool {
	_, n := homeCleanups(l, m, now)
	return n > 0
}

func homeHasMerge(m ProjectPagesModel, now time.Time) bool {
	_, n := homeMerges(i18n.EN, m, now) // the count only
	return n > 0
}

// homeQuiet is what Home shows when nothing waits (F-Home): the three agents that finished last on any day, each with what it did and its day; then at most three that are there, do not work and
// are not among those, each with its project and workspace and its state word; and how many agents are there that do not work. No agent comes twice.
func (d *dash) homeQuiet(l i18n.Lang, m ProjectPagesModel, now time.Time) (last, ready []homeAgent, more, agents int) {
	type dated struct {
		a homeAgent
		t time.Time
	}
	var done []dated
	var rest []homeAgent
	waits := waitingAgents(m, now)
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
				v := homeAgent{Name: displayName(a.Name), Href: agentHref(p.Name, ws.Name, a.Name), Quiet: d.agentDid(a, p.Name+", "+ws.Name), Kind: displayName(crafts.Gloss(a.Name))}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				if !a.LastRun.IsZero() {
					ev := v
					ev.When, ev.WhenISO = dayWord(l, a.LastRun, now), a.LastRun.UTC().Format(time.RFC3339)
					done = append(done, dated{ev, a.LastRun})
				}
				v.Quiet, v.When = p.Name+", "+ws.Name, agentStateWord(l, a, ws, waits[agentKey(p.Name, ws.Name, a.Name)]) // HOME-WORDS: the words of D237 (2), as the table's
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
func (d *dash) agentDid(a ProjectAgentRow, job string) string {
	sawPath := false // RC29-EYES (#2813) item 3: a line that is a path ("/work/shannon") says nothing of the job; it is never shown, the job's name ("cirak, main") stands in its place
	if a.Last != nil {
		t, _ := d.transcriptText(a.Last.Answer, 4*agentAnswerRunes)
		for _, l := range strings.Split(t, "\n") {
			if l = withoutCommitNumber(strings.TrimLeft(strings.TrimSpace(l), "#*->` ")); l != "" {
				if notAJob(l, a.Branch) {
					sawPath = true
					continue
				}
				return capText(firstSentence(l), 80)
			}
		}
	}
	if t := cleanJobTitle(a.Title); t != "" {
		if !notAJob(t, a.Branch) {
			return t
		}
		sawPath = true
	}
	if t := cleanFirstRequest(a.FirstRequest); t != "" && !notAJob(t, a.Branch) { // HOME-WORDS: the first request is the job of an agent that has no title
		return cutAtWord(t, 80)
	}
	if sawPath && job != "" {
		return job
	}
	return "" // the kind of work stands beside the name (AGENT-PAGE, D212): the line under it is what the agent did, or nothing yet (LANG-ONTO-MAIN, task #2936)
}

// withoutCommitNumber is the one rule of JOB-NO-SHA (#3128): a line of a job that begins with a commit's short number (7 to 40 hexadecimal characters with at least one digit and one letter, alone, as `git log
// --oneline` writes it, with or without `quotes`, (brackets) or a colon or dash after it) says nothing to a person; it is the commit's subject that does. The subject stays, the number goes; a line that is only
// the number is "". A number inside a sentence, a word of hexadecimal letters ("defaced"), a quantity of digits ("1234567890 requests") and a shorter or longer run stay as they are. The number may stay where it is a link on the agent's own page.
func withoutCommitNumber(s string) string {
	t := strings.TrimLeft(s, "`([")
	n := 0
	for n < len(t) && (t[n] >= '0' && t[n] <= '9' || t[n] >= 'a' && t[n] <= 'f') {
		n++
	}
	if n < 7 || n > 40 || !strings.ContainsAny(t[:n], "0123456789") || !strings.ContainsAny(t[:n], "abcdef") {
		return s
	}
	rest := t[n:]
	rest = strings.TrimLeft(rest, "`)]") // the mark that closed the number
	if rest != "" && rest[0] != ' ' && rest[0] != ':' && rest[0] != '\t' {
		return s // the number runs on into a word: no number
	}
	return strings.TrimLeft(rest, " \t:-\u2013\u2014")
}

// agentKey names one agent of a project's workspace in a set.
func agentKey(project, workspace, agent string) string {
	return project + "\x00" + workspace + "\x00" + agent
}

// waitingAgents is the set of agents a request of Chat waits on now (a merge request that is pending, of the closed shapes and not expired): HOME-WORDS' "Waiting for you".
func waitingAgents(m ProjectPagesModel, now time.Time) map[string]bool {
	out := map[string]bool{}
	for _, a := range m.Merges {
		if askWaits(a, now) {
			out[agentKey(a.Project, a.Workspace, a.Agent)] = true
		}
	}
	return out
}

// cleanFirstRequest is a first request as the page may show it: valid text on one line, control characters and runs of white space made one space. The store keeps at most 200 characters;
// the row cuts it again at a word.
func cleanFirstRequest(t string) string {
	if !utf8.ValidString(t) {
		return ""
	}
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, t)), " ")
}

// agentJob is what an agent is asked to do as a row says it (HOME-WORDS, D237 (3)): the title Chat gave when there is one, else the first request a person gave it; a path or the agent's own
// branch is neither. "" when it has neither (every older agent without a title).
func agentJob(a ProjectAgentRow) string {
	if t := cleanJobTitle(a.Title); t != "" && !notAJob(t, a.Branch) {
		return t
	}
	if t := cleanFirstRequest(a.FirstRequest); t != "" && !notAJob(t, a.Branch) {
		return t
	}
	return ""
}

// agentStateWord is the word of an agent's state on Home (HOME-WORDS, D237 (2)): Waiting for you (a request of Chat waits on it, or a permission of its run is open), Working, Ready (it never
// had a job: no title, no first request, no run), Stopped (its workspace is stopped; with the reason when the idle rule stopped it), else Finished (it ran and nothing runs or waits).
// The sleep of a workspace is not a word of the list.
func agentStateWord(l i18n.Lang, a ProjectAgentRow, ws ProjectWorkspaceRow, waits bool) string {
	// V6-1 (D265): the state is decided by agentStateOf and nowhere else; the words here are those of the pages that are not redrawn yet (the Projects pages).
	st := stateOfAgent(l, a, ws, waits, time.Time{})
	switch {
	case st.Kind == StateWaits:
		return l.T("state.waiting")
	case st.Kind == StateWorks:
		return l.T("state.working")
	case a.Title == "" && a.FirstRequest == "" && a.LastRun.IsZero():
		return l.T("state.ready")
	case ws.State == "stopped" || ws.State == "dormant":
		if ws.IdleStopMinutes > 0 {
			return l.T("state.stoppedIdle", idleWords(l, ws.IdleStopMinutes))
		}
		return l.T("state.stopped")
	}
	return l.T("state.finished")
}

// notAJob says a text is not what an agent is doing: a path ("/work/shannon", RC29-EYES #2813) or the agent's own branch ("cirak/shannon", FIX-REMOVE-PAGE #2949), which is where its work stands,
// never what it was asked to do. A sentence that holds one is a job; a branch is the agent's own branch, or one word that starts with the Bridge's "cirak/".
func notAJob(s, branch string) bool {
	s = strings.TrimSpace(s)
	if pathLike(s) {
		return true
	}
	return s != "" && !strings.ContainsAny(s, " \t") && ((branch != "" && s == branch) || strings.HasPrefix(s, "cirak/"))
}

// pathLike is a text that is one file path and nothing else: one word that starts at a root (/, ~/, ./, ../, a drive letter). A sentence that holds a path is not one.
func pathLike(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t") { // a sentence is no path, even one that starts with a name of a folder
		return false
	}
	switch {
	case strings.HasPrefix(s, "/"), strings.HasPrefix(s, "~/"), strings.HasPrefix(s, "./"), strings.HasPrefix(s, "../"):
		return true
	case len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') && (s[0]|0x20 >= 'a' && s[0]|0x20 <= 'z'):
		return true
	}
	return false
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
func dayWord(l i18n.Lang, t, now time.Time) string {
	t, now = t.UTC(), now.UTC()
	k := int(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).Sub(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)).Hours() / 24)
	switch {
	case k == 0:
		return l.T("day.today")
	case k == 1:
		return l.T("day.yesterday")
	case t.Year() != now.Year():
		return l.T("day.date.year", t.Day(), l.T("month."+strconv.Itoa(int(t.Month()))), t.Year())
	}
	return l.T("day.date", t.Day(), l.T("month."+strconv.Itoa(int(t.Month()))))
}

const maxHomeEarlier = 3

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
// The second answer says the line is the plain "fine" one (the square is not yellow): the page does not read it from the words, which are the language's.
func (d *dash) homeStatus(ctx context.Context, agents int) (string, bool) {
	l := langFrom(ctx)
	for _, n := range d.notices() {
		if n.Level == "refuse" || n.Level == "warn" {
			return l.T("home.status.look"), false
		}
	}
	if _, err := d.health(ctx); err != nil {
		return l.T("home.status.unread"), false
	}
	if agents == 0 {
		return l.T("home.status.fine"), true
	}
	return l.N("home.status.agents", agents), true
}

// kindWord is an agent's kind of work as a second line ("Tests"), for an agent that has said nothing yet, so the rows are alike; "" for a name that is no craft.
func kindWord(name string) string {
	g := crafts.Gloss(name)
	if g == "" {
		return ""
	}
	return strings.ToUpper(g[:1]) + g[1:]
}

// cutAtWord cuts s to at most n characters at a word, with "…" when it cut; a single word longer than n is cut where it stands.
func cutAtWord(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n
	for cut > 0 && !unicode.IsSpace(r[cut]) {
		cut--
	}
	if cut < n/2 { // a word longer than half the room is cut where it stands
		cut = n
	}
	return strings.TrimSpace(string(r[:cut])) + "…"
}

// homeAddress is the address of Home with a project and the bound of rows.
func homeAddress(project string, all bool) string {
	v := url.Values{}
	if project != "" {
		v.Set("project", project)
	}
	if all {
		v.Set("all", "1")
	}
	if len(v) == 0 {
		return "/"
	}
	return "/?" + v.Encode()
}

// homeTable is HOME-LIST (D234): every agent that is not archived, in one list: working first, then the ones whose workspace sleeps or stopped, then by the last change. The source lists no archived
// agent. The filter is by project; a project the page does not know shows all. The job is the title the agent has (never its last prompt), "No job yet" when it has none.
func homeTable(l i18n.Lang, m ProjectPagesModel, now time.Time, q homeQuery) (rows []homeRow, total int, filters []homeFilter, showAll, showAllText string) {
	known := map[string]bool{}
	var names []string
	var all []homeRow
	waits := waitingAgents(m, now)
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		known[p.Name] = true
		names = append(names, p.Name)
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				r := homeRow{Name: displayName(a.Name), Kind: kindWord(a.Name), Href: agentHref(p.Name, ws.Name, a.Name), Project: p.Name, at: a.LastRun}
				r.FaceSrc, r.Letter = agentFace(a.Name)
				if t := agentJob(a); t != "" { // RC29-EYES (#2813) item 3 for the table too: a title that is a path ("/work/shannon") is no job; HOME-WORDS: the first request stands in for a title
					r.Job = cutAtWord(t, maxHomeJob)
				} else {
					r.Job, r.NoJob = l.T("home.table.nojob"), true
				}
				r.State = agentStateWord(l, a, ws, waits[agentKey(p.Name, ws.Name, a.Name)])
				r.Waiting = waits[agentKey(p.Name, ws.Name, a.Name)] || a.Waiting
				switch {
				case a.Running:
					r.Working, r.rank = true, 0
				case ws.State == "stopped" || ws.State == "dormant":
					r.rank = 1
				default:
					r.rank = 2
				}
				if !a.LastRun.IsZero() {
					r.When, r.WhenISO = dayWord(l, a.LastRun, now), a.LastRun.UTC().Format(time.RFC3339)
				}
				all = append(all, r)
			}
		}
	}
	project := q.Project
	if !known[project] {
		project = "" // an unknown project in the address shows all
	}
	filters = append(filters, homeFilter{Text: l.T("home.table.all"), Href: homeAddress("", false), Current: project == ""})
	sort.Strings(names)
	for _, n := range names {
		filters = append(filters, homeFilter{Text: n, Href: homeAddress(n, false), Current: n == project})
	}
	for _, r := range all {
		if project == "" || r.Project == project {
			rows = append(rows, r)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].rank != rows[j].rank {
			return rows[i].rank < rows[j].rank
		}
		if !rows[i].at.Equal(rows[j].at) {
			return rows[i].at.After(rows[j].at)
		}
		if rows[i].Project != rows[j].Project {
			return rows[i].Project < rows[j].Project
		}
		return rows[i].Href < rows[j].Href
	})
	total = len(rows)
	if total > maxHomeRows && !q.All {
		rows = rows[:maxHomeRows]
		showAll, showAllText = homeAddress(project, true), l.T("home.table.showall", total)
	}
	if len(names) < 2 {
		filters = nil // one project: nothing to choose
	}
	return rows, total, filters, showAll, showAllText
}
