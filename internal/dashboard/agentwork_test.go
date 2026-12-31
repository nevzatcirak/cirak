package dashboard

import (
	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// CONSOLE-FIT-2 (D190): an agent's page says what it did and what it changed, from the transcript model of its newest Claude session, and nothing that the model does not carry.

const fit2WS = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"

func fit2Session(id, root string, at time.Time) Session {
	return Session{Harness: "claudecode", ID: id, Title: "Try the sign-in with a real Keycloak and say what breaks", Root: root, State: "running", LastActivity: at}
}

func fit2Model() TranscriptModel {
	ms := func(it TranscriptItem, d int64) TranscriptItem { it.DurMS, it.HasDur = d, true; return it }
	failed := ms(tool("Bash", ""), 60000)
	failed.Outcome = OutcomeError
	var items []TranscriptItem
	items = append(items, prose("Looking at the sign-in first."))
	for _, f := range []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go", "a.go"} { // seven reads of six files
		items = append(items, ms(tool("Read", "/work/kindi/"+f), 1000))
	}
	items = append(items, ms(tool("Edit", "/work/kindi/internal/refusal.go"), 2000), prose("Sign-in works.\nA second person is refused, as it should be."),
		ms(tool("Bash", ""), 30000), failed, ms(tool("Bash", ""), 30000))
	old := trRunOf(1, prose("an older answer"), tool("Read", "/work/kindi/old.go"))
	run := TranscriptRun{ExecutionID: "exec-2", Started: v2Now.Add(-14*time.Minute - 20*time.Second), Items: items} // open: no turn_end
	return TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{old, run}, Changes: []FileChange{
		{Path: "/work/kindi/internal/refusal.go", Edits: 2, Added: 24, Removed: 6},
		{Path: "/work/kindi/internal/refusal_test.go", Writes: 1, Added: 88},
		{Path: "/work/kindi/x.go", Edits: 1, Unreadable: 1},
	}}
}

func fit2Source(m TranscriptModel, rows ...Session) *trSource {
	if rows == nil {
		rows = []Session{fit2Session("11111111-1111-4111-8111-111111111111", "/srv/state/"+fit2WS+"/work/kindi", v2Now)}
	}
	return &trSource{fakeSource: &fakeSource{rows: rows}, model: m}
}

func fit2Get(t *testing.T, src Source, m ProjectPagesModel, o Options, target string) string {
	t.Helper()
	o.Projects, o.Now = fakeProjectPages{m: m}, func() time.Time { return v2Now }
	w := httptest.NewRecorder()
	NewHandlerOptions(src, nil, o).ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	if w.Code != 200 {
		t.Fatalf("GET %s = %d", target, w.Code)
	}
	return w.Body.String()
}

func fit2Dash(t *testing.T) *dash {
	t.Helper()
	red, err := NewRedactor(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &dash{red: red}
}

func TestFit2WhatItDidIsTheAnswerAndTheStepsOfTheNewestRun(t *testing.T) {
	body := fit2Get(t, fit2Source(fit2Model()), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	for _, want := range []string{
		`<p class="agent-state">Working for 14 minutes</p>`, "Its job, from Chat", "<p>prompt 1</p>", // AGENT-WIDE item 2: the job is the first request
		"<p>Sign-in works. A second person is refused, as it should be.</p>",
		`<span class="hrow-text">Read 6 files</span><span class="hrow-when">7 s</span>`,
		`<span class="hrow-text">Changed refusal.go</span><span class="hrow-when">2 s</span>`,
		`<span class="hrow-text">Ran 3 commands, one failed</span><span class="hrow-when">2 min</span>`,
		`<p class="agent-now">Running a command</p>`,
		`<summary><span class="sname">What it did, 11 steps</span></summary>`, `<a class="srow" href="/projects/login-keycloak/main/kindi?tab=changes"><span class="sname">Changes</span><span class="sval">3 files</span></a>`, // AGENT-PAGE: a row and a count, no tabs
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{"Looking at the sign-in first", "old.go", "&#43;24", `<p class="agent-state">Working now`} { // AGENT-WIDE item 3: the older run's answer is its row's line
		if strings.Contains(body, bad) {
			t.Errorf("the page shows %q", bad)
		}
	}
}

func TestFit2TheChangesTabListsTheFilesWithTheirCountsAndNoDiff(t *testing.T) {
	body := fit2Get(t, fit2Source(fit2Model()), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	for _, want := range []string{
		`<span class="hrow-text">internal/refusal.go</span><span class="hrow-when">&#43;24 −6</span>`,
		`<span class="hrow-text">internal/refusal_test.go</span><span class="hrow-when">&#43;88</span>`,
		`<span class="hrow-text">x.go</span></li>`, // an edit that could not be counted has no counts, never "+0 −0"
		`<h1 id="h-main" class="agent-big">Kindi changed 3 files</h1>`, `<p class="back"><a href="/projects/login-keycloak/main/kindi">Kindi</a></p>`,
		`<p class="agent-sum">Sign-in works. A second person is refused, as it should be.</p>`, // CONSOLE-FIT-3: C-Changes has the agent's own summary under the title
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the changes tab lacks %q", want)
		}
	}
	for _, bad := range []string{"Read 6 files", "Its job, from Chat", "+0", "&#43;0", "Working for", "data-act=", "dashboard-wsactions.js", "dashboard-merge.js"} {
		if strings.Contains(body, bad) {
			t.Errorf("the changes tab shows %q", bad)
		}
	}
	// a session that changed nothing has no tab, and ?tab=changes gives What it did
	m := fit2Model()
	m.Changes = nil
	plain := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	if strings.Contains(plain, "Changes,") || strings.Contains(plain, "?tab=changes") || !strings.Contains(plain, "Read 6 files") {
		t.Error("a tab of no changes")
	}
}

func TestFit2OnlyTheAgentsOwnListedClaudeSessionIsRead(t *testing.T) {
	root := "/srv/state/" + fit2WS + "/work/kindi"
	for name, s := range map[string]Session{
		"another agent":     fit2Session("a", "/srv/state/"+fit2WS+"/work/popper", v2Now),
		"another workspace": fit2Session("b", "/srv/state/ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/work/kindi", v2Now),
		"a longer name":     fit2Session("c", "/srv/state/x"+fit2WS+"/work/kindi2", v2Now),
		"below the agent":   fit2Session("d", root+"/sub", v2Now),
		"not clean":         fit2Session("e", "/srv/state/x/../"+fit2WS+"/work/kindi", v2Now),
		"a double slash":    fit2Session("e2", "/srv/state//"+fit2WS+"/work/kindi", v2Now),
		"relative":          fit2Session("f", fit2WS+"/work/kindi", v2Now),
		"archived":          func() Session { s := fit2Session("g", root, v2Now); s.Archived = true; return s }(),
		"opencode":          func() Session { s := fit2Session("h", root, v2Now); s.Harness = "opencode"; return s }(),
	} {
		body := fit2Get(t, fit2Source(fit2Model(), s), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
		if strings.Contains(body, "Read 6 files") || strings.Contains(body, "Working for") {
			t.Errorf("%s: its model is shown", name)
		}
	}
	// the newest of the agent's sessions is the one read; a model that is not ok shows nothing
	src := fit2Source(fit2Model(), fit2Session("old", root, v2Now.Add(-time.Hour)), fit2Session("new", root, v2Now), fit2Session("older", root, v2Now.Add(-2*time.Hour)))
	if s, ok := agentSessionOf(src.rows, fit2WS, "kindi", "/work/kindi"); !ok || s.ID != "new" {
		t.Errorf("%v %v", s.ID, ok)
	}
	for _, st := range []string{TranscriptEmpty, TranscriptNotReadable, TranscriptTerminalTail} {
		m := fit2Model()
		m.State = st
		if body := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi"); strings.Contains(body, "Read 6 files") {
			t.Errorf("%s: shown", st)
		}
	}
	// the one agent of a workspace made before agents works in /work itself
	if _, ok := agentSessionOf([]Session{fit2Session("l1", "/srv/state/"+fit2WS+"/work", v2Now)}, fit2WS, "kindi", "/work"); !ok {
		t.Error("a layout 1 workspace's session is not found")
	}
	if _, ok := agentSessionOf([]Session{fit2Session("l1", "/srv/state/"+fit2WS+"/work", v2Now)}, fit2WS, "kindi", "/work/kindi"); ok {
		t.Error("the workspace's root session is read as an agent's")
	}
	// a source without the model, or a workspace ID of another shape: the page as it was
	if body := fit2Get(t, NullSource{}, s4Agents(), Options{}, "/projects/login-keycloak/main/kindi"); strings.Contains(body, "agent-tabs") || !strings.Contains(body, "Working now") {
		t.Error("NullSource")
	}
	bad := s4Agents()
	bad.Rows[0].Workspaces[0].ID = "ws_short"
	if body := fit2Get(t, fit2Source(fit2Model()), bad, Options{}, "/projects/login-keycloak/main/kindi"); strings.Contains(body, "Read 6 files") {
		t.Error("a workspace ID of another shape is matched")
	}
}

func TestFit2TheJobIsTheSessionsTitleWhenTheRowHasNone(t *testing.T) {
	m := s4Agents()
	m.Rows[0].Workspaces[0].Agents[0].Title = ""
	tm := fit2Model()
	for i := range tm.Runs { // AGENT-WIDE item 2: the first request is the job; the title stands when no request is read
		tm.Runs[i].Prompt = ""
	}
	body := fit2Get(t, fit2Source(tm), m, Options{}, "/projects/login-keycloak/main/kindi")
	if !strings.Contains(body, "<p>Try the sign-in with a real Keycloak and say what breaks</p>") {
		t.Error("the session's title is not the job")
	}
}

func TestFit2TextOfAnAgentIsCleanedRedactedAndCut(t *testing.T) {
	m := fit2Model()
	long := strings.Repeat("word ", 100)
	m.Runs[1].Items = []TranscriptItem{prose("<b>bold</b>‮ x\x1b[31m mail me@example.com " + long), tool("Edit", "/work/kindi/<img src=x>.go")}
	m.Runs[1].Ended, m.Runs[1].State = v2Now, "completed"
	m.Changes = []FileChange{{Path: "/work/kindi/<script>.go", Edits: 1, Added: 1}}
	body := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	for _, bad := range []string{"<b>bold", "‮", "\x1b", "me@example.com", "<img src=x>", "Working for"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page shows %q", bad)
		}
	}
	for _, want := range []string{"&lt;b&gt;bold&lt;/b&gt;", "Changed &lt;img src=x&gt;.go", "…</p>", "Working now"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	w := fit2Dash(t)
	if a := w.agentAnswer("one\ntwo\nthree\nfour\nfive"); a != "one two three four…" {
		t.Errorf("%q", a)
	}
	if a := w.agentAnswer(long); len([]rune(a)) > agentAnswerRunes+1 || !strings.HasSuffix(a, "…") {
		t.Errorf("%d %q", len([]rune(a)), a)
	}
	if a := w.agentAnswer("short\n\n"); a != "short" {
		t.Errorf("%q", a)
	}
	ch := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	if strings.Contains(ch, "<script>.go") || !strings.Contains(ch, "&lt;script&gt;.go") {
		t.Error("a path is not escaped")
	}
}

func TestFit2StepsSayOnlyWhatTheModelCarries(t *testing.T) {
	d := fit2Dash(t)
	one := TranscriptItem{Kind: ItemTool, Tool: "Bash", Outcome: OutcomeError}
	helper := TranscriptItem{Kind: ItemSubagent, Count: 5}
	got, calls := d.agentSteps(i18n.EN, []TranscriptItem{one, tool("mcp__x__y", ""), tool("Grep", ""), helper, tool("Edit", ""), tool("Write", ""), tool("Read", "")})
	if calls != 7 { // AGENT-PAGE: "What it did, 7 steps": every call and every helper once
		t.Errorf("%d calls, want 7", calls)
	}
	want := []agentStep{{Text: "Ran a command, it failed"}, {Text: "Used 2 other tools"}, {Text: "A helper took 5 steps"}, {Text: "Changed 2 files"}, {Text: "Read 1 file"}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	// a time is shown only when every call of the row has one
	part, _ := d.agentSteps(i18n.EN, []TranscriptItem{{Kind: ItemTool, Tool: "Bash", DurMS: 5000, HasDur: true}, {Kind: ItemTool, Tool: "Bash"}})
	if len(part) != 1 || part[0].Value != "" || part[0].Text != "Ran 2 commands" {
		t.Errorf("%+v", part)
	}
	two, _ := d.agentSteps(i18n.EN, []TranscriptItem{{Kind: ItemTool, Tool: "Bash", Outcome: OutcomeError}, {Kind: ItemTool, Tool: "Bash", Outcome: OutcomeError}, {Kind: ItemTool, Tool: "Bash", Outcome: OutcomeDenied}})
	if two[0].Text != "Ran 3 commands, 2 failed" {
		t.Errorf("%+v", two)
	}
	var many []TranscriptItem
	for i := 0; i < 20; i++ {
		many = append(many, tool("Edit", "/work/kindi/f"+string(rune('a'+i))+".go"))
	}
	rows, calls := d.agentSteps(i18n.EN, many)
	if n := len(rows); n != agentMaxSteps || calls != 20 { // the rows stop at the bound, the count does not
		t.Errorf("%d rows, %d calls", n, calls)
	}
	// the steps and the answer are the newest run's: a run that ended says no "now"
	m := fit2Model()
	m.Runs[1].Ended, m.Runs[1].State = v2Now, "completed"
	if w := d.agentWorkFrom(i18n.EN, m, "/work/kindi"); w.Open || w.Now != "" {
		t.Errorf("%+v", w)
	}
}

func TestFit2WordsOfTimeAndCounts(t *testing.T) {
	for ms, want := range map[int64]string{0: "under a second", 499: "under a second", 500: "1 s", 8000: "8 s", 59400: "59 s", 59600: "1 min", 120000: "2 min", 3600000: "1 h 0 min", 3900000: "1 h 5 min"} {
		if got := durWords(i18n.EN, ms); got != want {
			t.Errorf("durWords(%d) = %q, want %q", ms, got, want)
		}
	}
	for d, want := range map[time.Duration]string{30 * time.Second: "Working for less than a minute", time.Minute: "Working for 1 minute", 14 * time.Minute: "Working for 14 minutes",
		119 * time.Minute: "Working for 119 minutes", 3 * time.Hour: "Working for 3 hours", -time.Minute: "Working now"} {
		if got := workingFor(i18n.EN, v2Now.Add(-d), v2Now); got != want {
			t.Errorf("workingFor(%v) = %q, want %q", d, got, want)
		}
	}
	if workingFor(i18n.EN, time.Time{}, v2Now) != "Working now" {
		t.Error("no start")
	}
	for _, c := range []struct {
		fc   FileChange
		want string
	}{{FileChange{Edits: 1, Added: 3, Removed: 1}, "+3 −1"}, {FileChange{Writes: 1, Added: 9}, "+9"}, {FileChange{Edits: 1, Writes: 1, Added: 9, Removed: 2}, "+9 −2"},
		{FileChange{Edits: 2, Unreadable: 2}, ""}, {FileChange{Edits: 2, Unreadable: 1, Added: 1}, "+1 −0"}} {
		if got := changeValue(c.fc); got != c.want {
			t.Errorf("%+v: %q, want %q", c.fc, got, c.want)
		}
	}
	if agentRelPath("/work/kindi/a/b.go", "/work/kindi") != "a/b.go" || agentRelPath("/work/other/b.go", "/work/kindi") != "/work/other/b.go" || agentRelPath("/work/kindi/", "/work/kindi") != "/work/kindi/" {
		t.Error("agentRelPath")
	}
}

// AGENT-PAGE item 2 (D212): the agent's page says "Stop the workspace", as many agents as it holds; it was "Stop Kindi" for the one agent of a workspace (FIT-2).
func TestFit2TheStopSaysItStopsTheWorkspace(t *testing.T) {
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true}}}}
	m := s4Agents()
	if body := fit2Get(t, NullSource{}, m, Options{Workspaces: ws}, "/projects/login-keycloak/main/kindi"); !strings.Contains(body, `data-running="0">Stop the workspace</button>`) {
		t.Error("a workspace of six agents: the Stop is not the workspace's")
	}
	m.Rows[0].Workspaces[0].Agents = m.Rows[0].Workspaces[0].Agents[:1]
	body := fit2Get(t, NullSource{}, m, Options{Workspaces: ws}, "/projects/login-keycloak/main/kindi")
	if !strings.Contains(body, `>Stop the workspace</button>`) || strings.Contains(body, "Stop Kindi") || !strings.Contains(body, `<footer class="agent-acts">`) {
		t.Error("the one agent of a workspace: not Stop the workspace")
	}
	// the project page's Stop of the same workspace stays "Stop"
	if p := fit2Get(t, NullSource{}, m, Options{Workspaces: ws}, "/projects/login-keycloak"); strings.Contains(p, "Stop Kindi") || strings.Contains(p, "Stop the workspace") {
		t.Error("the project page says Stop Kindi")
	}
	// no button and no editor: no footer
	if p := fit2Get(t, NullSource{}, m, Options{}, "/projects/login-keycloak/main/kindi"); strings.Contains(p, "agent-acts") {
		t.Error("an empty footer")
	}
}

// FIX-2665 (R2665-A P3-1): the words read on the host are cleaned, redacted and cut by the page; the raw text never reaches it, and the fixed bootstrap prompt is not "what it was asked".
func TestTheLastWordsOfAStoppedAgentAreCleanedRedactedAndCut(t *testing.T) {
	d := fit2Dash(t)
	long := strings.Repeat("word ", 400)
	w := d.agentWorkFromLast(AgentLast{Asked: "write to bob@example.com\x1b[31m now\x00", Answer: "line1\n\n  line2\nline3\nline4\nline5\nline6"})
	if w == nil {
		t.Fatal("no work")
	}
	for _, bad := range []string{"bob@example.com", "\x1b", "\x00", "\n"} {
		if strings.Contains(w.Asked, bad) || strings.Contains(w.Answer, bad) {
			t.Errorf("%q survived: asked %q answer %q", bad, w.Asked, w.Answer)
		}
	}
	if !strings.HasSuffix(w.Answer, "…") || strings.Contains(w.Answer, "line5") {
		t.Errorf("not cut at the lines: %q", w.Answer)
	}
	if lw := d.agentWorkFromLast(AgentLast{Answer: long}); lw == nil || len([]rune(lw.Answer)) > agentAnswerRunes+1 || !strings.HasSuffix(lw.Answer, "…") {
		t.Errorf("not cut at the runes")
	}
	if bw := d.agentWorkFromLast(AgentLast{Asked: bootstrapPromptText + " and more", Answer: ""}); bw != nil {
		t.Errorf("the bootstrap prompt was shown as a question: %+v", bw)
	}
	if nw := d.agentWorkFromLast(AgentLast{Asked: " \n ", Answer: "\n"}); nw != nil {
		t.Errorf("blank words gave work: %+v", nw)
	}
}
