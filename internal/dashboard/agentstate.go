package dashboard

import (
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// V6-1 (D265, docs/design/console-v6 rule 2): ONE source of state for an agent, whatever harness it is of. Four states: it waits for the person, it works, it is finished (a failure is a finished run with its
// reason), it sleeps. When the source could not be read the state is not guessed: it is "no answer since 23:29". Home, the live map, the agent's page, the projects, the history and the JSON twin ask
// agentStateOf and nothing else. Before V6-1 these places had a rule of their own (each is now a caller):
//   - home.go agentStateWord (the word of a row), homeAgents (Running / LastRun today), homeTable (rank by Running / workspace state), homeQuiet (Last / Ready);
//   - home.go waitsForAPerson (an OpenCode session's permission or question: a caller through stateOfSession);
//   - views.go normSessionState, workspaces_list.go wsWord / workspaceStateOf, projects.go projectStateText, projects_agents.go workspaceWords, overview.go overviewBuckets.
// The last group still counts sessions and workspaces for the pages that are not redrawn yet (V6-2 and later move them); they do not decide an agent's state. homeAgents, homeQuiet and homeTable
// (the builders of the old Home blocks) are no longer drawn by any page; they stay only because tests of the job words read them, and go with those tests in V6-2.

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
	case "completed", "interrupted":
		// finished today or asleep by the day of the last activity
	}
	return agentStateOf(l, in, now)
}
