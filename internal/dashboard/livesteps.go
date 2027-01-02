package dashboard

import (
	"context"
	"encoding/json"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http"
	"sort"
	"time"
	"unicode"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// LIVE-1 (#3001, D245): GET /api/state/live says, for each agent the viewer may see, what it does now and what it did last. The agents are Home's (the project rows through the same source and the same
// rules, so a person's own and nobody else's: another's agent is absent), the steps are the Bridge's (a LiveSource). The answer carries a step's kind, time and at most a file's base name, a
// counter per kind, how the last run ended, the tool, the model and the machine. It carries no command text, address, prompt, tool output or path: none of them reaches this package.

const (
	liveRoute     = "/api/state/live"
	maxLiveAgents = 64
	maxLiveBytes  = 128 << 10
	// liveShortJob is the job words' bound (D245 item 8).
	liveShortJob = 18
)

// LiveSource gives the steps of one agent: ws is its workspace's ID, agent its name, session the uuid of its newest session ("" when none is known). ok is false when nothing is known of it. The
// source reads the end of the Bridge's record for an agent it has not seen, once.
type LiveSource interface {
	AgentLive(ctx context.Context, ws, agent, session string) (steps.Snapshot, bool)
}

type liveStep struct {
	Kind   steps.Kind `json:"kind"`
	Name   string     `json:"name,omitempty"`
	At     string     `json:"at"`
	Failed bool       `json:"failed,omitempty"`
	Thread string     `json:"thread"`
}

type liveEnd struct {
	Kind  string `json:"kind"`
	Limit string `json:"limit,omitempty"`
	At    string `json:"at"`
}

type liveAgent struct {
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Agent     string `json:"agent"`
	State     string `json:"state"` // working, idle or stopped
	ShortJob  string `json:"short_job,omitempty"`
	Href      string `json:"href"`              // the agent's own page (LIVE-2: every face on the map is a link to it)
	Face      string `json:"face,omitempty"`    // the agent's face, or its Letter when it has none (the same rule as Home's)
	Letter    string `json:"letter,omitempty"`  //
	Waiting   bool   `json:"waiting,omitempty"` // its session asks for a permission or an answer of the person (the two states Home calls "waits for you")
	// Kind (V6-1, D265) is the one state of the agent, from agentStateOf: waits, works, finished, sleeps or unknown. State stays as it was for the scripts that read it.
	Kind    string         `json:"kind"`
	Tool    string         `json:"tool"`
	Model   string         `json:"model,omitempty"`
	Machine string         `json:"machine,omitempty"`
	Current *liveStep      `json:"current,omitempty"`
	Since   string         `json:"since,omitempty"`
	Counts  map[string]int `json:"counts"`
	Steps   []liveStep     `json:"steps"`
	End     *liveEnd       `json:"end,omitempty"`
	// TestsFailed (LIVE-3, #3003 item 2): the newest test step failed, so the tests station of the agent's own map keeps a red ring until tests pass; absent otherwise.
	TestsFailed bool `json:"tests_failed,omitempty"`
	last        time.Time
	working     bool
}

type liveOut struct {
	Agents []liveAgent `json:"agents"`
	More   int         `json:"more,omitempty"`
}

func (d *dash) liveJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "state\x00live", d.buildLive)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}

func liveTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// liveStepOf makes the step of the answer. Its file name goes through the redaction of the names of a diff (V6-1c, #3205 P3-1): a name that matches a rule is not given at all.
func (d *dash) liveStepOf(s steps.Step) liveStep {
	name := s.Name
	if name != "" {
		if t, red := d.transcriptText(name, steps.MaxName); red || t != name {
			name = ""
		}
	}
	return liveStep{Kind: s.Kind, Name: name, At: liveTime(s.At), Failed: s.Failed, Thread: s.Thread}
}

// buildLive makes the answer. A source that cannot be read gives no agents (the page then says nothing moves), never a failure that carries text. The sessions of the Bridge's own list are read
// once, bounded (liveSessionsWait): they give the agents that wait and the OpenCode rows, and a server that is down or slow costs the page that wait at most, never its Claude Code rows.
func (d *dash) buildLive(ctx context.Context) ([]byte, error) {
	out := liveOut{Agents: []liveAgent{}}
	var rows []Session
	if d.projects != nil || d.liveOC != nil {
		rows = d.liveSessionRows(ctx)
	}
	var all []liveAgent
	if d.projects != nil {
		if m, err := d.projects.ProjectPages(ctx); err == nil {
			m = d.withHomeRows(ctx, m)
			waits, swaits := waitingAgents(m, d.now()), waitingSessions(rows)
			for _, p := range m.Rows {
				if !projectName(p.Name) {
					continue
				}
				for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
					for _, a := range ws.Agents {
						v := d.liveAgentOf(ctx, p.Name, ws, a, agentWaits(waits, swaits, p.Name, ws.Name, a))
						all = append(all, v)
					}
				}
			}
		}
	}
	var agentNames []string
	for _, a := range all {
		agentNames = append(agentNames, a.Agent)
	}
	given := d.sessionNames(ctx, agentNames) // the same names Home shows (FIX-3245)
	all = append(all, d.openCodeRows(rows, given)...)
	sort.SliceStable(all, func(i, j int) bool { // who works first, then who worked last
		if all[i].working != all[j].working {
			return all[i].working
		}
		return all[i].last.After(all[j].last)
	})
	if len(all) > maxLiveAgents {
		out.More = len(all) - maxLiveAgents
		all = all[:maxLiveAgents]
	}
	out.Agents = all
	body, err := json.Marshal(out)
	for err == nil && len(body) > maxLiveBytes && len(out.Agents) > 0 { // bounded in bytes: the agents that come last are counted, not listed
		out.Agents = out.Agents[:len(out.Agents)-1]
		out.More++
		body, err = json.Marshal(out)
	}
	return body, err
}

// liveAgentOf draws one agent; waits is agentWaits' answer, the same Home and the agent's page ask. Kind is the one state; Waiting is derived from it, and State ("working", "idle", "stopped") only says
// what the workspace does for the scripts that still print it: the map decides on Kind.
func (d *dash) liveAgentOf(ctx context.Context, project string, ws ProjectWorkspaceRow, a ProjectAgentRow, waits bool) liveAgent {
	v := liveAgent{Project: project, Workspace: ws.Name, Agent: a.Name, Href: agentHref(project, ws.Name, a.Name), Tool: "claudecode", Machine: d.liveMachine, Counts: map[string]int{}, Steps: []liveStep{}, last: a.LastRun, working: a.Running}
	v.Face, v.Letter = agentFace(a.Name)
	st := stateOfAgent(langFrom(ctx), a, ws, waits, d.now())
	v.Kind, v.Waiting = string(st.Kind), st.Kind == StateWaits
	switch {
	case a.Running:
		v.State = "working"
	case ws.State == "stopped":
		v.State = "stopped"
	default:
		v.State = "idle"
	}
	// the job in a few words: the one it was given, else the workspace's name (D245 item 8)
	if j := cleanShortJob(a.ShortJob); j != "" {
		v.ShortJob = j
	} else {
		v.ShortJob = ws.Name
	}
	v.Model = cleanLiveModel(a.ModelRanShort) // the record's word for the last run; a live view of a run that names its model takes over below
	for _, k := range steps.Kinds {
		v.Counts[string(k)] = 0
	}
	if d.live == nil {
		return v
	}
	s, ok := d.live.AgentLive(ctx, ws.ID, a.Name, a.Session)
	if !ok {
		return v
	}
	if s.Model != "" {
		v.Model = s.Model
	}
	v.TestsFailed = s.TestsFailed
	for k, n := range s.Counts {
		if _, known := v.Counts[string(k)]; known {
			v.Counts[string(k)] = n
		}
	}
	for _, st := range s.Steps {
		v.Steps = append(v.Steps, d.liveStepOf(st))
	}
	if a.Running && s.Current != nil { // a step is "now" only while the Bridge's own view says the agent works
		c := d.liveStepOf(*s.Current)
		v.Current, v.Since = &c, liveTime(s.Since)
	}
	if !a.Running && s.End != nil {
		v.End = &liveEnd{Kind: s.End.Kind, Limit: s.End.Limit, At: liveTime(s.End.At)}
	}
	return v
}

// cleanShortJob is the job words as they may go out: one line of at most liveShortJob characters, no control or format character; anything longer or of another shape is "" (never cut).
func cleanShortJob(s string) string {
	if s == "" || len([]rune(s)) > liveShortJob {
		return ""
	}
	if steps.SafeName(s) != s { // the same closed rule as a file name's: no separator, no control, format or line-break character
		return ""
	}
	return s
}

// waitingSessions are the IDs of the sessions that ask for a person: Home's rule of "waits for you" (waitsForAPerson), the one rule. No rows say none wait.
func waitingSessions(rows []Session) map[string]bool {
	out := map[string]bool{}
	for _, r := range rows {
		if waitsForAPerson(r.State, r.Archived) {
			out[r.ID] = true
		}
	}
	return out
}

// liveSessionsWait is how long the live answer waits for the Bridge's list of sessions (OPENCODE-LIVE, #3089): a server that is down or slow makes the page wait this long at most, with no
// OpenCode rows and no "waits for you" mark, and its Claude Code rows whole.
var liveSessionsWait = 2 * time.Second

// liveSessionRows is the Bridge's list of sessions for the person, read once and bounded; nil when the source is the null one, fails or does not answer in time. The read runs in its own
// goroutine so that a source that ignores its context cannot hold the page either.
func (d *dash) liveSessionRows(ctx context.Context) []Session {
	rows, _ := d.liveSessionRowsRead(ctx)
	return rows
}

// liveSessionRowsRead is liveSessionRows that says whether the list was read: ok is false when it failed or did not answer in time (an empty list that was read is ok).
func (d *dash) liveSessionRowsRead(ctx context.Context) ([]Session, bool) {
	if _, none := d.src.(NullSource); none {
		return nil, true
	}
	c, cancel := context.WithTimeout(ctx, liveSessionsWait)
	defer cancel()
	type res struct {
		rows []Session
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		r, err := d.src.Sessions(c)
		ch <- res{r, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, false
		}
		return r.rows, true
	case <-c.Done():
		return nil, false
	}
}

// liveToolOpenCode is the tool word of an OpenCode row in the live answer: the word the page shows. The script turns only "claudecode" into words of its own and shows any other tool as it is
// sent, so this row says "OpenCode" itself and the script (at its cap) does not grow for it.
const liveToolOpenCode = "OpenCode"

// SessionLiveSource gives the steps of one OpenCode session by its native id (OPENCODE-LIVE, #3089, D250): what the execution monitor's probe kept of a run Cirak started. ok is false for a
// session the monitor never watched (a session of another client, or one from before this Bridge started); such a session has no row. It reads memory only and never calls OpenCode.
type SessionLiveSource interface {
	SessionLive(session string) (steps.Snapshot, bool)
}

// openCodeRows are the rows of the person's OpenCode sessions whose run Cirak started, now or last (D250 Q1 (a)): one per session of rows that is OpenCode's, not archived and known to the
// source. The name is the session's title as a job title is cut, else "OpenCode"; the picture is OpenCode's own mark (two letters, never a face); the link is the session's own page. A
// run that waits for a permission works and waits. Nothing but what steps holds and the session's own state, title and time is read.
func (d *dash) openCodeRows(rows []Session, given map[string]string) []liveAgent {
	if d.liveOC == nil {
		return nil
	}
	var out []liveAgent
	for _, r := range rows {
		if r.Harness != harnessOpenCode || r.Archived {
			continue
		}
		href := sessionHref(r.Harness, r.ID)
		snap, ok := d.liveOC.SessionLive(r.ID)
		if href == "" || !ok {
			continue
		}
		name, project := displayName(nameOf(given, r.ID, r.Title)), sessionPlace(r.Root)
		if project == "" {
			project = "OpenCode"
		}
		v := liveAgent{Project: project, Agent: name, Href: href, Tool: liveToolOpenCode, Machine: d.liveMachine, Model: snap.Model, Counts: map[string]int{}, Steps: []liveStep{}, last: r.LastActivity}
		st := stateOfSession(i18n.EN, sessionRow{State: r.State, Archived: r.Archived}, v.last, d.now()) // the kind is a closed word: the language does not matter
		v.Kind, v.Waiting = string(st.Kind), st.Kind == StateWaits
		switch r.State {
		case "running", "waiting_for_permission": // a run that waits for a permission works and waits
			v.State, v.working = "working", true
		default:
			v.State = "idle"
		}
		for _, k := range steps.Kinds {
			v.Counts[string(k)] = snap.Counts[k]
		}
		for _, st := range snap.Steps {
			v.Steps = append(v.Steps, d.liveStepOf(st))
		}
		if v.working && snap.Current != nil {
			c := d.liveStepOf(*snap.Current)
			v.Current, v.Since = &c, liveTime(snap.Since)
		}
		if !v.working && snap.End != nil {
			v.End = &liveEnd{Kind: snap.End.Kind, Limit: snap.End.Limit, At: liveTime(snap.End.At)}
		}
		v.Face, v.Letter = agentFace(nameOf(given, r.ID, r.Title))
		v.ShortJob = cleanShortJob(cleanJobTitle(r.Title)) // the job in words, when it is short enough; the name is never the title
		out = append(out, v)
	}
	return out
}

// cleanLiveModel is the short model word as it may go out: one line of at most 40 characters, no control or format character; anything else is "".
func cleanLiveModel(s string) string {
	if s == "" || len([]rune(s)) > 40 {
		return ""
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '.' {
			return ""
		}
	}
	return s
}
