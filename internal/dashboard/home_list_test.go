package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// HOME-LIST (task #2843, D234): on a wide screen Home is one table of every agent that is not archived.

var hlNow = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

func hlModel() ProjectPagesModel {
	m := ProjectPagesModel{}
	for _, p := range []struct {
		name string
		ws   []ProjectWorkspaceRow
	}{
		{"shop", []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{
			{Name: "hopper", Directory: "/work/hopper", Title: "Fix the cart total on the checkout page when a coupon is used", LastRun: hlNow.Add(-2 * time.Hour)},
			{Name: "kindi", Directory: "/work/kindi", Running: true, Title: "Test the sign-in", LastRun: hlNow.Add(-time.Hour)}}}}},
		{"portal", []ProjectWorkspaceRow{{Name: "main", State: "stopped", Agents: []ProjectAgentRow{
			{Name: "sinan", Directory: "/work/sinan", LastRun: hlNow.Add(-3 * time.Hour)}}}}},
	} {
		r := projectRow(p.name)
		r.Workspaces = p.ws
		m.Rows = append(m.Rows, r)
	}
	return m
}

func TestTheTableListsEveryAgentWorkingFirstThenWhatSleepsThenByTheLastChange(t *testing.T) {
	rows, total, filters, more, _ := homeTable(i18n.EN, hlModel(), hlNow, homeQuery{})
	var names []string
	for _, r := range rows {
		names = append(names, r.Name+"/"+r.State)
	}
	if got := strings.Join(names, " "); got != "Kindi/Working Sinan/Stopped Hopper/Finished" || total != 3 || more != "" {
		t.Errorf("rows %q total %d more %q", got, total, more)
	}
	if len(filters) != 3 || filters[0].Text != "All agents" || !filters[0].Current || filters[1].Text != "portal" || filters[2].Text != "shop" || filters[2].Href != "/?project=shop" {
		t.Errorf("filters %+v", filters)
	}
	if rows[2].Job != "Fix the cart total on the checkout page when a coupon is used" || rows[1].Job != "No job yet" || !rows[1].NoJob || rows[1].Kind != "Architecture" { // MERGE-2731 (#2968): the craft as a word, capital first, as beside the name elsewhere
		t.Errorf("job/kind: %+v %+v", rows[2], rows[1])
	}
	if rows[1].Work != "" {
		t.Errorf("the work cell says something that is not known: %q", rows[1].Work)
	}
}

func TestTheFilterIsByProjectAndAnUnknownProjectShowsAll(t *testing.T) {
	rows, total, filters, _, _ := homeTable(i18n.EN, hlModel(), hlNow, homeQuery{Project: "shop"})
	if total != 2 || len(rows) != 2 || rows[0].Project != "shop" || !filters[2].Current || filters[0].Current {
		t.Errorf("shop: %d %+v %+v", total, rows, filters)
	}
	for _, p := range []string{"nothing", "../etc", "", "SHOP", "shop%00"} {
		rows, total, filters, _, _ = homeTable(i18n.EN, hlModel(), hlNow, homeQuery{Project: p})
		if total != 3 || len(rows) != 3 || !filters[0].Current {
			t.Errorf("%q: %d", p, total)
		}
	}
}

func TestTheJobIsTheTitleCutAtAWordNeverMidWord(t *testing.T) {
	long := strings.Repeat("alpha beta gamma ", 12)
	if got := cutAtWord(strings.TrimSpace(long), 40); got != "alpha beta gamma alpha beta gamma…" && !strings.HasSuffix(got, "…") || strings.Contains(got, "alph…") {
		t.Errorf("%q", got)
	}
	for _, c := range []struct{ in, want string }{{"short", "short"}, {"aaaaaaaaaa bbbbbbbbbb", "aaaaaaaaaa…"}, {strings.Repeat("x", 100), strings.Repeat("x", 20) + "…"}} {
		if got := cutAtWord(c.in, 20); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTheTableShowsFiftyRowsThenShowAllWhichLiftsTheBound(t *testing.T) {
	m := ProjectPagesModel{}
	r := projectRow("shop")
	for w := 0; w < 3; w++ {
		ws := ProjectWorkspaceRow{Name: fmt.Sprintf("w%d", w), State: "running"}
		for i := 0; i < 24 && w*24+i < 70; i++ {
			ws.Agents = append(ws.Agents, ProjectAgentRow{Name: fmt.Sprintf("a%d", w*24+i), Directory: fmt.Sprintf("/work/a%d", w*24+i), LastRun: hlNow.Add(-time.Duration(w*24+i) * time.Minute)})
		}
		r.Workspaces = append(r.Workspaces, ws)
	}
	m.Rows = []ProjectPageRow{r}
	rows, total, _, more, text := homeTable(i18n.EN, m, hlNow, homeQuery{})
	if len(rows) != maxHomeRows || total != 70 || more != "/?all=1" || text != "Show all 70" {
		t.Errorf("%d %d %q %q", len(rows), total, more, text)
	}
	rows, total, _, more, _ = homeTable(i18n.EN, m, hlNow, homeQuery{All: true})
	if len(rows) != 70 || more != "" {
		t.Errorf("all: %d %q", len(rows), more)
	}
	// 200 made-up agents: the table is built from the model that is already there, with no read of its own
	big := ProjectPagesModel{}
	for p := 0; p < 10; p++ {
		pr := projectRow(fmt.Sprintf("proj%d", p))
		w := ProjectWorkspaceRow{Name: "main", State: "running"}
		for i := 0; i < 20; i++ {
			w.Agents = append(w.Agents, ProjectAgentRow{Name: fmt.Sprintf("a%d", i), Directory: fmt.Sprintf("/work/a%d", i), Title: "Do a thing nobody asked twice", LastRun: hlNow.Add(-time.Duration(i) * time.Minute)})
		}
		pr.Workspaces = []ProjectWorkspaceRow{w}
		big.Rows = append(big.Rows, pr)
	}
	start := time.Now()
	rows, total, _, _, _ = homeTable(i18n.EN, big, hlNow, homeQuery{})
	t.Logf("200 agents: %d rows of %d in %v", len(rows), total, time.Since(start))
	if total != 200 || len(rows) != maxHomeRows {
		t.Errorf("%d %d", total, len(rows))
	}
}

func hlHandler(m ProjectPagesModel) string {
	q := quietPages{list: m, one: m}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: q})
	return fitGet(h, "/")
}

func TestTheRenderedTableIsARealTableOfLinksInBothLanguagesAndEscapesWhatAgentsSay(t *testing.T) {
	m := hlModel()
	m.Rows[0].Workspaces[0].Agents[0].Title = `<script>alert(1)</script> & "x"`
	b := hlHandler(m)
	i := strings.Index(b, `class="home-table"`)
	if i < 0 {
		t.Fatal("no table")
	}
	tb := b[i:]
	if j := strings.Index(tb, "</section>"); j > 0 {
		tb = tb[:j]
	}
	for _, want := range []string{`<table class="ht">`, `<th scope="col">Agent</th>`, `<th scope="col">Project</th>`, `<th scope="col">Its job</th>`, `<th scope="col">State</th>`, `<th scope="col">Its work</th>`, `<th scope="col">When</th>`,
		`<th scope="row" class="ht-agent">`, `<a href="/projects/shop/main/kindi">Kindi</a>`, `aria-current="page"`, `<nav class="ht-filter" aria-label="Projects">`, `data-loc="day"`} {
		if !strings.Contains(tb, want) {
			t.Errorf("the table lacks %q", want)
		}
	}
	if strings.Contains(tb, "<script>") || strings.Contains(tb, "onclick") || strings.Contains(tb, "<button") {
		t.Errorf("the table holds markup an agent wrote or a control only a mouse can press:\n%s", tb)
	}
	if n := strings.Count(tb, "<tr>"); n != 4 { // the head row and three agents
		t.Errorf("%d rows", n)
	}
	// Turkish through the catalogue
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: quietPages{list: m, one: m}})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(langHeader, "tr")
	req.Header.Set(operatorHeader, "ada")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	r := w.Body.String()
	for _, want := range []string{`<th scope="col">Ajan</th>`, `<th scope="col">Proje</th>`, `<th scope="col">İşi</th>`, "Henüz bir iş yok", "Çalışıyor"} {
		if !strings.Contains(r, want) {
			t.Errorf("the Turkish table lacks %q", want)
		}
	}
	// no project, no agents: no table
	if b := hlHandler(ProjectPagesModel{}); strings.Contains(b, `class="home-table"`) {
		t.Error("an empty table")
	}
}

// the address: a project filters, an unknown one shows all, "all=1" lifts the bound
func TestTheAddressFiltersTheRenderedTable(t *testing.T) {
	q := quietPages{list: hlModel(), one: hlModel()}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: q})
	b := fitGet(h, "/?project=portal")
	tb := b[strings.Index(b, `class="home-table"`):]
	if strings.Contains(tb, "/projects/shop/") || !strings.Contains(tb, "/projects/portal/main/sinan") {
		t.Error("the filter by portal")
	}
	b = fitGet(h, "/?project=nothing")
	if tb := b[strings.Index(b, `class="home-table"`):]; !strings.Contains(tb, "/projects/shop/main/kindi") || !strings.Contains(tb, "/projects/portal/main/sinan") {
		t.Error("an unknown project does not show all")
	}
}

// The page with 200 made-up agents (10 projects of 20): how long it takes to draw Home, whole handler, table included.
func TestHomeWith200AgentsDrawsFastAndHoldsFiftyRows(t *testing.T) {
	big := ProjectPagesModel{}
	for p := 0; p < 10; p++ {
		pr := projectRow(fmt.Sprintf("proj%d", p))
		w := ProjectWorkspaceRow{Name: "main", State: "running"}
		for i := 0; i < 20; i++ {
			w.Agents = append(w.Agents, ProjectAgentRow{Name: fmt.Sprintf("a%d", i), Directory: fmt.Sprintf("/work/a%d", i), Title: "Do a thing nobody asked twice", LastRun: hlNow.Add(-time.Duration(i) * time.Minute)})
		}
		pr.Workspaces = []ProjectWorkspaceRow{w}
		big.Rows = append(big.Rows, pr)
	}
	big2 := quietPages{list: big, one: big}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: big2})
	start := time.Now()
	b := fitGet(h, "/")
	d := time.Since(start)
	t.Logf("Home with 200 agents: %v, %d bytes, %d rows", d, len(b), strings.Count(b, `class="ht-agent"`))
	if n := strings.Count(b, `class="ht-agent"`); n != maxHomeRows {
		t.Errorf("%d rows", n)
	}
	if d > 2*time.Second {
		t.Errorf("the page took %v", d)
	}
}

func TestAgentsOfTheSameRankGoByTheLastChangeAndOneProjectHasNoFilter(t *testing.T) {
	m := ProjectPagesModel{}
	r := projectRow("shop")
	r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{
		{Name: "alpha", Directory: "/work/alpha", LastRun: hlNow.Add(-5 * time.Hour)},
		{Name: "beta", Directory: "/work/beta", LastRun: hlNow.Add(-time.Hour)},
		{Name: "gamma", Directory: "/work/gamma"}}}}
	m.Rows = []ProjectPageRow{r}
	rows, _, filters, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
	var got []string
	for _, x := range rows {
		got = append(got, x.Name)
	}
	if strings.Join(got, " ") != "Beta Alpha Gamma" {
		t.Errorf("order %v: the newest change first, an agent that never ran last", got)
	}
	if filters != nil {
		t.Errorf("one project has nothing to choose: %+v", filters)
	}
}

// FIX-2859 (P2-1 of E's review #2862): one Home render reads the registry and the project pages ONCE, however many projects there are; the workspaces of the projects come in one call, never one
// whole-model build per project.
type rowsCounting struct {
	list, one ProjectPagesModel
	lists     int
	ones      int
	manys     int
	asked     []string
}

func (c *rowsCounting) ProjectPages(context.Context) (ProjectPagesModel, error) {
	c.lists++
	return c.list, nil
}
func (c *rowsCounting) ProjectPagesOf(context.Context, string) (ProjectPagesModel, error) {
	c.ones++
	return c.one, nil
}
func (c *rowsCounting) ProjectWorkspacesOf(_ context.Context, names []string) map[string][]ProjectWorkspaceRow {
	c.manys++
	c.asked = append(c.asked, names...)
	out := map[string][]ProjectWorkspaceRow{}
	for _, n := range names {
		out[n] = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Running: true}}}}
	}
	return out
}

func TestOneHomeRenderReadsTheProjectsOnceWhateverTheirNumber(t *testing.T) {
	list := ProjectPagesModel{Rows: []ProjectPageRow{projectRow("../bad"), projectRow("Bad Name")}} // first in the list: a bound alone would not keep them out
	for i := 0; i < maxHomeProjects+10; i++ {
		list.Rows = append(list.Rows, projectRow(fmt.Sprintf("proj%d", i)))
	}
	c := &rowsCounting{list: list}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: c})
	b := fitGet(h, "/")
	if c.lists != 1 || c.ones != 0 || c.manys != 1 {
		t.Errorf("per render: %d list reads, %d whole-model builds of one project, %d reads of the workspaces; want 1, 0, 1", c.lists, c.ones, c.manys)
	}
	if len(c.asked) != maxHomeProjects {
		t.Errorf("%d projects asked for, want the bound %d", len(c.asked), maxHomeProjects)
	}
	for _, n := range c.asked {
		if !projectName(n) {
			t.Errorf("a project named %q was asked for", n)
		}
	}
	if !strings.Contains(b, `class="home-table"`) {
		t.Error("no table")
	}
}

// a source without the one-call read keeps the old way (a project at a time, bounded), so a fake or an older source still draws Home
func TestASourceWithoutTheOneCallReadIsStillAskedAProjectAtATimeAndBounded(t *testing.T) {
	list := ProjectPagesModel{}
	for i := 0; i < maxHomeProjects+5; i++ {
		list.Rows = append(list.Rows, projectRow(fmt.Sprintf("proj%d", i)))
	}
	c := &countingOne{quietPages: quietPages{list: list, one: list}}
	NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: c})
	fitGet(NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: c}), "/")
	if c.asked != maxHomeProjects {
		t.Errorf("%d projects asked, want %d", c.asked, maxHomeProjects)
	}
}

// P3-3 of the review (mutant H8): a project row whose name is not a project name is never asked for and never listed in the filter or the table
func TestAProjectRowWithABadNameIsNeitherAskedForNorTabled(t *testing.T) {
	m := hlModel()
	bad := projectRow("../etc")
	bad.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "evil", Directory: "/work/evil", Running: true}}}}
	m.Rows = append(m.Rows, bad)
	rows, total, filters, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
	for _, r := range rows {
		if r.Name == "Evil" {
			t.Error("the agent of a badly named project is in the table")
		}
	}
	for _, f := range filters {
		if strings.Contains(f.Text, "..") || strings.Contains(f.Href, "etc") {
			t.Errorf("a filter for a bad project name: %+v", f)
		}
	}
	if total != 3 {
		t.Errorf("total %d, want 3", total)
	}
}

// FIX-2859-2 (E's mutant E6): a project whose row already carries its workspaces is not read again.
func TestAProjectThatAlreadyHasItsRowsIsNotReadAgain(t *testing.T) {
	list := ProjectPagesModel{Rows: []ProjectPageRow{projectRow("full"), projectRow("empty")}}
	list.Rows[0].Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi"}}}}
	c := &rowsCounting{list: list}
	fitGet(NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: c}), "/")
	if len(c.asked) != 1 || c.asked[0] != "empty" {
		t.Errorf("asked %v, want only the project without rows", c.asked)
	}
}

// ONTO-MAIN (#2933): RC29-EYES item 3 holds for the table's job cell as for "Finished last": a title that is a path is no job ("No job yet"); a sentence that holds or starts with one is.
func TestTheJobCellOfTheTableNeverShowsAPath(t *testing.T) {
	for title, want := range map[string]string{
		"/work/shannon":                 "No job yet",
		"~/src/app":                     "No job yet",
		"../cirak":                      "No job yet",
		`C:\work\shannon`:               "No job yet",
		"Fix /work/shannon/login.go":    "Fix /work/shannon/login.go",
		"/work/shannon fixed the login": "/work/shannon fixed the login",
		"Test the sign-in":              "Test the sign-in",
	} {
		m := ProjectPagesModel{}
		r := projectRow("portal")
		r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "shannon", Directory: "/work/shannon", Title: title}}}}
		m.Rows = append(m.Rows, r)
		rows, _, _, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
		if len(rows) != 1 || rows[0].Job != want || (want == "No job yet") != rows[0].NoJob {
			t.Errorf("title %q: %+v, want job %q", title, rows, want)
		}
	}
}

// LIVE-EYES-31 item 1 (#3040): at about 1010 px the Project column was so narrow that names broke inside a word while "Its job", "Its work" and "When" stood nearly empty. A project's name is one line (cut with an
// ellipsis past a bound, the full name in the title), the columns take what their words need, and the kind of work under an agent's name is one line.
func TestAProjectNameInTheTableNeverBreaksInsideAWord(t *testing.T) {
	b := hlHandler(hlModel())
	if !strings.Contains(b, `<td class="ht-proj" title="shop"><span class="ht-proj-n">shop</span></td>`) {
		t.Errorf("the project cell carries its full name in the title, and the name stands in an inner element that holds the bound")
	}
	css := mustAsset(t, "assets/dashboard.css")
	i := strings.Index(css, "/* HOME-LIST (D234)")
	j := strings.Index(css, "/* SETTINGS-FRAME")
	if i < 0 || j < i {
		t.Fatal("the table's rules are not where they were")
	}
	rules := css[i:j]
	// FIX-3052 (#3060, B's P2-1 of #3057): CSS 2.1 §17.5.2 leaves min-width and max-width on a table cell undefined (Firefox ignores them), so the bound sits on a block inside the cell, never on the cell
	open := strings.Index(rules, ".ht-proj-n {")
	if open < 0 {
		t.Fatal("the inner element of the project cell has no rule")
	}
	rule := rules[open : open+strings.Index(rules[open:], "}")]
	for _, want := range []string{"display: block", "max-width: 12rem", "overflow: hidden", "text-overflow: ellipsis", "white-space: nowrap"} {
		if !strings.Contains(rule, want) {
			t.Errorf("the rule of the project name lacks %q: %s", want, rule)
		}
	}
	if strings.Contains(rules, ".ht-proj {") || strings.Contains(rules, "td:nth-child(2)") {
		t.Error("a rule sits on the table cell of the project: a browser may ignore its max-width")
	}
	for _, want := range []string{"table-layout: auto", ".ht-kind { display: block; white-space: nowrap"} {
		if !strings.Contains(rules, want) {
			t.Errorf("the table's rules lack %q", want)
		}
	}
	if strings.Contains(rules, "table-layout: fixed") || strings.Contains(rules, "width: 10%") {
		t.Error("the columns are fixed percentages again: the Project column cannot take what its names need")
	}
}
