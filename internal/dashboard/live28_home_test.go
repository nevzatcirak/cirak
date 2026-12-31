package dashboard

import (
	"context"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"os"
	"strings"
	"testing"
	"time"
)

// CONSOLE-LIVE-28 (task #2652) item 2: Home with nothing waiting.

func TestHomeWithNothingWaitingShowsTheLastFinishedAndTheAgentsThatAreThere(t *testing.T) {
	b := fitGet(quietHandler(), "/")
	for _, w := range []string{"Nothing waits for you", `id="h-last" class="home-h">Finished last`, `<time class="hrow-when" datetime="2026-12-28T20:00:00Z" data-loc="day">28 Dec</time>`, `id="h-ready" class="home-h">Ready to go on`,
		`<span class="hrow-quiet">cirak, second</span></span><span class="hrow-when">Asleep</span>`, `<script src="/dashboard-time.js">`} {
		if !strings.Contains(b, w) {
			t.Errorf("Home lacks %q", w)
		}
	}
	if strings.Contains(b, "Finished today") || strings.Contains(b, "Working now") || strings.Contains(b, "No agent has worked yet") {
		t.Error("Home says what is not so")
	}
	// the latest first, at most three
	if i, j := strings.Index(b, "Kindi"), strings.Index(b, "Sinan"); i < 0 || j < 0 || strings.Count(b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-ready"`)], `class="hrow"`) != 3 {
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
	for _, gone := range []string{`id="h-last"`, `id="h-ready"`, "home-none"} {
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
	e := b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-ready"`)]
	if n := strings.Count(e, `class="hrow"`); n != 3 || strings.Contains(e, "Popper") || !(strings.Index(e, "Kindi") < strings.Index(e, "Sinan") && strings.Index(e, "Sinan") < strings.Index(e, "Hopper")) {
		t.Errorf("the earlier list: %d rows: %s", n, e)
	}
	q.list.Merges = []ProjectMergeAsk{{Project: "cirak", Request: "0123456789abcdef0123456789abcdef", Workspace: "main", Agent: "kindi", Title: "x", Head: "0123456789abcdef", Org: "o", Repo: "r", State: "pending",
		At: now.Add(-time.Minute).Format(time.RFC3339), Expires: now.Add(time.Hour).Format(time.RFC3339), PR: 1, Files: 1}}
	if b := homeOf(t, q); strings.Contains(b, `id="h-last"`) || strings.Contains(b, `id="h-ready"`) {
		t.Error("a Home with a request to merge shows the quiet blocks")
	}
	many := quietFixture(now)
	for i := 0; i < maxHomeProjects+4; i++ {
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
	if got := statusOf(d, 3); got != "Server needs a look: see Server health" {
		t.Errorf("status = %q", got)
	}
	// LANG-1b: the yellow square is the flag's, in every language (it used to read the English words)
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		ctx := withLang(context.Background(), string(l))
		got, fine := d.homeStatus(ctx, 3)
		if fine || !(homeView{Status: got, StatusFine: fine}).StatusWarn() {
			t.Errorf("%s: %q is a warning but is not flagged one", l, got)
		}
	}
	d = &dash{dataNotice: func() []DataNotice { return nil }, src: NullSource{}}
	for n, want := range map[int]string{0: "Server fine", 1: "Server fine, 1 agent ready", 5: "Server fine, 5 agents ready"} {
		if got := statusOf(d, n); got != want {
			t.Errorf("%d agents: %q, want %q", n, got, want)
		}
		for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
			if got, fine := d.homeStatus(withLang(context.Background(), string(l)), n); !fine || (homeView{Status: got, StatusFine: fine}).StatusWarn() {
				t.Errorf("%s, %d agents: %q is the plain line but is flagged a warning", l, n, got)
			}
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
	e := b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-ready"`)]
	if n := strings.Count(e, `class="hrow"`); n != 3 || strings.Contains(e, "Hopper") || !(strings.Index(e, "Popper") < strings.Index(e, "Kindi") && strings.Index(e, "Kindi") < strings.Index(e, "Sinan")) {
		t.Errorf("Finished last is not today's first, then the newest earlier, three in all: %s", e)
	}
}

// HOME-ACCOUNT addition (task #2683): the quiet Home beside the approved F-Home and F-Desktop.

func TestDayWordIsTodayYesterdayOrTheDate(t *testing.T) {
	now := time.Date(2026, 12, 30, 0, 5, 0, 0, time.UTC)
	for _, tc := range []struct {
		t    time.Time
		want string
	}{{now, "Today"}, {now.Add(-10 * time.Minute), "Yesterday"}, {now.Add(-24 * time.Hour), "Yesterday"}, {now.Add(-48 * time.Hour), "28 Dec"}, {time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC), "3 Jan"},
		{time.Date(2025, 12, 28, 9, 0, 0, 0, time.UTC), "28 Dec 2025"}} {
		if got := dayWord(i18n.EN, tc.t, now); got != tc.want {
			t.Errorf("dayWord(%v) = %q, want %q", tc.t, got, tc.want)
		}
	}
}

func TestWhatAnAgentDidIsItsLastFirstSentenceElseItsJob(t *testing.T) {
	for _, tc := range []struct {
		a    ProjectAgentRow
		want string
	}{
		{ProjectAgentRow{Last: &AgentLast{Answer: "\n## Done. I fixed the worker.\nSecond line"}, Title: "job"}, "Done."},
		{ProjectAgentRow{Last: &AgentLast{Answer: "Fixed the stuck worker, merged"}}, "Fixed the stuck worker, merged"},
		{ProjectAgentRow{Last: &AgentLast{Answer: "  \n "}, Title: "Test the sign-in"}, "Test the sign-in"},
		{ProjectAgentRow{Title: "Test the sign-in"}, "Test the sign-in"},
		{ProjectAgentRow{}, ""},
		{ProjectAgentRow{Last: &AgentLast{Answer: strings.Repeat("x", 200)}}, strings.Repeat("x", 80)},
	} {
		if got := (&dash{red: testRedactor()}).agentDid(tc.a, "p, main"); got != tc.want {
			t.Errorf("agentDid = %q, want %q", got, tc.want)
		}
	}
}

func TestTheQuietHomeIsTwoColumnsWithDaysAndTheReadyAgentsNotInTheListAbove(t *testing.T) {
	b := getAs(t, quietHandler(), "/", "Ada")
	l, r := strings.Index(b, `class="hq-left"`), strings.Index(b, `class="hq-right"`)
	if l < 0 || r < l || strings.Index(b, `id="h-main"`) < l || strings.Index(b, `id="h-main"`) > r || strings.Index(b, `id="h-say"`) > r || strings.Index(b, `id="h-last"`) < r {
		t.Error("the title and the Chat box are not the left column, the lists the right one")
	}
	if strings.Contains(b, "All projects") {
		t.Error("with a name at the top right, All projects is not there")
	}
	if b := fitGet(quietHandler(), "/"); !strings.Contains(b, "All projects") {
		t.Error("without a known name the old link stays")
	}
	last := b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-ready"`)]
	ready := b[strings.Index(b, `id="h-ready"`):]
	if k := strings.Index(ready, `class="home-table"`); k >= 0 { // the wide table (HOME-LIST) lists every agent on purpose; the boxes above it are what must not repeat
		ready = ready[:k]
	}
	if !strings.Contains(last, `datetime="2026-12-28T20:00:00Z" data-loc="day">28 Dec</time>`) || strings.Contains(last, ":00</time>") {
		t.Error("Finished last carries the day only")
	}
	for _, name := range []string{"Kindi", "Sinan", "Popper"} {
		if strings.Contains(ready, ">"+name+"<") {
			t.Errorf("%s is on the page twice", name)
		}
	}
	if !strings.Contains(ready, ">Hopper<") || !strings.Contains(ready, `<span class="hrow-quiet">cirak, second</span>`) || strings.Count(ready, `class="hrow"`) > 3 {
		t.Error("Ready to go on: not the agent that is left with its project and workspace")
	}
}

func TestReadyToGoOnIsAtMostThreeAndHasNoHeadingWhenNothingIsLeft(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	q := quietFixture(now)
	ws := q.one.Rows[0].Workspaces
	var as []ProjectAgentRow
	for _, n := range []string{"alpha", "bravo", "charlie", "delta", "echo"} {
		as = append(as, ProjectAgentRow{Name: n, Directory: "/work/" + n, Branch: "x"})
	}
	ws[0].Agents = as
	b := homeOf(t, &countingOne{quietPages: q})
	if n := strings.Count(b[strings.Index(b, `id="h-ready"`):], `class="hrow"`); n < 3 || n > 3 {
		t.Errorf("%d rows in Ready to go on, want 3", n)
	}
	ws[0].Agents = []ProjectAgentRow{{Name: "alpha", Directory: "/work/alpha", Branch: "x", LastRun: now.Add(-48 * time.Hour)}}
	ws[1].Agents = nil
	b = homeOf(t, &countingOne{quietPages: q})
	if strings.Contains(b, "h-ready") || !strings.Contains(b, "h-last") {
		t.Error("with every agent in Finished last there must be no Ready heading")
	}
}

func TestTheTimeScriptHasTheDayOnlyMode(t *testing.T) {
	js, err := os.ReadFile("assets/dashboard-time.js")
	if err != nil || !strings.Contains(string(js), "'day'") || !strings.Contains(string(js), "x[0].toUpperCase()+x.slice(1)") {
		t.Error("dashboard-time.js has no day-only mode that capitalises Today and Yesterday")
	}
}

// LANG-2 / WAITS-FOR-YOU (task #2688, D205): the heading is "One thing waits for you", "Two things wait for you", ... and the approved pages carry no old words.
func TestTheHeadingSaysWaitsForYouForEveryCount(t *testing.T) {
	want := []string{"Nothing waits for you", "One thing waits for you", "Two things wait for you", "Three things wait for you", "Four things wait for you", "Five things wait for you", "Six things wait for you",
		"Seven things wait for you", "Eight things wait for you", "Nine things wait for you", "10 things wait for you", "25 things wait for you"}
	for n, w := range map[int]string{0: want[0], 1: want[1], 2: want[2], 3: want[3], 4: want[4], 5: want[5], 6: want[6], 7: want[7], 8: want[8], 9: want[9], 10: want[10], 25: want[11]} {
		if got := homeHeading(i18n.EN, n); got != w {
			t.Errorf("homeHeading(%d) = %q, want %q", n, got, w)
		}
	}
}

func TestNoApprovedPageNorLabelKeepsTheOldYesWords(t *testing.T) {
	for _, f := range []string{"Main", "A-Desktop", "C-Dark"} {
		b, err := os.ReadFile("../../docs/design/console-v4/" + f + ".html")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "your yes") || !strings.Contains(string(b), "Two things wait for you") {
			t.Errorf("%s still has the old words, or lost its heading", f)
		}
	}
	src, err := os.ReadFile("shell.go")
	if err != nil {
		t.Fatal(err)
	}
	// LANG-1b: the label is the catalogue's (home.needs.aria), whose English is the approved "What waits for you"
	if forms, _ := i18n.Raw(i18n.EN, "home.needs.aria"); strings.Contains(string(src), "needs your yes") || !strings.Contains(string(src), `aria-label="{{t .Lang "home.needs.aria"}}"`) || len(forms) != 1 || forms[0] != "What waits for you" {
		t.Error("the list's label for screen readers keeps the old words")
	}
}
