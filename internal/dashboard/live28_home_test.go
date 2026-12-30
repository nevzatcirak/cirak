package dashboard

import (
	"context"
	"strings"
	"testing"
	"time"
)

// CONSOLE-LIVE-28 (task #2652) item 2: Home with nothing waiting.

func TestHomeWithNothingWaitingShowsTheLastFinishedAndTheAgentsThatAreThere(t *testing.T) {
	b := fitGet(quietHandler(), "/")
	for _, w := range []string{"Nothing waits for you", `id="h-last" class="home-h">Finished last`, `<time class="hrow-when" datetime="2026-12-28T20:00:00Z" data-loc="dt">2026-12-28</time>`, `id="h-idle" class="home-h">Ready to go on`,
		"Idle, its workspace is stopped, no run yet", `<script src="/dashboard-time.js">`} {
		if !strings.Contains(b, w) {
			t.Errorf("Home lacks %q", w)
		}
	}
	if strings.Contains(b, "Finished today") || strings.Contains(b, "Working now") || strings.Contains(b, "No agent has worked yet") {
		t.Error("Home says what is not so")
	}
	// the latest first, at most three
	if i, j := strings.Index(b, "Kindi"), strings.Index(b, "Sinan"); i < 0 || j < 0 || strings.Count(b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-idle"`)], `class="hrow"`) != 3 {
		t.Errorf("the earlier list is not the newest three")
	}
}

func TestHomeWithNoAgentAtAllSaysHowToStartFromChat(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	m := projectModel()
	m.Rows = []ProjectPageRow{projectRow("cirak")}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return now }, Projects: fakeProjectPages{m: m}})
	b := fitGet(h, "/")
	if !strings.Contains(b, `<p class="label home-none">No agent has worked yet. Start work from Chat:`) || strings.Contains(b, "Your agents") {
		t.Errorf("no sentence: %s", b)
	}
}

func TestHomeKeepsItsBusyShapeWhenSomethingWaits(t *testing.T) {
	b := fitGet(fitHandler(), "/") // the approved fixture: a request waits and Kindi works
	for _, gone := range []string{`id="h-earlier"`, `id="h-idle"`, "home-none"} {
		if strings.Contains(b, gone) {
			t.Errorf("a busy Home has %s", gone)
		}
	}
}

type countingOne struct {
	quietPages
	asked int
}

func (c *countingOne) ProjectPagesOf(ctx context.Context, name string) (ProjectPagesModel, error) {
	c.asked++
	return c.quietPages.ProjectPagesOf(ctx, name)
}

func homeOf(t *testing.T, p interface {
	ProjectPages(context.Context) (ProjectPagesModel, error)
}) string {
	t.Helper()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	return fitGet(NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return now }, Projects: p.(ProjectPagesSource)}), "/")
}

// The newest three of many, newest first, whatever order the source lists them in; a request that waits takes the quiet blocks away; no more than eight projects are asked.
func TestTheQuietHomeKeepsTheNewestThreeInOrderAndOnlyWhenNothingWaits(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	q := quietFixture(now)
	ws := q.one.Rows[0].Workspaces
	ws[0].Agents = []ProjectAgentRow{{Name: "popper", Directory: "/work/popper", Branch: "x", LastRun: now.Add(-9 * 24 * time.Hour)}, {Name: "sinan", Directory: "/work/sinan", Branch: "x", LastRun: now.Add(-3 * 24 * time.Hour)},
		{Name: "kindi", Directory: "/work/kindi", Branch: "x", LastRun: now.Add(-1 * 24 * time.Hour)}, {Name: "hopper", Directory: "/work/hopper", Branch: "x", LastRun: now.Add(-5 * 24 * time.Hour)}}
	b := homeOf(t, &countingOne{quietPages: q})
	e := b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-say"`)]
	if n := strings.Count(e, `class="hrow"`); n != 3 || strings.Contains(e, "Popper") || !(strings.Index(e, "Kindi") < strings.Index(e, "Sinan") && strings.Index(e, "Sinan") < strings.Index(e, "Hopper")) {
		t.Errorf("the earlier list: %d rows: %s", n, e)
	}
	q.list.Merges = []ProjectMergeAsk{{Project: "cirak", Request: "0123456789abcdef0123456789abcdef", Workspace: "main", Agent: "kindi", Title: "x", Head: "0123456789abcdef", Org: "o", Repo: "r", State: "pending",
		At: now.Add(-time.Minute).Format(time.RFC3339), Expires: now.Add(time.Hour).Format(time.RFC3339), PR: 1, Files: 1}}
	if b := homeOf(t, q); strings.Contains(b, `id="h-earlier"`) || strings.Contains(b, `id="h-idle"`) {
		t.Error("a Home with a request to merge shows the quiet blocks")
	}
	many := quietFixture(now)
	for i := 0; i < 11; i++ {
		many.list.Rows = append(many.list.Rows, projectRow("p"+string(rune('a'+i))))
	}
	c := &countingOne{quietPages: many}
	homeOf(t, c)
	if c.asked != maxHomeProjects {
		t.Errorf("%d projects were asked, want %d", c.asked, maxHomeProjects)
	}
}

// HOME-ACCOUNT (task #2659) item 4: the page of an agent in a stopped workspace says Stopped and has the workspace's Start, by the same rule as the workspace page.
func TestAStoppedAgentsPageSaysStoppedAndHasStart(t *testing.T) {
	h := quietHandler()
	for _, p := range []string{"/projects/cirak/main/kindi", "/projects/cirak/second/hopper"} {
		b := fitGet(h, p)
		if !strings.Contains(b, `<p class="agent-state">Stopped`) || strings.Contains(b, `<p class="agent-state">Idle`) {
			t.Errorf("%s: the line does not say Stopped", p)
		}
		if !strings.Contains(b, ">Start<") || !strings.Contains(b, `data-act="start"`) {
			t.Errorf("%s: no Start button: %s", p, b[strings.Index(b, "agent-acts"):][:300])
		}
	}
	m, _ := stoppedModel()
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Branch: "x"}}}}
	if b := liveGet(t, m, "/projects/cirak/main/kindi"); !strings.Contains(b, `<p class="agent-state">Idle`) {
		t.Error("an agent of a running workspace that does not work must say Idle")
	}
}

// HOME-ACCOUNT (task #2659) item 2: the quiet Home is the approved F-Home: one line on the server, the sentence for Chat made of a real project and agent (plain text, with a copy button), nothing waiting.
func TestQuietHomeHasTheStatusLineAndTheSentenceForChat(t *testing.T) {
	b := fitGet(quietHandler(), "/")
	for _, w := range []string{`<p class="home-status label">Server fine, 4 agents ready</p>`, `<h2 id="h-say" class="home-say-h">Start something from Chat</h2>`,
		`<p class="home-say-text">“In cirak, ask Kindi to tell you what is open in this project.”</p>`, `<button class="btn" type="button" id="copy" data-copy="In cirak, ask Kindi to tell you what is open in this project." hidden>Copy this sentence</button>`} {
		if !strings.Contains(b, w) {
			t.Errorf("Home lacks %q", w)
		}
	}
	if strings.Contains(b, "Last finished") || strings.Contains(b, "Your agents") {
		t.Error("the old block names are still there")
	}
}

func TestHomeStatusSaysWhenTheServerNeedsALook(t *testing.T) {
	d := &dash{dataNotice: func() []DataNotice { return []DataNotice{{Label: "Disk", Level: "warn", Text: "x"}} }, src: NullSource{}}
	if got := d.homeStatus(context.Background(), 3); got != "Server needs a look: see Server health" {
		t.Errorf("status = %q", got)
	}
	d = &dash{dataNotice: func() []DataNotice { return nil }, src: NullSource{}}
	for n, want := range map[int]string{0: "Server fine", 1: "Server fine, 1 agent ready", 5: "Server fine, 5 agents ready"} {
		if got := d.homeStatus(context.Background(), n); got != want {
			t.Errorf("%d agents: %q, want %q", n, got, want)
		}
	}
}

func TestADormantAgentIsStoppedToo(t *testing.T) {
	if b := liveGet(t, stoppedAgentModel("dormant", nil), "/projects/cirak/main/kindi"); !strings.Contains(b, `<p class="agent-state">Stopped`) {
		t.Error("an agent of a dormant workspace must say Stopped")
	}
}

func TestFinishedLastIsTheNewestThreeOfTodayAndEarlier(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	q := quietFixture(now)
	ws := q.one.Rows[0].Workspaces
	ws[0].Agents = []ProjectAgentRow{{Name: "popper", Directory: "/work/popper", Branch: "x", LastRun: now.Add(-30 * time.Minute)}, {Name: "sinan", Directory: "/work/sinan", Branch: "x", LastRun: now.Add(-3 * 24 * time.Hour)},
		{Name: "kindi", Directory: "/work/kindi", Branch: "x", LastRun: now.Add(-1 * 24 * time.Hour)}, {Name: "hopper", Directory: "/work/hopper", Branch: "x", LastRun: now.Add(-5 * 24 * time.Hour)}}
	b := homeOf(t, &countingOne{quietPages: q})
	if strings.Contains(b, "Finished today") {
		t.Error("a quiet Home has one list of what finished, not two")
	}
	e := b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-say"`)]
	if n := strings.Count(e, `class="hrow"`); n != 3 || strings.Contains(e, "Hopper") || !(strings.Index(e, "Popper") < strings.Index(e, "Kindi") && strings.Index(e, "Kindi") < strings.Index(e, "Sinan")) {
		t.Errorf("Finished last is not today's first, then the newest earlier, three in all: %s", e)
	}
}
