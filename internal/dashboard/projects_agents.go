package dashboard

import (
	"github.com/nevzatcirak/cirak/internal/i18n"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// SHARE-2 (task #2048, ADR-022 A2 section 6, slice 3 second PR): the project's page lists its workspaces with their agents: the name, the directory in the container's own terms, the
// branch, whether a run holds a slot in it now, and when it last ran. The dashboard READS this through the same read-only source as the limits; it carries nothing a client could not already
// be told by list_catalog, and no path of the host.

// ProjectAgentRow is one agent of a workspace. Directory is /work/<agent> (or /work for the one agent of a workspace made before agents); Branch is its repository's branch, "" when unknown;
// LastRun is the time of the newest session transcript of the agent, zero when none is known.
type ProjectAgentRow struct {
	Name, Directory, Branch string
	Running                 bool
	LastRun                 time.Time
	// RunStarted (HOME-MINUTES) is when the run that works now began, as far as the source can tell cheaply; zero when it is not known. It is read only for an agent that Running says works.
	RunStarted time.Time
	// Title (CONSOLE-S3b) is the title of the agent's last job, the one Chat gave (`title` of create_session): a few plain words, never a prompt's text. "" when the source has none.
	Title string
	// Session (LIVE-1, #3001) is the uuid of the agent's newest session (the name of its newest transcript), "" when none is known; the live view reads the end of that session's record for an agent
	// the Bridge has not seen work. ShortJob is the one or two words the agent's job was given (create_session's short_job), "" when none.
	Session, ShortJob string
	// ModelRanShort (MODEL-PER-AGENT-2, #3017) is the readable form of the model the agent's last run that named one really used ("Opus 5.6"), from the workspace's record; "" when it is not known. It is
	// never the model that was asked for. The live map shows it when no live view of a run names a model.
	ModelRanShort string
	// FirstRequest (HOME-WORDS, #2884, D237 (3)) is the first request a person gave the agent, kept once in its workspace's record (one line, at most 200 characters, secrets masked). "" for an agent that has none (every older agent). The job of a row is its Title, else this.
	FirstRequest string
	// Waiting (HOME-WORDS, #2884, D237 (2)) says a run of this agent waits for the person: a permission or a question of its session is open. The merge request that waits is told apart (Merges of the model).
	Waiting bool
	// Last (CONSOLE-LIVE-28) is what the agent did last, read from its transcript on the host for an agent of a workspace that is not running, where the Bridge has no session to read; nil when not read.
	Last *AgentLast
	// Work (FIX-2847, D235) is whether the agent's work is saved: nil when the source does not know (the archive pages then say "not known" and tick nothing). WORK-STATE (#2809) is what
	// gives it; a source without it leaves it nil.
	Work *AgentWork
}

// AgentWork is what an agent's own copy says of its work, in counts: whether it changed anything since its work began, the files it did not commit (tracked changes and new files git does not
// ignore) and its commits that are not on GitHub (after the commit the Bridge published, or all of them when nothing was published).
type AgentWork struct {
	Changed            bool
	Files, Unpublished int
}

// saved is the work a clean-up may archive without a second thought: nothing changed, or every change committed and on GitHub. Work not known is not saved.
func (w *AgentWork) saved() bool { return w != nil && w.Files <= 0 && w.Unpublished <= 0 }

// agentWorkWords is "its work" in the page's language: not known, nothing changed, everything on GitHub, or what is not saved.
func agentWorkWords(l i18n.Lang, w *AgentWork) string {
	switch {
	case w == nil:
		return l.T("arch.work.unknown")
	case !w.Changed && w.saved():
		return l.T("arch.work.none")
	case w.saved():
		return l.T("arch.work.github")
	}
	var parts []string
	if w.Files > 0 {
		parts = append(parts, l.N("arch.work.files", w.Files))
	}
	if w.Unpublished > 0 {
		parts = append(parts, l.N("arch.work.commits", w.Unpublished))
	}
	if len(parts) == 2 {
		return l.T("arch.work.and", parts[0], parts[1])
	}
	return parts[0]
}

// AgentLast is the words of the newest prompt a person gave an agent and the last thing it said after it, raw: the page cleans, redacts and cuts them as it does a session's.
type AgentLast struct{ Asked, Answer string }

// ProjectWorkspaceRow is one workspace of a project: its name in the project (`main` or a further name), its state word and its agents.
type ProjectWorkspaceRow struct {
	Name, State string
	// ID is the workspace's ID (AGENT-ARCHIVE-BTN): the archive button's path carries it; one not of the ID's shape offers no button.
	ID string
	// IdleStopMinutes (CONSOLE-FIT-9) is set when the idle rule stopped this workspace after that many minutes without work; 0: the reason is not known, and the page says only that nothing is lost.
	IdleStopMinutes int
	Agents          []ProjectAgentRow
}

const (
	maxPageWorkspaces = 16 // the most names a project may have (ADR-022 A2 3.3)
	maxPageAgents     = 32 // agents listed for one workspace; more are counted, not listed
)

var (
	pageAgentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)
	pageBranch    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	pageDir       = regexp.MustCompile(`^/work(/[a-z][a-z0-9-]{0,15})?$`)
)

// safeBranch is the branch name as the page may show it: the same rule as the Chat answer's (a name from a repository the operator did not write): closed characters, no `..`, `//` or `@{`,
// not ending in `/`, `.` or `.lock`. Anything else is shown as "unknown".
func safeBranch(b string) string {
	if !pageBranch.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.Contains(b, "@{") ||
		strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".") || strings.HasSuffix(b, ".lock") {
		return ""
	}
	return b
}

type projAgentView struct {
	Name, Directory, Branch, Running, LastRun string
	// Gloss (D169) is what a craft name does in a few English words, so that a person who reads no Turkish knows it; "" for any other name. It is shown once, beside the name in this table.
	Gloss string
	// CONSOLE-S3: the face file of the agent's craft, or its plain first letter; State is "Running" or "Idle" in words.
	FaceSrc, Letter, State string
	// Display is the name with its first letter capital (Kindi); Quiet is the one line under it: the title of its last job, else what its craft does.
	Display, Quiet string
	// Kind (AGENT-PAGE item 4) is the craft's gloss beside the name, capital first ("Security"); "" for a name that is not a craft's. The line under the name is then the job only.
	Kind string
	// KindOwn (PROJECT-PAGE) says Kind is the page's own word ("Agent" for an old name such as bir), not a craft's English gloss: no lang="en" on it.
	KindOwn bool
	// lastRun and inProject (PROJECT-PAGE): when the agent last ran (zero: not known) and whether it has a directory of its own (it can be archived); read by the workspace's words and the clean-up count.
	lastRun   time.Time
	ownDir    bool
	isRunning bool
	work      *AgentWork // FIX-2847: whether its work is saved (nil: not known), read by the archive pages
	// Archive (AGENT-ARCHIVE-BTN) is what the Archive column says: "button" (a stopped workspace, an agent of its own directory), or a sentence; "" when the column is not shown.
	Archive string
	// Href (CONSOLE-S4) is the address of the agent's own page.
	Href string
	// Right (CONSOLE-FIT-4, 7) is the one word at the right of the row: "Working" for an agent that works, "Merge" when a request of its waits for the person, "Done" when it last ran today, else "Idle". Ask: that request waits (the row is yellow and opens the Changes tab).
	Right string
	// Waits (LAYOUT-5) says a request of Chat or a permission of the agent's run waits for the person: its row carries arow--wait and its mark is yellow.
	Waits bool
	Ask   bool
}

type projWSView struct {
	Name, State string
	StateWords  string  // PROJECT-PAGE: "Kindi works now", "Asleep for 2 days"; "" for a state that has none (the chip then says it)
	StopNote    string  // CONSOLE-FIT-9: "Stopped after an hour without work. Nothing is lost." when the source knows the reason
	WID         string  // the workspace ID when of its shape
	Acts        *wsActs // CONSOLE-S3b: Stop or Start, the buttons and routes of the Workspaces page
	EditorHref  string  // CONSOLE-S3b: the browser editor of a running workspace, when it is switched on
	ID          string  // the workspace's ID, only when the archive column is shown
	Arch        bool    // the archive column is shown: the workspaces socket is on and the ID is of its shape
	Agents      []projAgentView
	More        string
}

// archiveButton is projAgentView.Archive for a row whose button is offered.
const archiveButton = "button"

var pageWorkspaceID = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)

// projectWorkspaceViews turns the source's rows into what the template shows: every name and word is checked against its closed shape here, so a source can never put free text, a host
// path or a state it made up in front of the person. now is the page's clock (the last run is shown as a UTC time, and "today" is never guessed).
//
// archiveOn (AGENT-ARCHIVE-BTN) says the console's workspaces socket is on: each workspace whose ID is of its shape gets an Archive column. A button only in a stopped workspace and for an
// agent of its own directory (/work/<agent>); a running workspace says to stop it first, and the one agent of a workspace made before agents says it cannot be archived.
func projectWorkspaceViews(l i18n.Lang, rows []ProjectWorkspaceRow, archiveOn bool, now time.Time) []projWSView {
	var out []projWSView
	for i, w := range rows {
		if i >= maxPageWorkspaces {
			break
		}
		if !pageAgentName.MatchString(w.Name) {
			continue
		}
		state := w.State
		if !workspaceStates[state] {
			state = "unknown"
		}
		v := projWSView{Name: w.Name, State: state}
		if state == "stopped" && w.IdleStopMinutes >= 10 && w.IdleStopMinutes <= 1440 {
			v.StopNote = l.Sentence("proj.stopNote", idleWords(l, w.IdleStopMinutes)) // FIX-2731 P3-3: the sentence carries the capital of "bir saat"
		}
		if pageWorkspaceID.MatchString(w.ID) {
			v.WID = w.ID // CONSOLE-S3b: the workspace's own page, its buttons and its editor
		}
		if archiveOn && pageWorkspaceID.MatchString(w.ID) {
			v.ID, v.Arch = w.ID, true
		}
		for j, a := range w.Agents {
			if j >= maxPageAgents {
				v.More = l.T("proj.moreAgents", len(w.Agents)-maxPageAgents)
				break
			}
			if !pageAgentName.MatchString(a.Name) || !pageDir.MatchString(a.Directory) {
				continue
			}
			av := projAgentView{Name: a.Name, Gloss: crafts.Gloss(a.Name), Directory: a.Directory, Branch: safeBranch(a.Branch), Running: "no", LastRun: "no run yet"}
			if av.Branch == "" {
				av.Branch = "unknown"
			}
			av.FaceSrc, av.Letter = agentFace(a.Name)
			av.Display = displayName(a.Name)
			av.Quiet = cleanJobTitle(a.Title)
			if av.Quiet == "" {
				av.Quiet = l.T("proj.noJob")
			}
			av.Kind = displayName(av.Gloss)
			if av.Kind == "" { // an old name (bir, iki): its letter and "Agent"
				av.Kind, av.KindOwn = l.T("proj.kind.agent"), true
			}
			av.lastRun, av.ownDir, av.isRunning, av.work = a.LastRun, a.Directory != "/work", a.Running, a.Work
			av.State = "Idle"
			av.Waits = a.Waiting
			if a.Running {
				av.Running, av.State = "running", "Running"
			}
			if !a.LastRun.IsZero() {
				av.LastRun = a.LastRun.UTC().Format("2006-01-02 15:04 UTC")
			}
			switch {
			case a.Running: // no minutes: the model has no start of a run, and reading a session for each row is a long read (CONSOLE-FIT-7; the agent's own page has the minutes)
				av.Right = l.T("proj.right.working")
				if w := runWords(l, a.RunStarted, now); w != "" {
					av.Right = w
				}
			case !a.LastRun.IsZero():
				av.Right = dayWord(l, a.LastRun, now) // PROJECT-PAGE: when it last worked ("Today", "28 Dec")
			default:
				av.Right = l.T("proj.right.never")
			}
			switch {
			case !v.Arch:
			case a.Directory == "/work":
				av.Archive = "" // the agent of a workspace made before agents is not archived: nothing is said (CONSOLE-LIVE-27)
			case state != "stopped":
				av.Archive = l.T("proj.archive.stopFirst")
			default:
				av.Archive = archiveButton
			}
			v.Agents = append(v.Agents, av)
		}
		runningFirst(v.Agents)
		v.StateWords = workspaceWords(l, state, v.Agents, now)
		out = append(out, v)
	}
	return out
}

// workspaceWords is a workspace's state in words (PROJECT-PAGE, G-Project): who works in a running one ("Kindi works now", "Kindi and Hopper work now", "3 agents work now", or "Awake, no
// agent works now"), and since when a stopped or dormant one sleeps, by the newest run of its agents and the page's clock in UTC ("Asleep since today", "Asleep for 2 days", "Asleep" when
// no run is known). "" for any other state: its chip says it.
func workspaceWords(l i18n.Lang, state string, agents []projAgentView, now time.Time) string {
	switch state {
	case "running":
		var names []string
		for _, a := range agents {
			if a.isRunning {
				names = append(names, a.Display)
			}
		}
		switch len(names) {
		case 0:
			return l.T("proj.ws.awake")
		case 1:
			return l.T("proj.ws.works1", names[0])
		case 2:
			return l.T("proj.ws.works2", names[0], names[1])
		}
		return l.N("proj.ws.worksN", len(names))
	case "stopped", "dormant":
		var newest time.Time
		for _, a := range agents {
			if a.lastRun.After(newest) {
				newest = a.lastRun
			}
		}
		if newest.IsZero() {
			return l.T("state.asleep")
		}
		t, n := newest.UTC(), now.UTC()
		days := int(time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC).Sub(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)).Hours() / 24)
		if days < 1 {
			return l.T("proj.ws.asleepToday")
		}
		return l.N("proj.ws.asleepDays", days)
	}
	return ""
}

// cleanupAfter is how long an agent has not worked before the project's "Clean up" row counts it (D213).
const cleanupAfter = 7 * 24 * time.Hour

// cleanupCount is the agents of the project that could be cleaned up: not working, with a directory of their own (the one agent of a workspace made before agents is not archived), and
// last run 7 days ago or more (an agent with no run known is not counted: its age is not known).
func cleanupCount(ws []projWSView, now time.Time) int {
	n := 0
	for _, w := range ws {
		for _, a := range w.Agents {
			if !a.isRunning && a.ownDir && !a.lastRun.IsZero() && now.Sub(a.lastRun) >= cleanupAfter {
				n++
			}
		}
	}
	return n
}

// displayNames are the names of the desk's list that are two words: the id stays `katipcelebi`, the page says "Katip Çelebi" (CONSOLE-S4, the desk's look at Home).
var displayNames = map[string]string{"katipcelebi": "Katip Çelebi"}

// displayName is an agent's name as the page says it: the first letter capital (Kindi, Cezeri-2), and the two-word names written out.
func displayName(n string) string {
	base, suffix := n, ""
	if i := strings.LastIndexByte(n, '-'); i > 0 && n[i+1:] != "" && strings.Trim(n[i+1:], "0123456789") == "" {
		base, suffix = n[:i], n[i:]
	}
	if w, ok := displayNames[base]; ok {
		return w + suffix
	}
	for i, r := range n {
		return string(unicode.ToUpper(r)) + n[i+utf8.RuneLen(r):]
	}
	return n
}

const maxJobTitle = 80

// cleanJobTitle is a job title as the page may show it: valid text, control characters and runs of white space made one space, at most 80 characters (runes), and "" for none. It is a title Chat gave,
// never a prompt: a source that passes a longer text gets it cut, not shown whole.
func cleanJobTitle(t string) string {
	if !utf8.ValidString(t) {
		return ""
	}
	out := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, t)), " ")
	out = withoutCommitNumber(plainMarks(out)) // JOB-NO-SHA (#3128): a title that begins with a commit's number is the commit's subject without it
	if r := []rune(out); len(r) > maxJobTitle {
		out = strings.TrimSpace(string(r[:maxJobTitle]))
	}
	return out
}

var (
	mdLink    = regexp.MustCompile(`\[([^\[\]]*)\]\([^()\s]*\)`)
	mdLead    = regexp.MustCompile(`^(?:#{1,6}\s+|>\s*|[-*+]\s+|\d{1,3}[.)]\s+)+`)
	mdPairs   = regexp.MustCompile("\\*\\*|__|~~|```|``|`")
	mdEmph    = regexp.MustCompile(`(^|[\s(])([*_])([^*_\s](?:[^*_]*[^*_\s])?)[*_]($|[\s).,;:!?])`)
	mdLoneRun = regexp.MustCompile(`^[\s*_~` + "`" + `#>-]+$`)
)

// plainMarks takes the Markdown marks off a title Chat gave (LIVE-EYES-31 item 6, #3040): links keep their words, a heading, quote, bullet or number at the start goes, paired marks (`**`, `__`, `~~`, backticks) go, and
// `*x*` or `_x_` at the edges of a word goes; a star or underscore inside a word or a sum (my_file, 5*3) stays. A title that is nothing but marks is "".
func plainMarks(s string) string {
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdLead.ReplaceAllString(s, "")
	s = mdPairs.ReplaceAllString(s, "")
	s = mdEmph.ReplaceAllString(s, "$1$3$4")
	s = mdEmph.ReplaceAllString(s, "$1$3$4") // two emphasised words next to each other
	if mdLoneRun.MatchString(s) {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

// runningFirst puts the agents that work before the quiet ones, each group in the order given (CONSOLE-S3b).
func runningFirst(as []projAgentView) {
	sort.SliceStable(as, func(i, j int) bool { return as[i].State == "Running" && as[j].State != "Running" })
}

// idleWords says a number of minutes the way a person does: "an hour", "2 hours", "90 minutes".
func idleWords(l i18n.Lang, min int) string {
	switch {
	case min == 60:
		return l.T("proj.idle.hour")
	case min%60 == 0:
		return l.N("count.hour", min/60)
	}
	return l.N("count.minute", min)
}
