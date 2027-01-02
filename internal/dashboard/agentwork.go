package dashboard

import (
	"context"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"path"
	"strconv"
	"strings"
	"time"
)

// CONSOLE-FIT-2 (D190): "What it did" and "Changes" of an agent's page, as `A-Agent` and `C-Changes` show them. Both come from what the Bridge already reads of a session: the
// transcript model of the agent's newest Claude session (ADR-041 T1, the history store only), found in the Source's own listing by its directory, which is the workspace's host work
// directory (<state>/<workspace id>/work/<agent>, or .../work for the one agent of a workspace made before agents). Nothing here reads a file, and nothing is invented: a block whose data
// the model does not carry is left out. The model carries no command and no output of a tool (Q6, invariant 8) and no line of a change (counts only, T4), so the steps say "Ran 3
// commands, one failed" and never which, and the changes are files with their counts, never a diff. Text of an agent is untrusted: it takes the transcript page's path (clean,
// redact, cap) and the template escapes it.

const (
	agentAnswerRunes = 280 // "a few lines" of the agent's own last answer
	agentAnswerLines = 4
	agentMaxSteps    = 8
	agentMaxChanges  = 50 // file rows of the Changes tab; the rest is counted
	agentPathRunes   = 120
	agentTabChanges  = "changes"
)

type agentStep struct{ Text, Value string }

// agentChange is one row of the Changes tab. rel is the file's path in the repository as the session's model names it, before the page's cleaning: the key the lines are read by (never shown,
// never from a request); Href opens its lines when a request to merge waits (CHANGED-LINES-1).
type agentChange struct {
	Path, Value, Href string
	rel               string
}

// agentWork is what the agent's page shows of its work. Nil: no session of the agent is listed, or its model cannot be read.
type agentWork struct {
	Answer      string
	Steps       []agentStep
	Now         string // what a run that has not ended does now, in a closed phrase; "" when not known
	Changes     []agentChange
	ChangesMore int
	Started     time.Time
	Open        bool   // the newest run has not ended
	Title       string // the session's title, the one Chat gave (raw: the page cleans it as a job title)
	Memory      string // OUT-OF-MEMORY (task #2753): the Source's sentence of an out-of-memory kill in the session's newest run, cleaned and cut; "" when there was none
	First       string // AGENT-PAGE: the first words Chat sent in the session (the oldest run's prompt that is not the bootstrap), cleaned and cut like the answer; "" when not read
	Calls       int    // AGENT-PAGE: the calls the steps sum ("What it did, 14 steps")
	Asked       string // CONSOLE-FIT-6: the person's own words that started the newest run (never the fixed bootstrap prompt), cleaned and cut like the answer; "" when not read
	// AGENT-WIDE (task #2844, D234): when First was sent (the start of its run, zero when not known); one row for each run of the job, newest first (the create bootstrap is not one); how long the
	// runs worked (0 when not known: a run without an end, or a history read in part); the session's spend so far (RUN-COST, 0 when none was reported).
	FirstAt  time.Time
	Runs     []agentRun
	Earlier  []agentRun // V6-2b: the runs before the newest, which the page shows as "Earlier jobs" (the newest is the step list and what it said last)
	WorkedMS int64
	CostUSD  float64
	Story    *agentStory // V6-2: the steps of the drawing, from the same model
}

// agentRun is one row of "What it did" (AGENT-WIDE item 3): when the run began, how long it took, how many files it changed, and one plain line: the first sentence of its closing answer, or
// without one what is known of it. The line is the agent's own text: cleaned, redacted and cut like the answer, and escaped by the template; no link is made of it.
type agentRun struct {
	When, WhenISO string // the start in UTC (the page's script writes it in the reader's zone); "" when not known
	Line          string // the first sentence of the closing answer
	Known         string // what is known of a run without a closing answer: it works now, it was stopped, it failed, it said nothing, or its end is not recorded (never guessed)
	Size          string // "2 files, 9 min": the files it changed and how long it took, each only when known
}

const (
	agentMaxRuns      = 20  // the rows of "What it did"; older runs are not shown
	agentRunLineRunes = 160 // the cut of a row's line
)

// agentRunOf is the row of one run. newest is the last run of the history: only that one can still be working.
func (d *dash) agentRunOf(l i18n.Lang, r TranscriptRun, newest bool, now time.Time) (agentRun, int64) {
	var a agentRun
	if !r.Started.IsZero() {
		a.When, a.WhenISO = r.Started.UTC().Format("2006-01-02 15:04 UTC"), r.Started.UTC().Format(time.RFC3339)
	}
	open := newest && r.Ended.IsZero() && r.State == ""
	var took string
	var ms int64
	switch {
	case open:
		took = runWords(l, r.Started, now)
		if !r.Started.IsZero() && now.After(r.Started) {
			ms = now.Sub(r.Started).Milliseconds()
		}
	case !r.Started.IsZero() && !r.Ended.IsZero() && !r.Ended.Before(r.Started):
		ms = r.Ended.Sub(r.Started).Milliseconds()
		took = durWords(l, ms)
	default:
		ms = -1 // an end that is not recorded: how long it worked is not known
	}
	files := map[string]bool{}
	for _, it := range r.Items {
		if it.Kind == ItemTool && (it.Tool == "Edit" || it.Tool == "Write") && it.Path != "" {
			files[it.Path] = true
		}
	}
	var size []string
	if n := len(files); n > 0 {
		size = append(size, l.N("count.file", n))
	}
	if took != "" {
		size = append(size, took)
	}
	a.Size = strings.Join(size, ", ")
	if !open {
		for i := len(r.Items) - 1; i >= 0; i-- {
			if it := r.Items[i]; it.Kind == ItemProse && strings.TrimSpace(it.Text) != "" {
				a.Line = runLine(d.agentAnswer(it.Text), agentRunLineRunes)
				break
			}
		}
	}
	if a.Line == "" {
		switch {
		case open:
			a.Known = l.T("agent.working")
		case r.State == "":
			a.Known = l.T("agent.run.noend")
		default:
			switch normExecutionState(r.State) {
			case "completed":
				a.Known = l.T("agent.run.quiet")
			case "interrupted":
				a.Known = l.T("agent.run.stopped")
			case "failed":
				a.Known = l.T("agent.run.failed")
			default:
				a.Known = l.T("agent.run.noend")
			}
		}
	}
	return a, ms
}

// runLine is the first sentence of s (Home's rule: a full stop that ends no abbreviation), cut at n runes.
func runLine(s string, n int) string {
	r := []rune(firstSentence(s))
	if len(r) > n {
		return strings.TrimRight(string(r[:n]), " ") + "…"
	}
	return string(r)
}

// agentSessionOf finds, in the Source's listing, the newest Claude session whose directory is the agent's work directory in the workspace wsID. ok is false when there is none.
func agentSessionOf(rows []Session, wsID, agent, dir string) (Session, bool) {
	if !pageWorkspaceID.MatchString(wsID) || !pageAgentName.MatchString(agent) || !pageDir.MatchString(dir) {
		return Session{}, false
	}
	want := "/" + wsID + "/work"
	if dir != "/work" {
		want += "/" + agent
	}
	var best Session
	found := false
	for _, s := range rows {
		if s.Harness != "claudecode" || s.Archived || !strings.HasPrefix(s.Root, "/") || path.Clean(s.Root) != s.Root || !strings.HasSuffix(s.Root, want) {
			continue
		}
		if !found || s.LastActivity.After(best.LastActivity) {
			best, found = s, true
		}
	}
	return best, found
}

// The closed reasons an agent's page has no work to show (AGENT-PAGE item 1, D212): each is one sentence of the catalogue, "agent.why.<reason>". Live, rc.28, a page said only "Idle. Last ran
// 16:19": every way to that state now says which it is.
const (
	whyNoReader   = "noreader"   // the Source gives no transcript model
	whyUnlisted   = "unlisted"   // the list of sessions could not be read
	whyNoSession  = "nosession"  // no session of the agent's directory is listed, or only archived ones: "no session to show" is true of both (FIX-2766 P3-1)
	whyHarness    = "harness"    // the agent's session is of another harness: the model reads Claude Code's only
	whyEmpty      = "empty"      // the session's history holds no run
	whyTerminal   = "terminal"   // the session ran in a terminal
	whyUnreadable = "unreadable" // the history could not be read
	whyPartial    = "partial"    // the history begins in the middle of a run
	whyNothing    = "nothing"    // the newest run left no answer, no step and no changed file
	whyStarted    = "started"    // the newest run is still going and has nothing in it yet (FIX-2766 P2-1: "left" is false of a run that has not ended)
)

// agentWorkOf reads the agent's work; when there is none to show it says why in one closed reason (never an error). other is the harness of the agent's session when that is why.
func (d *dash) agentWorkOf(ctx context.Context, l i18n.Lang, wsID string, a ProjectAgentRow) (w *agentWork, why, other string) {
	tms, ok := d.src.(TranscriptModelSource)
	if !ok {
		return nil, whyNoReader, ""
	}
	ctx, cancel := context.WithTimeout(ctx, requestBound)
	defer cancel()
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return nil, whyUnlisted, ""
	}
	s, ok := agentSessionOf(rows, wsID, a.Name, a.Directory)
	if !ok {
		if h := agentOtherHarness(rows, wsID, a.Name, a.Directory); h != "" {
			return nil, whyHarness, h
		}
		return nil, whyNoSession, ""
	}
	m, err := tms.TranscriptModel(ctx, s.Harness, s.ID)
	switch {
	case err != nil:
		return nil, whyUnreadable, ""
	case m.State == TranscriptTerminalTail || m.State == TranscriptNotReadable && m.Reason == ReasonTerminalRun:
		return nil, whyTerminal, ""
	case m.State == TranscriptNotReadable && m.Reason == ReasonPartialHistory:
		return nil, whyPartial, ""
	case m.State == TranscriptNotReadable:
		return nil, whyUnreadable, ""
	case m.State != TranscriptOK || len(m.Runs) == 0:
		return nil, whyEmpty, ""
	}
	w = d.agentWorkFrom(l, m, a.Directory)
	w.Title = s.Title
	w.Story = d.agentStoryOf(l, m, s.Harness, s.ID)
	w.Memory = d.agentMemory(ctx, s) // OUT-OF-MEMORY (#2753): the sentence of an out-of-memory kill in the newest run, from the daemon's word only
	if w.Answer == "" && len(w.Steps) == 0 && len(w.Changes) == 0 && w.ChangesMore == 0 && w.Now == "" {
		why = whyNothing
		if w.Open {
			why = whyStarted
		}
	}
	return w, why, ""
}

// agentOtherHarness is the harness of a listed session of the agent's directory that is not Claude Code's ("" when none): its work is not in the model the page reads.
func agentOtherHarness(rows []Session, wsID, agent, dir string) string {
	for _, s := range rows {
		if s.Harness == "claudecode" || harnessNames[s.Harness] == "" {
			continue
		}
		// an archived one is left out by agentSessionOf, as for Claude Code's
		c := s
		c.Harness = "claudecode"
		if _, ok := agentSessionOf([]Session{c}, wsID, agent, dir); ok {
			return harnessNames[s.Harness]
		}
	}
	return ""
}

// agentMemory is the out-of-memory sentence of the session's newest run (OUT-OF-MEMORY, task #2753, D219 (6)): the Source's Trouble, which comes from the daemon's own word only. An older
// run's is not said: the agent has run since. "" when the detail cannot be read.
func (d *dash) agentMemory(ctx context.Context, s Session) string {
	det, err := d.src.SessionDetail(ctx, s.Harness, s.ID)
	if err != nil || len(det.Executions) == 0 {
		return ""
	}
	newest := det.Executions[0]
	for _, e := range det.Executions[1:] {
		if e.Started.After(newest.Started) {
			newest = e
		}
	}
	t, _ := d.transcriptText(newest.Trouble, maxStopRunes)
	return t
}

// agentWorkFrom builds the blocks from the model: the answer and the steps of the newest run, and the changes of the whole session.
func (d *dash) agentWorkFrom(l i18n.Lang, m TranscriptModel, dir string) *agentWork {
	run := m.Runs[len(m.Runs)-1]
	w := &agentWork{Started: run.Started, Open: run.Ended.IsZero() && run.State == ""}
	for i := len(run.Items) - 1; i >= 0; i-- {
		if it := run.Items[i]; it.Kind == ItemProse && strings.TrimSpace(it.Text) != "" {
			w.Answer = d.agentAnswer(it.Text)
			break
		}
	}
	if !run.Bootstrap && strings.TrimSpace(run.Prompt) != "" { // the newest run's words only: an older run's were another job
		w.Asked = d.agentAnswer(run.Prompt)
	}
	for _, r := range m.Runs {
		if !r.Bootstrap && strings.TrimSpace(r.Prompt) != "" {
			w.First, w.FirstAt = d.agentAnswer(r.Prompt), r.Started
			break
		}
	}
	now, known := time.Now(), !m.Partial
	if d.now != nil {
		now = d.now()
	}
	for i := len(m.Runs) - 1; i >= 0; i-- { // AGENT-WIDE item 3: newest first
		if m.Runs[i].Bootstrap {
			continue
		}
		row, ms := d.agentRunOf(l, m.Runs[i], i == len(m.Runs)-1, now)
		if ms < 0 {
			known = false
		} else {
			w.WorkedMS += ms
		}
		if len(w.Runs) < agentMaxRuns {
			w.Runs = append(w.Runs, row)
		}
	}
	if len(w.Runs) > 1 {
		w.Earlier = w.Runs[1:]
	}
	if !known {
		w.WorkedMS = 0
	}
	if m.SessionCostUSD > 0 && m.SessionCostUSD < 1e6 {
		w.CostUSD = m.SessionCostUSD
	}
	w.Steps, w.Calls = d.agentSteps(l, run.Items)
	if w.Open && len(run.Items) > 0 {
		if last := run.Items[len(run.Items)-1]; last.Kind == ItemTool {
			w.Now = agentNowOf(l, last.Tool)
		}
	}
	for i, c := range m.Changes {
		if i == agentMaxChanges {
			w.ChangesMore += len(m.Changes) - i
			break
		}
		rel := agentRelPath(c.Path, dir)
		p, _ := d.transcriptText(rel, agentPathRunes)
		w.Changes = append(w.Changes, agentChange{Path: p, Value: changeValue(c), rel: rel})
	}
	w.ChangesMore += clampInt(m.ChangesMore, 0, 1<<20)
	return w
}

// agentAnswer is the agent's own last answer in a few lines: cleaned, redacted, cut at agentAnswerLines lines and agentAnswerRunes runes.
func (d *dash) agentAnswer(s string) string {
	t, _ := d.transcriptText(s, 4*agentAnswerRunes)
	var lines []string
	for _, l := range strings.Split(t, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	cut := len(lines) > agentAnswerLines
	if cut {
		lines = lines[:agentAnswerLines]
	}
	out := strings.Join(lines, " ") // one paragraph: the page keeps no line breaks of an agent
	if r := []rune(out); len(r) > agentAnswerRunes {
		out, cut = string(r[:agentAnswerRunes]), true
	}
	if cut {
		out = strings.TrimRight(out, " ") + "…"
	}
	return out
}

// agentSteps sums the main thread's tool calls of a run into rows, in the order each kind first appears: the files read, each file changed, the commands run (and how many
// failed), the helpers, the other tools. Value is the time the calls took when the model knows it for every one of them, else "".
func (d *dash) agentSteps(l i18n.Lang, items []TranscriptItem) ([]agentStep, int) {
	type acc struct {
		text        func() string
		n, fail     int
		ms          int64
		durKnown    bool
		paths       map[string]bool
		helperSteps int
	}
	var order []string
	accs := map[string]*acc{}
	get := func(key string, text func(a *acc) string) *acc {
		a, ok := accs[key]
		if !ok {
			a = &acc{durKnown: true, paths: map[string]bool{}}
			a.text = func() string { return text(a) }
			accs[key] = a
			order = append(order, key)
		}
		return a
	}
	for _, it := range items {
		var a *acc
		switch {
		case it.Kind == ItemSubagent:
			a = get("helper", func(a *acc) string {
				if a.n == 1 {
					return l.T("agent.step.helper", l.N("count.step", a.helperSteps))
				}
				return l.T("agent.step.helpers", a.n, l.N("count.step", a.helperSteps))
			})
			a.n++
			a.helperSteps += clampInt(it.Count, 0, 1<<20)
			a.durKnown = false
			continue
		case it.Kind != ItemTool:
			continue
		case it.Tool == "Read":
			a = get("read", func(a *acc) string {
				if len(a.paths) == 0 {
					return l.T("agent.step.read", l.N("count.file", a.n))
				}
				return l.T("agent.step.read", l.N("count.file", len(a.paths)))
			})
			if it.Path != "" {
				a.paths[it.Path] = true
			}
		case (it.Tool == "Edit" || it.Tool == "Write") && it.Path != "":
			name, _ := d.transcriptText(path.Base(it.Path), agentPathRunes)
			a = get("change:"+it.Path, func(*acc) string { return l.T("agent.step.changed", name) })
		case it.Tool == "Edit" || it.Tool == "Write":
			a = get("change:", func(a *acc) string { return l.T("agent.step.changed", l.N("count.file", a.n)) })
		case it.Tool == "Bash":
			a = get("bash", func(a *acc) string {
				s := l.T("agent.step.ran", l.N("count.command", a.n))
				if a.n == 1 {
					s = l.T("agent.step.ran1")
				}
				switch {
				case a.fail == 1 && a.n == 1:
					s += l.T("agent.step.failIt")
				case a.fail == 1:
					s += l.T("agent.step.failOne")
				case a.fail > 1:
					s += l.T("agent.step.failN", a.fail)
				}
				return s
			})
			if it.Outcome == OutcomeError {
				a.fail++
			}
		default:
			a = get("other", func(a *acc) string {
				if a.n == 1 {
					return l.T("agent.step.other1")
				}
				return l.T("agent.step.other", a.n)
			})
		}
		a.n++
		if it.HasDur && it.DurMS >= 0 {
			a.ms += it.DurMS
		} else {
			a.durKnown = false
		}
	}
	var out []agentStep
	calls := 0
	for _, k := range order {
		calls += accs[k].n
		if len(out) == agentMaxSteps {
			continue
		}
		a := accs[k]
		st := agentStep{Text: a.text()}
		if a.durKnown {
			st.Value = durWords(l, a.ms)
		}
		out = append(out, st)
	}
	return out, calls
}

// agentNowOf says what an open run does now from the tool of its last call, in a closed phrase.
func agentNowOf(l i18n.Lang, tool string) string {
	switch tool {
	case "Read":
		return l.T("agent.now.read")
	case "Edit", "Write":
		return l.T("agent.now.change")
	case "Bash":
		return l.T("agent.now.bash")
	}
	return ""
}

// agentRelPath shows a changed path below the agent's directory without that directory (/work/kindi/x.go is x.go); any other path stays as it is.
func agentRelPath(p, dir string) string {
	if pageDir.MatchString(dir) && strings.HasPrefix(p, dir+"/") && len(p) > len(dir)+1 {
		return p[len(dir)+1:]
	}
	return p
}

// changeValue is the counts of one changed file: "+24 −6" and, for a file only written whole, "+88" alone (WRITTEN-88): a whole-file write can replace a file that existed, whose old lines
// are then gone, and the model cannot know it, so "−0" would claim what is not known. "" when no call could be counted.
func changeValue(c FileChange) string {
	counted := c.Edits + c.Writes - clampInt(c.Unreadable, 0, 1<<20)
	switch {
	case counted <= 0:
		return ""
	}
	added := "+" + strconv.Itoa(clampInt(c.Added, 0, 1<<30))
	if c.Edits == 0 { // only written whole: what it took out is not known
		return added
	}
	return added + " −" + strconv.Itoa(clampInt(c.Removed, 0, 1<<30))
}

// durWords says a time the way the approved page does: "8 s", "2 min", "1 h 5 min".
func durWords(l i18n.Lang, ms int64) string {
	s := (ms + 500) / 1000
	switch {
	case s < 1:
		return l.T("dur.under")
	case s < 60:
		return l.T("dur.s", s)
	}
	m := (s + 30) / 60
	if m < 60 {
		return l.T("dur.min", m)
	}
	return l.T("dur.hmin", m/60, m%60)
}

// runWords is how long a run has worked, for the right of a row ("14 min", "1 h 5 min"): "" when the start is not known, is in the future, is under a minute ago (a page that says "0 min" says
// nothing) or is more than a day ago (a start that old is a stale reading, not a run), and the row keeps its word "Working" (HOME-MINUTES).
func runWords(l i18n.Lang, started, now time.Time) string {
	d := now.Sub(started)
	if started.IsZero() || d < time.Minute || d > 24*time.Hour {
		return ""
	}
	return durWords(l, d.Milliseconds())
}

// workingFor says how long an open run has worked: "Working for 14 minutes".
func workingFor(l i18n.Lang, started, now time.Time) string {
	if started.IsZero() || now.Before(started) {
		return l.T("agent.working")
	}
	m := int(now.Sub(started) / time.Minute)
	switch {
	case m < 1:
		return l.T("agent.workingLess")
	case m < 120:
		return l.T("agent.workingFor", l.N("count.minute", m))
	}
	return l.T("agent.workingFor", l.N("count.hour", m/60))
}

// agentCount is "1 file", "6 files".
func agentCount(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// agentWorkFromLast is the work of an agent of a stopped workspace, from the words read on the host: what it was asked (never the fixed bootstrap prompt) and what it said last, cleaned and cut as
// a session's are. nil when neither is left after cleaning.
func (d *dash) agentWorkFromLast(l AgentLast) *agentWork {
	w := &agentWork{}
	if strings.TrimSpace(l.Answer) != "" {
		w.Answer = d.agentAnswer(l.Answer)
	}
	if a := strings.TrimSpace(l.Asked); a != "" && !strings.HasPrefix(a, strings.TrimSpace(bootstrapPromptText)) {
		w.Asked = d.agentAnswer(a)
	}
	if w.Answer == "" && w.Asked == "" {
		return nil
	}
	return w
}
