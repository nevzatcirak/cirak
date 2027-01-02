package dashboard

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// AGENT-WIDE (task #2844, D234, I-Agent-Desktop): from about 1000 px an agent's page stands beside the list of agents by project; its job is the FIRST request, with its day and time; "What it did"
// is one row for each run, newest first; "Its work" is G-Work's block; the facts stand at the right, and a fact that is not known is not shown. A phone keeps G-Agent's one column.

// wideModel is a session of kindi with the create bootstrap, a finished run with a closing answer and two changed files, a run that was stopped, a run whose end the record does not hold, and the
// open run of now.
func wideModel() TranscriptModel {
	at := func(m time.Duration) time.Time { return v2Now.Add(-m * time.Minute) }
	boot := TranscriptRun{ExecutionID: "exec-0", Bootstrap: true, Prompt: bootstrapPromptText, Started: at(300), Ended: at(299), State: "completed", Items: []TranscriptItem{prose("Ready.")}}
	first := TranscriptRun{ExecutionID: "exec-1", Prompt: "Tell the owner by email and Telegram.\nNo more than one an hour.", Started: at(240), Ended: at(231), State: "completed", Items: []TranscriptItem{
		tool("Edit", "/work/kindi/mail.go"), tool("Write", "/work/kindi/telegram.go"), tool("Edit", "/work/kindi/mail.go"), tool("Read", "/work/kindi/x.go"),
		prose("Built the messages: queue, summary, limit. All 212 tests pass. Nothing else changed.")}}
	stopped := TranscriptRun{ExecutionID: "exec-2", Prompt: "Go on.", Started: at(200), Ended: at(190), State: "interrupted"}
	lost := TranscriptRun{ExecutionID: "exec-3", Prompt: "And the summary <b>mail</b>.", Started: at(120), Items: []TranscriptItem{tool("Edit", "/work/kindi/sum.go")}}
	now := TranscriptRun{ExecutionID: "exec-4", Prompt: "Look after the restart.", Started: at(14), Items: []TranscriptItem{prose("Looking at the restart now.")}}
	return TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{boot, first, stopped, lost, now}, SessionCostUSD: 3.1}
}

// wideProjects is s4Agents with a second project, whose agents the list shows under its own name.
func wideProjects() ProjectPagesModel {
	m := s4Agents()
	shop := projectRow("shop")
	shop.Workspaces = []ProjectWorkspaceRow{{Name: "owner-mail", State: "stopped", ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Agents: []ProjectAgentRow{
		{Name: "popper", Directory: "/work/popper", LastRun: v2Now.Add(-time.Hour), Title: "Stopped at the limit"}}}}
	m.Rows = append(m.Rows, shop)
	m.Rows[0].Workspaces[0].Agents[0].RunStarted = v2Now.Add(-14 * time.Minute)
	return m
}

func wideGet(t *testing.T, m TranscriptModel, pm ProjectPagesModel) string {
	t.Helper()
	return fit2Get(t, fit2Source(m), pm, Options{}, "/projects/login-keycloak/main/kindi")
}

func TestTheAgentPageStandsBesideTheListOfAgentsByProject(t *testing.T) {
	b := wideGet(t, wideModel(), wideProjects())
	wantAll(t, "the frame of the agent's page", b,
		`<div class="aframe"><nav class="anav" aria-label="Agents">`,
		`<div role="group" aria-label="login-keycloak"><p class="anav-h" aria-hidden="true">login-keycloak</p>`,
		`<div role="group" aria-label="shop"><p class="anav-h" aria-hidden="true">shop</p>`,
		`<a href="/projects/login-keycloak/main/kindi" aria-current="page">`,
		`<a href="/projects/shop/owner-mail/popper">`,
		`<span class="anav-n">Kindi</span><span class="anav-l">Working, 14 min</span>`,
		`<span class="anav-n">Hopper</span><span class="anav-l">Fixed the stuck worker</span>`,
		`<span class="anav-n">Shannon</span><span class="anav-l">No job yet</span>`,
		`<span class="anav-n">Popper</span><span class="anav-l">Stopped at the limit</span>`,
		`</nav><div class="abody">`)
	if strings.Count(b, `aria-current="page"`) != 2 { // the open agent in the list, and Projects in the menu
		t.Errorf("aria-current = %d, want the agent and the menu's Projects", strings.Count(b, `aria-current="page"`))
	}
	if i, j := strings.Index(b, `class="anav"`), strings.Index(b, `<main id="content"`); i < 0 || j < i {
		t.Error("the list does not stand before the page")
	}
	same := wideProjects() // an agent of the same names in another project is not the open one
	same.Rows[1].Workspaces = append(same.Rows[1].Workspaces, ProjectWorkspaceRow{Name: "main", State: "running", ID: "ws_cccccccccccccccccccccccccc", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi"}}})
	if b := wideGet(t, wideModel(), same); strings.Count(b, `aria-current="page"`) != 2 || !strings.Contains(b, `<a href="/projects/shop/main/kindi">`) {
		t.Error("the agent of the same names in another project is marked as open")
	}
	many := wideProjects() // a project shows at most 12 agents, the open one always among them
	ag := many.Rows[0].Workspaces[0].Agents
	for i := 0; i < 15; i++ {
		ag = append([]ProjectAgentRow{{Name: "zz" + string(rune('a'+i)), Directory: "/work/zz" + string(rune('a'+i)), Running: true}}, ag...) // they work, so they stand before Kindi
	}
	many.Rows[0].Workspaces[0].Agents = ag
	b2 := wideGet(t, wideModel(), many)
	nav := b2[strings.Index(b2, `<nav class="anav"`):]
	nav = nav[:strings.Index(nav, "</nav>")]
	if n := strings.Count(nav, `<a href="/projects/login-keycloak/`); n != 13 || !strings.Contains(nav, `aria-current="page"`) {
		t.Errorf("the list holds %d agents of the project, want 12 and the open one", n)
	}
	wantAll(t, "the facts", b, `<dt>Project</dt><dd>login-keycloak</dd>`, `<dt>Workspace</dt><dd>main</dd>`) // LAYOUT-5: no line under the name
	wantNone(t, "the line under the name", b, `class="agent-in"`)
}

func TestTheJobIsTheFirstRequestWithItsDayAndTime(t *testing.T) {
	b := wideGet(t, wideModel(), wideProjects())
	first := v2Now.Add(-240 * time.Minute).UTC()
	wantAll(t, "the job", b, `<p class="label">Its job, from Chat, <time datetime="`+first.Format(time.RFC3339)+`" data-loc="dt">`+first.Format("2006-01-02 15:04 UTC")+`</time></p><p>Tell the owner by email and Telegram. No more than one an hour.</p>`)
	wantNone(t, "the job", b, `<p>Look after the restart.</p>`)
	wantAll(t, "the script that writes the times in the reader's zone", b, `<script src="/dashboard-time.js"></script>`)
}

func TestWhatItDidIsOneRowForEachRunNewestFirst(t *testing.T) {
	b := wideGet(t, wideModel(), wideProjects())
	at := func(m time.Duration) string {
		x := v2Now.Add(-m * time.Minute).UTC()
		return `<time datetime="` + x.Format(time.RFC3339) + `" data-loc="dt">` + x.Format("2006-01-02 15:04 UTC") + `</time>`
	}
	rows := []string{
		`<li><span class="arun-when">` + at(14) + `</span><span class="arun-what"><span class="arun-known">Working now</span></span><span class="arun-size">14 min</span></li>`,
		`<li><span class="arun-when">` + at(120) + `</span><span class="arun-what"><span class="arun-known">How it ended is not recorded.</span></span><span class="arun-size">1 file</span></li>`,
		`<li><span class="arun-when">` + at(200) + `</span><span class="arun-what"><span class="arun-known">It was stopped before it ended.</span></span><span class="arun-size">10 min</span></li>`,
		`<li><span class="arun-when">` + at(240) + `</span><span class="arun-what"><span class="arun-line">Built the messages: queue, summary, limit.</span></span><span class="arun-size">2 files, 9 min</span></li>`,
	}
	wantAll(t, "what it did", b, append([]string{`<section class="arun" aria-labelledby="h-runs"><h2 id="h-runs" class="agent-h">What it did</h2><ol class="arun-rows">`}, rows...)...)
	last := -1
	for _, r := range rows {
		i := strings.Index(b, r)
		if i < 0 {
			t.Fatalf("no row %q in\n%s", r, b)
		}
		if i < last {
			t.Errorf("the row %q is not after the newer one", r)
		}
		last = i
	}
	if strings.Count(b, `<li><span class="arun-when">`) != 4 {
		t.Errorf("rows = %d, want 4 (the create bootstrap is not a run of the job)", strings.Count(b, `<li><span class="arun-when">`))
	}
	wantNone(t, "what it did", withoutStory(b), "Ready.", "All 212 tests pass") // (the list of steps has the agent's own sentences: V6-2) only the first sentence of the closing answer
}

func TestARunsLineIsUntrustedText(t *testing.T) {
	m := wideModel()
	m.Runs[1].Items = append(m.Runs[1].Items, prose(`<a href="https://evil.example/x">Open</a> https://evil.example/y is done. Then more.`))
	b := wideGet(t, m, wideProjects())
	wantAll(t, "the line", b, `<span class="arun-line">&lt;a href=&#34;https://evil.example/x&#34;&gt;Open&lt;/a&gt; https://evil.example/y is done.</span>`)
	wantNone(t, "the line", b, `<a href="https://evil.example`, `href="https://evil.example/y"`)
	long := wideModel()
	long.Runs[1].Items = append(long.Runs[1].Items, prose(strings.Repeat("word ", 80)))
	b = wideGet(t, long, wideProjects())
	if i := strings.Index(b, `<span class="arun-line">`); i < 0 || !strings.Contains(b[i:i+260], "…</span>") {
		t.Error("a long line is not cut")
	}
}

func TestTheFactsShowOnlyWhatIsKnown(t *testing.T) {
	b := wideGet(t, wideModel(), wideProjects())
	wantAll(t, "the facts", b, `<aside class="agent-aside" aria-label="About Kindi">`,
		`<div><dt>State</dt><dd>Working for 14 minutes</dd></div>`,
		`<div><dt>Branch</dt><dd>cirak/kindi</dd></div>`,
		`<div><dt>Cost</dt><dd>$3.10 for this job</dd></div>`)
	wantNone(t, "the facts", b, "<dt>Model</dt>", "<dt>Worked</dt>") // a run whose end is not recorded: how long it worked is not known
	all := wideModel()
	all.Runs = append(all.Runs[:3], all.Runs[4]) // 9 min, 10 min and the 14 min of now
	wantAll(t, "the facts", wideGet(t, all, wideProjects()), `<div><dt>Worked</dt><dd>33 min</dd></div>`)
	m := wideModel()
	m.SessionCostUSD = 0
	m.Partial = true // older runs were left out: how long it worked is not known
	pm := wideProjects()
	pm.Rows[0].Workspaces[0].Agents[0].Branch = ""
	b = wideGet(t, m, pm)
	wantNone(t, "facts not known", b, "<dt>Branch</dt>", "<dt>Cost</dt>", "<dt>Worked</dt>")
	wantAll(t, "a known fact", b, `<div><dt>State</dt>`)
	all.Partial = true // the history was read in part: the older runs are not counted, so how long it worked is not known
	wantNone(t, "a history read in part", wideGet(t, all, wideProjects()), "<dt>Worked</dt>")
}

func TestItsWorkIsTheBlockOfGWorkWhenItIsKnown(t *testing.T) {
	pm := wideProjects()
	pm.Rows[0].Workspaces[0].Agents[0].Work = &AgentWork{Changed: true, Files: 2, Unpublished: 3}
	b := wideGet(t, wideModel(), pm)
	block := `<h2 class="agent-h">Its work</h2><p class="agent-work-is">2 files not committed, 3 commits not on GitHub</p>`
	if strings.Count(b, block) != 2 { // the phone's place under the rows and the wide page's at the right; CSS shows one
		t.Errorf("its work stands %d times, want the phone's and the wide one", strings.Count(b, block))
	}
	wantAll(t, "its work", b, `<section class="agent-work agent-work--phone">`, `<section class="agent-work agent-work--wide">`)
	pm.Rows[0].Workspaces[0].Agents[0].Work = &AgentWork{}
	wantAll(t, "nothing changed", wideGet(t, wideModel(), pm), `<p class="agent-work-is">It changed nothing.</p>`)
	pm.Rows[0].Workspaces[0].Agents[0].Work = nil
	wantNone(t, "work not known", wideGet(t, wideModel(), pm), "Its work")
}

func TestThePhoneKeepsTheOrderOfGAgent(t *testing.T) {
	pm := wideProjects()
	pm.Rows[0].Workspaces[0].Agents[0].Work = &AgentWork{Files: 1}
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true}}}}
	b := fit2Get(t, fit2Source(wideModel()), pm, Options{Workspaces: ws}, "/projects/login-keycloak/main/kindi")
	order := []string{`<header class="agent-head">`, `<footer class="agent-acts">`, `agent-work--phone`, `Its job, from Chat`, `What it said last`, `class="arun"`, `Why Kindi?`, `<aside class="agent-aside"`, `agent-work--wide`, `<dl class="agent-dl">`} // LAYOUT-3 (#3119): the actions stand in the head, at the right of the title, not at the end
	last := -1
	for _, o := range order {
		i := strings.Index(b, o)
		if i < last {
			t.Errorf("%q is out of G-Agent's order (at %d, before %d)", o, i, last)
		}
		last = i
	}
	css, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	c := string(css)
	wantAll(t, "the CSS of the frame", c,
		`.anav, .agent-work--wide, .arun { display: none; }`,
		`@media (min-width: 62.5rem) {`,
		`.aframe { display: grid;`,
		`.aframe .agent-work--phone, .aframe .agent-said, .aframe .agent-did, .aframe .agent-state, .aframe .agent-top .back { display: none; }`)
}

func TestTheWideAgentPageSpeaksTurkish(t *testing.T) {
	pm := wideProjects()
	pm.Rows[0].Workspaces[0].Agents[0].Work = &AgentWork{Files: 1}
	h := NewHandlerOptions(fit2Source(wideModel()), nil, Options{Projects: fakeProjectPages{m: pm}, Now: func() time.Time { return v2Now }})
	b := turkishGet(t, h, "/projects/login-keycloak/main/kindi")
	wantAll(t, "the Turkish page", b, `aria-label="Ajanlar"`, "Çalışıyor, 14 dk", "Henüz işi yok", "Bitmeden durduruldu.", "Nasıl bittiği kayıtlı değil.",
		"<dt>Durum</dt>", "<dt>Dal</dt>", "<dt>Maliyet</dt>", "bu iş için $3.10", `aria-label="Kindi hakkında"`, "Ne yaptı", "<dt>Proje</dt>", "<dt>Çalışma alanı</dt>", "<dt>Araç</dt>")
	wantNone(t, "the Turkish page", b, ">Agents<", `"Agents"`, "Working, ", "No job yet", "It was stopped", "is not recorded", "<dt>State</dt>", "<dt>Branch</dt>", "<dt>Worked</dt>", "<dt>Cost</dt>", "for this job", "About Kindi")
}

// the list is read once more only for a source that answers a project at a time; the open project is not read again
type wideCounting struct {
	fakeProjectPages
	one map[string]int
}

func (c *wideCounting) ProjectPagesOf(_ context.Context, name string) (ProjectPagesModel, error) {
	c.one[name]++
	for _, r := range c.m.Rows {
		if r.Name == name {
			return ProjectPagesModel{Rows: []ProjectPageRow{r}}, nil
		}
	}
	return ProjectPagesModel{}, nil
}

func (c *wideCounting) ProjectPages(context.Context) (ProjectPagesModel, error) {
	m := c.m
	m.Rows = append([]ProjectPageRow(nil), c.m.Rows...)
	for i := range m.Rows { // the list carries counts, no workspace
		m.Rows[i].Workspaces = nil
	}
	return m, nil
}

func TestTheListOfAgentsIsReadWithoutReadingTheOpenProjectTwice(t *testing.T) {
	src := &batchPages{m: wideProjects()}
	o := Options{Projects: src, Now: func() time.Time { return v2Now }}
	code, w, _ := getBody(t, NewHandlerOptions(fit2Source(wideModel()), nil, o), "/projects/login-keycloak/main/kindi")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	wantAll(t, "the list", w, `<a href="/projects/shop/owner-mail/popper">`, `<a href="/projects/login-keycloak/main/kindi" aria-current="page">`)
	if src.one != 1 || len(src.batches) != 1 || strings.Join(src.batches[0], ",") != "shop" { // the page's own project once; the frame asks the batch for the others
		t.Errorf("reads: one %d, batches %v; want the page's own once and one batch of [shop]", src.one, src.batches)
	}
}

// AGENT-WIDE item 5: Projects stands in the same frame, at the same width; no agent is marked as open there.
func TestProjectsStandInTheSameFrame(t *testing.T) {
	for _, target := range []string{"/projects", "/projects/login-keycloak"} {
		b := fit2Get(t, fit2Source(wideModel()), wideProjects(), Options{}, target)
		wantAll(t, target, b, `<div class="aframe"><nav class="anav" aria-label="Agents">`, `<a href="/projects/login-keycloak/main/kindi">`, `<a href="/projects/shop/owner-mail/popper">`, `</nav><div class="abody">`)
		if strings.Count(b, `aria-current="page"`) != 1 { // the menu's Projects only
			t.Errorf("%s: aria-current = %d, want the menu's only", target, strings.Count(b, `aria-current="page"`))
		}
	}
	src := &batchPages{m: wideProjects()}
	code, b, _ := getBody(t, NewHandlerOptions(fit2Source(wideModel()), nil, Options{Projects: src, Now: func() time.Time { return v2Now }}), "/projects/shop")
	if code != 200 {
		t.Fatalf("GET /projects/shop = %d", code)
	}
	wantAll(t, "a project's page", b, `<a href="/projects/login-keycloak/main/kindi">`)
	if src.one != 1 || len(src.batches) != 1 || strings.Join(src.batches[0], ",") != "login-keycloak" {
		t.Errorf("reads: one %d, batches %v; want the page's own once and one batch of [login-keycloak]", src.one, src.batches)
	}
}

// AGENT-WIDE item 5: History stands in the same frame as well.
func TestHistoryStandsInTheSameFrame(t *testing.T) {
	b := fit2Get(t, fit2Source(wideModel()), wideProjects(), Options{}, "/history")
	wantAll(t, "history", b, `<div class="aframe"><nav class="anav" aria-label="Agents">`, `<a href="/projects/login-keycloak/main/kindi">`, `<a href="/projects/shop/owner-mail/popper">`,
		`</nav><div class="abody">`+"\n"+`<main id="content" tabindex="-1" class="wrap v6">`)
	if strings.Count(b, `aria-current="page"`) != 1 {
		t.Errorf("history: aria-current = %d, want the menu's only", strings.Count(b, `aria-current="page"`))
	}
	if b := fit2Get(t, fit2Source(wideModel()), ProjectPagesModel{}, Options{}, "/history"); strings.Contains(b, `class="aframe"`) {
		t.Error("history without an agent has a frame")
	}
}

// FIX-3036 (E's P2-1 on #3036): "What it did" holds at most 20 rows: of 21 runs the 20 newest stand, newest first, and the oldest is absent.
func TestWhatItDidHoldsTheTwentyNewestRuns(t *testing.T) {
	m := TranscriptModel{State: TranscriptOK}
	for i := 1; i <= 21; i++ {
		start := v2Now.Add(-time.Duration(30-i) * time.Hour)
		m.Runs = append(m.Runs, TranscriptRun{ExecutionID: "exec-" + strconv.Itoa(i), Prompt: "job", Started: start, Ended: start.Add(time.Minute), State: "completed",
			Items: []TranscriptItem{prose("Run number " + strconv.Itoa(i) + " is done.")}})
	}
	b := wideGet(t, m, wideProjects())
	if n := strings.Count(b, `<li><span class="arun-when">`); n != 20 {
		t.Errorf("rows = %d, want 20", n)
	}
	wantNone(t, "the oldest run", b, "Run number 1 is done.")
	if i, j := strings.Index(b, "Run number 21 is done."), strings.Index(b, "Run number 2 is done."); i < 0 || j < 0 || i > j {
		t.Error("the rows are not the 20 newest, newest first")
	}
}

// batchPages answers the list (counts only) and the batch of workspaces, and counts both.
type batchPages struct {
	m          ProjectPagesModel
	lists, one int
	batches    [][]string
}

func (b *batchPages) ProjectPages(context.Context) (ProjectPagesModel, error) {
	b.lists++
	m := b.m
	m.Rows = append([]ProjectPageRow(nil), b.m.Rows...)
	for i := range m.Rows {
		m.Rows[i].Workspaces = nil
	}
	return m, nil
}

func (b *batchPages) ProjectPagesOf(_ context.Context, name string) (ProjectPagesModel, error) {
	b.one++
	for _, r := range b.m.Rows {
		if r.Name == name {
			return ProjectPagesModel{Rows: []ProjectPageRow{r}}, nil
		}
	}
	return ProjectPagesModel{}, nil
}

func (b *batchPages) ProjectWorkspacesOf(_ context.Context, names []string) map[string][]ProjectWorkspaceRow {
	b.batches = append(b.batches, append([]string(nil), names...))
	out := map[string][]ProjectWorkspaceRow{}
	for _, r := range b.m.Rows {
		for _, n := range names {
			if r.Name == n {
				out[n] = r.Workspaces
			}
		}
	}
	return out
}

// FIX-3036 (E's P2-2 on #3036): the frame stays in the page (the server cannot know the width), so it costs ONE bounded read: one batch call for at most maxFrameProjects projects, never a
// project at a time (a source without the batch shows the projects the page has read, and no other); and under 1000 px it is display:none, so that no screen reader meets it.
func TestTheFrameCostsOneBoundedReadAndAPhoneNeverMeetsIt(t *testing.T) {
	m := wideProjects()
	for i := 0; i < 30; i++ {
		r := projectRow("p" + strconv.Itoa(i))
		r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", ID: "ws_dddddddddddddddddddddddddd", Agents: []ProjectAgentRow{{Name: "popper", Directory: "/work/popper"}}}}
		m.Rows = append(m.Rows, r)
	}
	for _, target := range []string{"/projects/login-keycloak/main/kindi", "/projects", "/projects/shop", "/history", "/projects/p29/main/popper"} {
		src := &batchPages{m: m}
		code, b, _ := getBody(t, NewHandlerOptions(fit2Source(wideModel()), nil, Options{Projects: src, Now: func() time.Time { return v2Now }}), target)
		if code != 200 {
			t.Fatalf("GET %s = %d", target, code)
		}
		if len(src.batches) != 1 || len(src.batches[0]) > maxFrameProjects {
			t.Errorf("%s: batches %v, want one of at most %d projects", target, src.batches, maxFrameProjects)
		}
		if strings.HasPrefix(target, "/projects/") && src.one != 1 || !strings.HasPrefix(target, "/projects/") && src.one != 0 {
			t.Errorf("%s: %d reads of one project, want only the page's own", target, src.one)
		}
		if n := strings.Count(b, `<div role="group" aria-label=`); n > maxFrameProjects || n < maxFrameProjects {
			t.Errorf("%s: %d projects in the frame, want %d", target, n, maxFrameProjects)
		}
		if strings.HasSuffix(target, "/popper") && !strings.Contains(b, `<a href="/projects/p29/main/popper" aria-current="page">`) { // the open project keeps its place past the bound
			t.Errorf("%s: the open agent of the last project is not in the frame", target)
		}
	}
	whole := fit2Get(t, fit2Source(wideModel()), m, Options{}, "/projects/login-keycloak/main/kindi") // a source that gives the whole model with its rows: the list still holds 8 projects
	if n := strings.Count(whole, `<div role="group" aria-label=`); n != maxFrameProjects {
		t.Errorf("a whole model: %d projects in the frame, want %d", n, maxFrameProjects)
	}
	if maxFrameProjects > 8 {
		t.Errorf("maxFrameProjects = %d: the frame's read is bounded at 8 projects", maxFrameProjects)
	}
	// a source without the batch: the frame asks for no project the page has not read; it shows the ones it has
	one := &wideCounting{fakeProjectPages: fakeProjectPages{m: wideProjects()}, one: map[string]int{}}
	code, b, _ := getBody(t, NewHandlerOptions(fit2Source(wideModel()), nil, Options{Projects: one, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/kindi")
	if code != 200 || len(one.one) != 1 || one.one["login-keycloak"] != 1 || !strings.Contains(b, `<a href="/projects/login-keycloak/main/kindi" aria-current="page">`) || strings.Contains(b, `/projects/shop/owner-mail/popper`) {
		t.Errorf("a source without the batch: projects asked %v, want the page's own only", one.one)
	}
	// under 1000 px the frame is display:none (not only out of sight), and it is shown only inside the wide media query
	c := mustAsset(t, "assets/dashboard.css")
	hide, wide := strings.Index(c, `.anav, .agent-work--wide, .arun { display: none; }`), strings.Index(c, `@media (min-width: 62.5rem) {
  .aframe { display: grid;`)
	if hide < 0 || wide < hide || !strings.Contains(c[wide:], `  .anav { display: flex;`) || strings.Count(c, `.anav { display: flex;`) != 1 {
		t.Error("the frame is not display:none under 1000 px and shown only from 1000 px")
	}
}

// FIX-3036 (E's P3-1): a job title in the frame is text: escaped, never markup.
func TestTheFramesLinesAreText(t *testing.T) {
	pm := wideProjects()
	pm.Rows[1].Workspaces[0].Agents[0].Title = `<script>alert(1)</script> Pull request`
	b := wideGet(t, wideModel(), pm)
	nav := b[strings.Index(b, `<nav class="anav"`):]
	nav = nav[:strings.Index(nav, "</nav>")]
	if strings.Contains(nav, "<script>") || !strings.Contains(nav, "&lt;script&gt;alert(1)&lt;/script&gt; Pull request") {
		t.Errorf("the frame's line is not escaped text: %s", nav)
	}
}
