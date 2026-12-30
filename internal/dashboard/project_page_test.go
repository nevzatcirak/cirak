package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// PROJECT-PAGE (task #2722, D213, G-Project): who works where and on what. A workspace says its state in words and has one button; each agent has its face, kind of work, its job
// (or "No job yet") and when; an old name has its letter and "Agent". Below, "Clean up" with the agents that have not worked for 7 days (no row when none) and the archived agents.

var gpNow = time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)

func gpModel() ProjectPagesModel {
	m := projectModel()
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{
		{Name: "redesign-home", State: "running", ID: "ws_" + strings.Repeat("a", 26), Agents: []ProjectAgentRow{
			{Name: "kindi", Directory: "/work/kindi", Running: true, RunStarted: gpNow.Add(-14 * time.Minute), LastRun: gpNow, Title: "Checks the contact form for holes"},
			{Name: "nightingale", Directory: "/work/nightingale", LastRun: gpNow.Add(-3 * time.Hour), Title: "Made the first page faster"},
		}},
		{Name: "old-tests", State: "stopped", ID: "ws_" + strings.Repeat("b", 26), Agents: []ProjectAgentRow{
			{Name: "hopper", Directory: "/work/hopper", LastRun: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC), Title: "Fixed the menu on small phones"},
			{Name: "bir", Directory: "/work/bir", LastRun: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)},
			{Name: "iki", Directory: "/work/iki", LastRun: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
		}},
	}
	return m
}

func gpGet(t *testing.T, m ProjectPagesModel, lang string) string {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return gpNow }})
	req := httptest.NewRequest("GET", "/projects/api", nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("GET = %d", w.Code)
	}
	return w.Body.String()
}

func TestTheProjectPageSaysWhoWorksWhereAndOnWhat(t *testing.T) {
	b := gpGet(t, gpModel(), "")
	wantAll(t, "the project page", b,
		`<h2>redesign-home</h2><span class="label ws-state">Kindi works now</span>`,
		`<h2>old-tests</h2><span class="label ws-state">Asleep for 2 days</span>`,
		`<span class="sname">Kindi</span><span class="akind" lang="en">Security</span><span class="label">Checks the contact form for holes</span></span><span class="sval">14 min</span>`,
		`<span class="sname">Nightingale</span><span class="akind" lang="en">Pages and charts</span><span class="label">Made the first page faster</span></span><span class="sval">Today</span>`,
		`<span class="sname">Hopper</span><span class="akind" lang="en">Fixes</span><span class="label">Fixed the menu on small phones</span></span><span class="sval">28 Dec</span>`,
		`<span class="face face--letter" aria-hidden="true">B</span><span class="atext"><span class="sname">Bir</span><span class="akind">Agent</span><span class="label">No job yet</span></span><span class="sval">20 Dec</span>`,
		`<li><a class="srow pj-cleanup" href="/projects/api/cleanup"><span class="sname">Clean up</span><span class="sval">2 agents not used for 7 days</span></a></li>`,
	)
	// one button: the workspace's Start or Stop, not the editor beside it
	if strings.Contains(b, `class="ws-tools"><a class="btn"`) {
		t.Error("the workspace's head has a second button")
	}
	if strings.Contains(b, "Archived agents") {
		t.Error("an archived row without a count")
	}
}

func TestTheWorkspaceStateWordsAndTheCleanupCount(t *testing.T) {
	m := gpModel()
	m.Rows[0].Workspaces[0].Agents[1].Running = true
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="label ws-state">Kindi and Nightingale work now</span>`) {
		t.Error("two working agents are not named")
	}
	m = gpModel()
	ws := &m.Rows[0].Workspaces[0]
	ws.Agents = append(ws.Agents, ProjectAgentRow{Name: "hopper", Directory: "/work/hopper", Running: true}, ProjectAgentRow{Name: "turing", Directory: "/work/turing", Running: true})
	ws.Agents[1].Running = true
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="label ws-state">4 agents work now</span>`) {
		t.Error("four working agents are not counted")
	}
	ws.Agents = ws.Agents[:3]
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="label ws-state">3 agents work now</span>`) {
		t.Error("three working agents are not counted")
	}
	m = gpModel()
	m.Rows[0].Workspaces[0].Agents[0].Running = false
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="label ws-state">Awake, no agent works now</span>`) {
		t.Error("a running workspace with no work")
	}
	m = gpModel()
	m.Rows[0].Workspaces[1].Agents = m.Rows[0].Workspaces[1].Agents[:1]
	m.Rows[0].Workspaces[1].Agents[0].LastRun = gpNow.Add(-2 * time.Hour)
	b := gpGet(t, m, "")
	if !strings.Contains(b, `<span class="label ws-state">Asleep since today</span>`) {
		t.Error("asleep since today")
	}
	if strings.Contains(b, "pj-cleanup") {
		t.Error("a clean-up row with no agent to clean up")
	}
	m.Rows[0].Workspaces[1].Agents[0].LastRun = time.Time{}
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="label ws-state">Asleep</span>`) || !strings.Contains(b, `<span class="sval">No run yet</span>`) {
		t.Error("asleep with no run known")
	}
	m = gpModel()
	m.Rows[0].Workspaces[1].Agents[1].LastRun = gpNow.Add(-7*24*time.Hour + time.Minute) // under 7 days
	m.Rows[0].Workspaces[1].Agents = append(m.Rows[0].Workspaces[1].Agents, ProjectAgentRow{Name: "old", Directory: "/work", LastRun: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="sval">1 agent not used for 7 days</span>`) {
		t.Error("the count counts an agent under 7 days or one that cannot be archived")
	}
	m = gpModel() // the newest run of any agent counts, not the first agent's; a dormant workspace sleeps too
	old := &m.Rows[0].Workspaces[1]
	old.Agents[0], old.Agents[2] = old.Agents[2], old.Agents[0]
	old.State = "dormant"
	if b := gpGet(t, m, ""); !strings.Contains(b, `<span class="label ws-state">Asleep for 2 days</span>`) {
		t.Error("a dormant workspace's sleep is not counted from its newest run")
	}
	m = gpModel()
	three := 3
	m.Rows[0].Archived = &three
	if b := gpGet(t, m, ""); !strings.Contains(b, `<li><div class="srow pj-archived"><span class="sname">Archived agents</span><span class="sval">3</span></div></li>`) {
		t.Error("the archived agents are not counted")
	}
}

func TestTheProjectPageInTurkish(t *testing.T) {
	m := gpModel()
	three := 3
	m.Rows[0].Archived = &three
	b := gpGet(t, m, "tr")
	wantAll(t, "the Turkish project page", b,
		`<span class="label ws-state">Kindi şimdi çalışıyor</span>`, `<span class="label ws-state">2 gündür uykuda</span>`,
		`<span class="sval">14 dk</span>`, `<span class="sval">Bugün</span>`, `<span class="sval">28 Ara</span>`,
		`<span class="sname">Bir</span><span class="akind">Ajan</span><span class="label">Henüz iş yok</span>`,
		`<span class="sname">Temizlik</span><span class="sval">7 gündür çalışmayan 2 ajan</span>`,
		`<span class="sname">Arşivlenen ajanlar</span><span class="sval">3</span>`)
	wantNone(t, "the Turkish project page", b, "works now", "Asleep for", "No job yet", "Clean up", "Archived agents", `<span class="akind">Agent</span>`)
}
