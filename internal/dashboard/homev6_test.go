package dashboard

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// V6-1 (D265): one source of state, asked by every page about the same made-up agents; Home as the drawing has it.

var v6Clock = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

func v6Model() ProjectPagesModel {
	pr := projectRow("web")
	pr.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{
		{Name: "turing", Directory: "/work/turing", Title: "Update the schema", Waiting: true, LastRun: v6Clock.Add(-5 * time.Minute)},
		{Name: "shannon", Directory: "/work/shannon", Title: "Send a notice", Running: true, RunStarted: v6Clock.Add(-14 * time.Minute), LastRun: v6Clock.Add(-time.Minute)},
		{Name: "lovelace", Directory: "/work/lovelace", Title: "Add the widget", LastRun: v6Clock.Add(-time.Hour)},
		{Name: "harezmi", Directory: "/work/harezmi", Title: "Sort the list", LastRun: v6Clock.Add(-30 * time.Hour)},
		{Name: "popper", Directory: "/work/popper"},
	}}}
	return ProjectPagesModel{Rows: []ProjectPageRow{pr}}
}

var v6Want = map[string]AgentStateKind{"turing": StateWaits, "shannon": StateWorks, "lovelace": StateFinished, "harezmi": StateSleeps, "popper": StateSleeps}

func v6Home(t *testing.T, src *fakeSource, m ProjectPagesModel) string {
	t.Helper()
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v6Clock }, Projects: quietPages{list: m, one: m}})
	return fitGet(h, "/")
}

func TestEveryPageAsksTheSameStateForTheSameAgents(t *testing.T) {
	m := v6Model()
	ws := m.Rows[0].Workspaces[0]
	d := &dash{now: func() time.Time { return v6Clock }}
	body := v6Home(t, &fakeSource{}, m)
	hrun, rest, ok := strings.Cut(body[strings.Index(body, `class="hm"`):], `<div class="hrest">`)
	if !ok {
		t.Fatalf("no lists: %s", body)
	}
	done, asleep, _ := strings.Cut(rest, `<details class="hsleep">`)
	for _, a := range ws.Agents {
		want := v6Want[a.Name]
		// 1. the function itself
		if got := stateOfAgent(i18n.EN, a, ws, false, v6Clock).Kind; got != want {
			t.Errorf("%s: stateOfAgent %s, want %s", a.Name, got, want)
		}
		// 2. the live map's JSON
		if got := d.liveAgentOf(context.Background(), "web", ws, a, false).Kind; got != string(want) {
			t.Errorf("%s: the JSON says %q, want %s", a.Name, got, want)
		}
		// 3. Home: the list of its state, and once
		name := displayName(a.Name)
		in := map[AgentStateKind]*string{StateWaits: &hrun, StateWorks: &hrun, StateFinished: &done, StateSleeps: &asleep}[want]
		if !strings.Contains(*in, "<b class=\"one\">"+name+"</b>") {
			t.Errorf("%s is not in the list of %s", name, want)
		}
		if n := strings.Count(body, "<b class=\"one\">"+name+"</b>"); n != 1 {
			t.Errorf("%s is %d rows, want one", name, n)
		}
		// 4. the word of the pages that are not redrawn
		switch want {
		case StateWaits:
			if w := agentStateWord(i18n.EN, a, ws, false); w != "Waiting for you" {
				t.Errorf("%s: the word is %q", a.Name, w)
			}
		case StateWorks:
			if w := agentStateWord(i18n.EN, a, ws, false); w != "Working" {
				t.Errorf("%s: the word is %q", a.Name, w)
			}
		}
	}
	if strings.Index(hrun, "Turing") > strings.Index(hrun, "Shannon") {
		t.Error("who waits for you is not first among those who work")
	}
	// the title is the answer
	if !strings.Contains(body, `<h1 id="h-main">1 agent works</h1>`) && !strings.Contains(body, "1 agent works") {
		t.Errorf("the title: %.300s", body)
	}
}

func TestTheStateFunctionHasFourStatesAndTheUnknownOneIsNotAGuess(t *testing.T) {
	l := i18n.EN
	at := time.Date(2026, 12, 31, 11, 29, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		in   AgentStateIn
		kind AgentStateKind
		word string
	}{
		"waits beats works":              {AgentStateIn{Waiting: true, Running: true}, StateWaits, "Waiting for you"},
		"works":                          {AgentStateIn{Running: true}, StateWorks, "Working"},
		"failed is finished, with why":   {AgentStateIn{Failed: true, Reason: "disk full", LastRun: v6Clock}, StateFinished, "Failed"},
		"finished today":                 {AgentStateIn{LastRun: v6Clock.Add(-time.Hour), EverWorked: true}, StateFinished, "Finished"},
		"an earlier day sleeps":          {AgentStateIn{LastRun: v6Clock.Add(-30 * time.Hour), EverWorked: true}, StateSleeps, "Asleep"},
		"a stopped workspace sleeps":     {AgentStateIn{LastRun: v6Clock.Add(-time.Hour), EverWorked: true, Stopped: true}, StateSleeps, "Asleep"},
		"never had a job is ready":       {AgentStateIn{}, StateSleeps, "Ready"},
		"unreadable beats everything":    {AgentStateIn{Waiting: true, Running: true, Unreadable: true, LastAnswer: at}, StateUnknown, "No answer since 11:29"},
		"unreadable with no last answer": {AgentStateIn{Unreadable: true}, StateUnknown, "No answer"},
	} {
		got := agentStateOf(l, c.in, v6Clock)
		if got.Kind != c.kind || got.Word != c.word {
			t.Errorf("%s: %s %q, want %s %q", name, got.Kind, got.Word, c.kind, c.word)
		}
	}
	if r := agentStateOf(l, AgentStateIn{Failed: true, Reason: "disk full"}, v6Clock).Reason; r != "disk full" {
		t.Errorf("the reason of a failure is lost: %q", r)
	}
	// a session of OpenCode is asked through the same function
	for state, want := range map[string]AgentStateKind{"running": StateWorks, "waiting_for_permission": StateWaits, "waiting_for_input": StateWaits, "failed": StateFinished, "unknown": StateUnknown} {
		if got := stateOfSession(l, sessionRow{State: state}, v6Clock, v6Clock).Kind; got != want {
			t.Errorf("session %s: %s, want %s", state, got, want)
		}
	}
	if got := stateOfSession(l, sessionRow{State: "waiting_for_input", Archived: true}, v6Clock, v6Clock).Kind; got == StateWaits {
		t.Error("an archived session is not asked about")
	}
}

func TestSessionsWithoutAProjectAndClaudeSessionsInATerminalHaveARow(t *testing.T) {
	src := &fakeSource{rows: []Session{
		{Harness: "opencode", ID: "ses_a", Title: "Fix the build", Root: "/srv/a/one", State: "running", LastActivity: v6Clock},
		{Harness: "claudecode", ID: "abcd", Title: "Write the docs", Root: "/srv/a/two", State: "running", LastActivity: v6Clock},
		{Harness: "opencode", ID: "ses_bad", Title: "Broke it", Root: "/srv/a/four", State: "unknown", LastActivity: v6Clock.Add(-time.Hour)},
		{Harness: "opencode", ID: "ses_w", Title: "Needs a yes", Root: "/srv/a/five", State: "waiting_for_permission", LastActivity: v6Clock},
		{Harness: "opencode", ID: "ses_old", Title: "Old one", Root: "/srv/a/three", State: "idle", LastActivity: v6Clock.Add(-72 * time.Hour)},
	}}
	b := v6Home(t, src, v6Model())
	for _, want := range []string{"no project", "in a terminal", `<span class="face" aria-hidden="true">O</span>`, `<span class="face" aria-hidden="true">C</span>`, "Fix the build", "Write the docs"} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	if !strings.Contains(b, "No answer since 11:00") {
		t.Error("a session the Bridge cannot read is not \"no answer since\" its last time")
	}
	if !strings.Contains(b, "agents work, one thing waits for you") {
		t.Errorf("the title does not say who works and what waits: %s", regexp.MustCompile(`<h1[^>]*>[^<]*`).FindString(b))
	}
	if strings.Contains(b, "Old one") {
		t.Error("a session nobody works on and that did not end today has a row")
	}
}

func TestAnAgentThatNeverHadAJobSaysSoAndOneWithAJobSaysIt(t *testing.T) {
	b := v6Home(t, &fakeSource{}, v6Model())
	if n := strings.Count(b, `>No job yet<`); n != 1 {
		t.Errorf("\"No job yet\" stands %d times, want once (the agent that never had a job)", n)
	}
	for _, job := range []string{"Update the schema", "Send a notice", "Add the widget", "Sort the list"} {
		if !strings.Contains(b, job) {
			t.Errorf("the job %q is not said", job)
		}
	}
}

func TestHomeIsFilledByTheServerAndTheListsAreBounded(t *testing.T) {
	pr := projectRow("big")
	w := ProjectWorkspaceRow{Name: "main", State: "running"}
	for i := 0; i < maxPageAgents; i++ {
		w.Agents = append(w.Agents, ProjectAgentRow{Name: fmt.Sprintf("a%02d", i), Directory: fmt.Sprintf("/work/a%02d", i), Title: "Do it", Running: true, RunStarted: v6Clock.Add(-time.Hour)})
	}
	pr.Workspaces = []ProjectWorkspaceRow{w}
	b := v6Home(t, &fakeSource{}, ProjectPagesModel{Rows: []ProjectPageRow{pr}})
	if n := strings.Count(b, `<a class="row run"`); n != v6MaxRows {
		t.Errorf("%d rows in the list of who works, want the bound %d", n, v6MaxRows)
	}
	if !strings.Contains(b, fmt.Sprintf("%d agents work", maxPageAgents)) || !strings.Contains(b, fmt.Sprintf("<span>%d</span>", maxPageAgents)) {
		t.Error("the count of the whole list is not said")
	}
}

func TestEmptyHomeSaysInOneSentenceHowToStart(t *testing.T) {
	b := v6Home(t, &fakeSource{}, ProjectPagesModel{})
	if !strings.Contains(b, "No agent yet. Start one from Chat.") {
		t.Error("the empty state has no sentence")
	}
}

// B's probe of #3192: an agent with a pending request of Chat (lovelace) or an open permission of its session (curie) reads "waits" on Home, on the live map, on the agent's page and in the list of the
// frame; before the fix the map said "finished" and the page said nothing of the request.
func TestAnAgentThatWaitsOnARequestOrAPermissionWaitsOnEveryPage(t *testing.T) {
	m := v6Model()
	m.Rows[0].Workspaces[0].Agents = append(m.Rows[0].Workspaces[0].Agents, ProjectAgentRow{Name: "curie", Directory: "/work/curie", Title: "Tidy the tests", Session: "ses_curie", LastRun: v6Clock.Add(-time.Hour)})
	for i := range m.Rows[0].Workspaces[0].Agents {
		if m.Rows[0].Workspaces[0].Agents[i].Name == "lovelace" {
			m.Rows[0].Workspaces[0].Agents[i].Session = "ses_love"
		}
	}
	ask := askAt("pending", "Add the widget")
	ask.Project, ask.Workspace, ask.Agent = "web", "main", "lovelace"
	ask.At, ask.Expires = v6Clock.Add(-time.Minute).Format(time.RFC3339), v6Clock.Add(29*time.Minute).Format(time.RFC3339)
	m.Merges = []ProjectMergeAsk{ask}
	src := &fakeSource{rows: []Session{{Harness: "claudecode", ID: "ses_curie", Title: "Tidy the tests", Root: "/work/curie", State: "waiting_for_permission", LastActivity: v6Clock}}}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v6Clock }, Projects: quietPages{list: m, one: m}, Live: agentLiveBoard("")})
	home := fitGet(h, "/")
	live := fitGet(h, liveRoute)
	for _, who := range []string{"lovelace", "curie"} {
		if !regexp.MustCompile(`"agent":"`+who+`"[^}]*?"kind":"waits"`).MatchString(live) && !regexp.MustCompile(`"kind":"waits"[^}]*?"agent":"`+who+`"`).MatchString(live) {
			if !strings.Contains(live, `"agent":"`+who+`"`) {
				t.Fatalf("%s is not on the map: %.400s", who, live)
			}
			i := strings.Index(live, `"agent":"`+who+`"`)
			seg := live[i:]
			if j := strings.Index(seg[1:], `"project"`); j > 0 {
				seg = seg[:j]
			}
			if !strings.Contains(seg, `"kind":"waits"`) || !strings.Contains(seg, `"waiting":true`) {
				t.Errorf("%s: the map does not say waits: %s", who, seg)
			}
		}
		if !strings.Contains(home[strings.Index(home, `class="hm"`):strings.Index(home, `<div class="hrest">`)], "<b class=\"one\">"+displayName(who)+"</b>") {
			t.Errorf("%s does not wait on Home", who)
		}
		page := fitGet(h, "/projects/web/main/"+who)
		if !strings.Contains(page, `<p class="agent-state">Waiting for you`) {
			t.Errorf("%s: the agent's page does not say it waits", who)
		}
	}
	if c := strings.Count(home, "2 things wait for you"); c == 0 && !strings.Contains(home, "wait") {
		t.Error("Home's title says nothing of who waits")
	}
}
