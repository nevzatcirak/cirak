package dashboard

import (
	"context"
	"encoding/json"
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
	Project   string         `json:"project"`
	Workspace string         `json:"workspace"`
	Agent     string         `json:"agent"`
	State     string         `json:"state"` // working, idle or stopped
	ShortJob  string         `json:"short_job,omitempty"`
	Href      string         `json:"href"`              // the agent's own page (LIVE-2: every face on the map is a link to it)
	Face      string         `json:"face,omitempty"`    // the agent's face, or its Letter when it has none (the same rule as Home's)
	Letter    string         `json:"letter,omitempty"`  //
	Waiting   bool           `json:"waiting,omitempty"` // its session asks for a permission or an answer of the person (the two states Home calls "waits for you")
	Tool      string         `json:"tool"`
	Model     string         `json:"model,omitempty"`
	Machine   string         `json:"machine,omitempty"`
	Current   *liveStep      `json:"current,omitempty"`
	Since     string         `json:"since,omitempty"`
	Counts    map[string]int `json:"counts"`
	Steps     []liveStep     `json:"steps"`
	End       *liveEnd       `json:"end,omitempty"`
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

func liveStepOf(s steps.Step) liveStep {
	return liveStep{Kind: s.Kind, Name: s.Name, At: liveTime(s.At), Failed: s.Failed, Thread: s.Thread}
}

// buildLive makes the answer. A source that cannot be read gives no agents (the page then says nothing moves), never a failure that carries text.
func (d *dash) buildLive(ctx context.Context) ([]byte, error) {
	out := liveOut{Agents: []liveAgent{}}
	if d.projects != nil {
		if m, err := d.projects.ProjectPages(ctx); err == nil {
			m = d.withHomeRows(ctx, m)
			waits := d.waitingSessions(ctx)
			var all []liveAgent
			for _, p := range m.Rows {
				if !projectName(p.Name) {
					continue
				}
				for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
					for _, a := range ws.Agents {
						v := d.liveAgentOf(ctx, p.Name, ws, a)
						v.Waiting = waits[a.Session]
						all = append(all, v)
					}
				}
			}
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
		}
	}
	body, err := json.Marshal(out)
	for err == nil && len(body) > maxLiveBytes && len(out.Agents) > 0 { // bounded in bytes: the agents that come last are counted, not listed
		out.Agents = out.Agents[:len(out.Agents)-1]
		out.More++
		body, err = json.Marshal(out)
	}
	return body, err
}

func (d *dash) liveAgentOf(ctx context.Context, project string, ws ProjectWorkspaceRow, a ProjectAgentRow) liveAgent {
	v := liveAgent{Project: project, Workspace: ws.Name, Agent: a.Name, Href: agentHref(project, ws.Name, a.Name), Tool: "claudecode", Machine: d.liveMachine, Counts: map[string]int{}, Steps: []liveStep{}, last: a.LastRun, working: a.Running}
	v.Face, v.Letter = agentFace(a.Name)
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
		v.Steps = append(v.Steps, liveStepOf(st))
	}
	if a.Running && s.Current != nil { // a step is "now" only while the Bridge's own view says the agent works
		c := liveStepOf(*s.Current)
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

// waitingSessions are the IDs of the sessions that ask for a person: the same two states, and the same "not archived", as Home's "waits for you" (waitsForYou). A source that cannot be read says none wait.
func (d *dash) waitingSessions(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if _, none := d.src.(NullSource); none {
		return out
	}
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return out
	}
	for _, r := range rows {
		if !r.Archived && (r.State == "waiting_for_permission" || r.State == "waiting_for_input") {
			out[r.ID] = true
		}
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
