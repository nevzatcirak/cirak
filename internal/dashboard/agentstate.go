package dashboard

import (
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// V6-1 (D265, docs/design/console-v6 rule 2): ONE source of state for an agent, whatever harness it is of. Four states: it waits for the person, it works, it is finished (a failure is a finished run with its
// reason), it sleeps. When the source could not be read the state is not guessed: it is "no answer since 23:29". Who waits is ONE answer too (agentWaits: a request of Chat, a permission or a question).
//
// Who asks it today (FIX-3184, #3192): Home (buildHomeV6), the live map's JSON (`kind`, and `waiting` derived from it; dashboard-live.js and dashboard-agent-live.js decide on `kind` and keep no rule of
// their own), the agent's page (agentpage.go: the decision "waits" / "works" / finished; the words "Working for 14 minutes" and "Idle, last ran ..." are still its own sentences), the list of the
// agents' frame (agentframe.go), and the old state word of the pages that are not redrawn (agentStateWord).
//
// What is NOT moved yet and is left for V6-2 and later (it reads the model's flags a.Running / a.Waiting directly, and does not ask agentStateOf): projects.go (the project row's line, around the
// count of who waits and who works), projects_agents.go (the agent rows of a project page: State "Running"/"Idle", Waits, Right), workspaces_list.go (wsWord / workspaceStateOf, the workspace's own
// state), views.go normSessionState (the session list's chip) and overview.go overviewBuckets. The old Home builders homeAgents, homeQuiet and homeTable are no longer drawn by any page; they stay only
// because tests of the job words read them, and go with those tests in V6-2.
//
// A limit: sameDay compares the UTC day, so "finished today" and "sleeps" turn over at 00:00 UTC, not at the person's midnight. Taking the person's zone is TRUTH-1's (#3185) work for History; this
// function will take its clock from there when it lands.

// AgentStateKind is the closed set of the four states and the unknown one.
type AgentStateKind string

const (
	StateWaits    AgentStateKind = "waits"    // a permission or a question is open, or a request of Chat waits on it
	StateWorks    AgentStateKind = "works"    // a run is open and not waiting
	StateFinished AgentStateKind = "finished" // its last run ended today, or failed (Reason says why)
	StateSleeps   AgentStateKind = "sleeps"   // nothing runs or waits and the last run is from an earlier day, or its workspace is stopped, or it never had a job
	StateUnknown  AgentStateKind = "unknown"  // the source could not be read: no guess, "no answer since HH:MM"
)

// AgentStateIn is everything the state depends on. A harness adapter fills it; nothing else reads a harness' own words.
type AgentStateIn struct {
	Waiting    bool      // a permission or question is open, or a request of Chat waits on the agent
	Running    bool      // a run is open
	Failed     bool      // the last run ended in failure
	Reason     string    // why it failed (a short plain sentence, already redacted); "" when not known
	LastRun    time.Time // the end of the last run; zero when none
	EverWorked bool      // it has a job, a first request or a run: false = "ready", it never had work
	Stopped    bool      // its workspace is stopped or dormant
	Unreadable bool      // the source could not be read now
	LastAnswer time.Time // when the source last answered, for "no answer since"
}

// AgentState is the answer: Kind, a Word for the row, the Reason of a failure, and the time the state is about.
type AgentState struct {
	Kind   AgentStateKind
	Word   string
	Reason string
	At     time.Time // the time the word speaks of: the last answer for unknown, the last run for finished / sleeps
}

// agentStateOf is the one function. Order matters: unreadable beats everything (a guess would be a lie), then waits, works, a failed or same-day finished run, else it sleeps.
func agentStateOf(l i18n.Lang, in AgentStateIn, now time.Time) AgentState {
	switch {
	case in.Unreadable:
		w := l.T("state.unknown")
		if !in.LastAnswer.IsZero() {
			w = l.T("state.unknown.since", in.LastAnswer.UTC().Format("15:04"))
		}
		return AgentState{Kind: StateUnknown, Word: w, At: in.LastAnswer}
	case in.Waiting:
		return AgentState{Kind: StateWaits, Word: l.T("state.waiting")}
	case in.Running:
		return AgentState{Kind: StateWorks, Word: l.T("state.working")}
	case in.Failed:
		return AgentState{Kind: StateFinished, Word: l.T("state.failed"), Reason: strings.TrimSpace(in.Reason), At: in.LastRun}
	case !in.LastRun.IsZero() && sameDay(in.LastRun, now) && !in.Stopped:
		return AgentState{Kind: StateFinished, Word: l.T("state.finished"), At: in.LastRun}
	case !in.EverWorked && in.LastRun.IsZero():
		return AgentState{Kind: StateSleeps, Word: l.T("state.ready")}
	}
	return AgentState{Kind: StateSleeps, Word: l.T("state.sleeps"), At: in.LastRun}
}

func sameDay(a, b time.Time) bool {
	return a.UTC().Format("2006-01-02") == b.UTC().Format("2006-01-02")
}

// agentWaits is the one answer to "does a person have to answer this agent": a request of Chat waits on it (waitingAgents) or its session asks a permission or a question (waitingSessions).
// Home, the live map and the agent's page all ask it, with the same two sets.
func agentWaits(merge, session map[string]bool, project, workspace string, a ProjectAgentRow) bool {
	return merge[agentKey(project, workspace, a.Name)] || (a.Session != "" && session[a.Session])
}

// stateOfAgent is the adapter of a Claude Code agent (a workspace's agent of the projects source).
func stateOfAgent(l i18n.Lang, a ProjectAgentRow, ws ProjectWorkspaceRow, waits bool, now time.Time) AgentState {
	return agentStateOf(l, AgentStateIn{
		Waiting:    waits || a.Waiting,
		Running:    a.Running,
		LastRun:    a.LastRun,
		EverWorked: a.Title != "" || a.FirstRequest != "" || !a.LastRun.IsZero(),
		Stopped:    ws.State == "stopped" || ws.State == "dormant",
	}, now)
}

// stateOfSession is the adapter of an OpenCode session row: the closed session state words are mapped here and nowhere else.
func stateOfSession(l i18n.Lang, r sessionRow, lastAnswer time.Time, now time.Time) AgentState {
	in := AgentStateIn{EverWorked: true, LastRun: lastAnswer, LastAnswer: lastAnswer}
	switch r.State {
	case "waiting_for_permission", "waiting_for_input":
		in.Waiting = !r.Archived
	case "running", "active": // "active": a session of Claude Code that is in use now (in a terminal)
		in.Running = true
	case "failed":
		in.Failed = true
	case "unknown":
		in.Unreadable = true
	case "idle":
		// idle is the session's word for "nothing runs now", not a proof that a run ended: it is finished when the last activity is from today and asleep when it is from an earlier day (agentStateOf's
		// last rule), which is what every idle session came to before this case was written
	case "completed", "interrupted":
		// finished today or asleep by the day of the last activity
	}
	return agentStateOf(l, in, now)
}
