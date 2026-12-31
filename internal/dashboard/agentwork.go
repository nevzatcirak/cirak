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
	Asked       string // CONSOLE-FIT-6: the person's own words that started the newest run (never the fixed bootstrap prompt), cleaned and cut like the answer; "" when not read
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

// agentWorkOf reads the agent's work; a Source without the transcript model, a listing or a model that cannot be read gives nil, never an error.
func (d *dash) agentWorkOf(ctx context.Context, wsID string, a ProjectAgentRow) *agentWork {
	tms, ok := d.src.(TranscriptModelSource)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, requestBound)
	defer cancel()
	rows, err := d.src.Sessions(ctx)
	if err != nil {
		return nil
	}
	s, ok := agentSessionOf(rows, wsID, a.Name, a.Directory)
	if !ok {
		return nil
	}
	m, err := tms.TranscriptModel(ctx, s.Harness, s.ID)
	if err != nil || m.State != TranscriptOK || len(m.Runs) == 0 {
		return nil
	}
	w := d.agentWorkFrom(m, a.Directory)
	w.Title = s.Title
	w.Memory = d.agentMemory(ctx, s)
	return w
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
func (d *dash) agentWorkFrom(m TranscriptModel, dir string) *agentWork {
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
	w.Steps = d.agentSteps(run.Items)
	if w.Open && len(run.Items) > 0 {
		if last := run.Items[len(run.Items)-1]; last.Kind == ItemTool {
			w.Now = agentNowOf(last.Tool)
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
func (d *dash) agentSteps(items []TranscriptItem) []agentStep {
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
					return "A helper took " + agentCount(a.helperSteps, "step", "steps")
				}
				return strconv.Itoa(a.n) + " helpers took " + agentCount(a.helperSteps, "step", "steps")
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
					return "Read " + agentCount(a.n, "file", "files")
				}
				return "Read " + agentCount(len(a.paths), "file", "files")
			})
			if it.Path != "" {
				a.paths[it.Path] = true
			}
		case (it.Tool == "Edit" || it.Tool == "Write") && it.Path != "":
			name, _ := d.transcriptText(path.Base(it.Path), agentPathRunes)
			a = get("change:"+it.Path, func(*acc) string { return "Changed " + name })
		case it.Tool == "Edit" || it.Tool == "Write":
			a = get("change:", func(a *acc) string { return "Changed " + agentCount(a.n, "file", "files") })
		case it.Tool == "Bash":
			a = get("bash", func(a *acc) string {
				s := "Ran " + agentCount(a.n, "command", "commands")
				if a.n == 1 {
					s = "Ran a command"
				}
				switch {
				case a.fail == 1 && a.n == 1:
					s += ", it failed"
				case a.fail == 1:
					s += ", one failed"
				case a.fail > 1:
					s += ", " + strconv.Itoa(a.fail) + " failed"
				}
				return s
			})
			if it.Outcome == OutcomeError {
				a.fail++
			}
		default:
			a = get("other", func(a *acc) string {
				if a.n == 1 {
					return "Used one other tool"
				}
				return "Used " + strconv.Itoa(a.n) + " other tools"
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
	for _, k := range order {
		if len(out) == agentMaxSteps {
			break
		}
		a := accs[k]
		st := agentStep{Text: a.text()}
		if a.durKnown {
			st.Value = durWords(i18n.EN, a.ms)
		}
		out = append(out, st)
	}
	return out
}

// agentNowOf says what an open run does now from the tool of its last call, in a closed phrase.
func agentNowOf(tool string) string {
	switch tool {
	case "Read":
		return "Reading a file"
	case "Edit", "Write":
		return "Changing a file"
	case "Bash":
		return "Running a command"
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
func workingFor(started, now time.Time) string {
	if started.IsZero() || now.Before(started) {
		return "Working now"
	}
	m := int(now.Sub(started) / time.Minute)
	switch {
	case m < 1:
		return "Working for less than a minute"
	case m < 120:
		return "Working for " + agentCount(m, "minute", "minutes")
	}
	return "Working for " + agentCount(m/60, "hour", "hours")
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
