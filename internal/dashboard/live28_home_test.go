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
	for _, w := range []string{"Nothing needs your yes", `id="h-earlier" class="home-h">Last finished`, `<time class="hrow-when" datetime="2026-12-28T20:00:00Z" data-loc="dt">2026-12-28</time>`, `id="h-idle" class="home-h">Your agents`,
		"Idle, its workspace is stopped, no run yet", `<script src="/dashboard-time.js">`} {
		if !strings.Contains(b, w) {
			t.Errorf("Home lacks %q", w)
		}
	}
	if strings.Contains(b, "Finished today") || strings.Contains(b, "Working now") || strings.Contains(b, "No agent has worked yet") {
		t.Error("Home says what is not so")
	}
	// the latest first, at most three
	if i, j := strings.Index(b, "Kindi"), strings.Index(b, "Sinan"); i < 0 || j < 0 || strings.Count(b[strings.Index(b, `id="h-earlier"`):strings.Index(b, `id="h-idle"`)], `class="hrow"`) != 3 {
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
	e := b[strings.Index(b, `id="h-earlier"`):strings.Index(b, `id="h-idle"`)]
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
