package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LAYOUT-1 (#3088, D248): buttons and the sheet.

func TestTheButtonsAreFortyFourPixelsHighWithTheCornerOfTheFieldsAndARedRemove(t *testing.T) {
	css := cssComment.ReplaceAllString(readCSS(t, embeddedCSS), "")
	rules := map[string]string{}
	for _, r := range flatRules(css) {
		rules[r.Sel] = r.Body
	}
	if !strings.Contains(rules[".btn"], "min-height: var(--hit)") || !strings.Contains(rules[".btn"], "border-radius: var(--space-2)") {
		t.Errorf(".btn: %s", rules[".btn"])
	}
	if !regexp.MustCompile(`--hit:\s*44px`).MatchString(css) || !regexp.MustCompile(`--space-2:\s*8px`).MatchString(css) {
		t.Error("--hit is not 44 px or --space-2 is not 8 px")
	}
	if !strings.Contains(rules[".btn--danger"], "color: var(--error)") || !strings.Contains(rules[".btn--plain, .btn--danger"], "background: none") {
		t.Errorf("red text for removing: %q / %q", rules[".btn--danger"], rules[".btn--plain, .btn--danger"])
	}
	if !strings.Contains(rules[".btn:active"], "border-color: var(--primary)") || !strings.Contains(rules[".btn--primary:active"], "var(--primary-active)") {
		t.Error("the pressed state is not clear")
	}
	if !strings.Contains(rules[".btn--primary"], "background: var(--primary)") {
		t.Error("the filled button is not filled")
	}
}

func TestAnythingThatTakesSomethingAwayIsRedTextAndNeverTheFilledButton(t *testing.T) {
	for file, id := range map[string]string{"projects_remove.go": `id="pr-go"`, "workspaces.go": `id="ws-remove"`, "archived.go": `id="arc-delete"`, "projects_publish.go": `id="pub-forget-`, "profiles.go": `data-delete=`} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`<button class="([^"]*)"[^>]*` + regexp.QuoteMeta(id)).FindStringSubmatch(string(b))
		if m == nil || m[1] != "btn btn--danger" {
			t.Errorf("%s %s: %v", file, id, m)
		}
	}
}

// a part of a page (a form, a list item, a footer; a section or a details once its forms are taken out, each form being a part of its own) has at most one filled button. The templates are read as
// text: the branches of one {{if}} ... {{else}} are alternatives, so the most of any one branch is what counts.
func TestAPartOfAPageHasAtMostOneFilledButton(t *testing.T) {
	entries, _ := os.ReadDir(".")
	filled := regexp.MustCompile(`class="[^"]*btn--primary[^"]*"`)
	form := regexp.MustCompile(`(?s)<form[ >].*?</form>`)
	join := regexp.MustCompile("`[ \\t]*\\+[^`\\n]*?\\+[ \\t]*`")
	most := func(p string) int {
		n := 0
		for _, branch := range strings.Split(p, "{{else") {
			if c := len(filled.FindAllString(branch, -1)); c > n {
				n = c
			}
		}
		return n
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(e.Name())
		// B's P3-1 of #3096: a template split by "` + expr + `" is one template: the joins are taken out before the raw strings are read
		b = join.ReplaceAll(b, []byte("\n"))
		for _, m := range regexp.MustCompile("(?s)`[^`]*`").FindAll(b, -1) {
			for _, tag := range []string{"form", "li", "footer", "section", "details"} {
				for _, p := range regexp.MustCompile(`(?s)<`+tag+`[ >].*?</`+tag+`>`).FindAll(m, -1) {
					text := string(p)
					if tag == "section" || tag == "details" {
						text = form.ReplaceAllString(text, "")
					}
					if n := most(text); n > 1 {
						if len(text) > 120 {
							text = text[:120]
						}
						t.Errorf("%s: %d filled buttons in one <%s>: %s", e.Name(), n, tag, text)
					}
				}
			}
		}
	}
}

func TestTheSheetOpensFromTheLinksThatLeadToASmallFormPageAndOnlyThere(t *testing.T) {
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if !strings.Contains(b, `id="pr-link" href="/projects/cirak/remove" data-sheet="Close"`) || !strings.Contains(b, `<script src="/dashboard-sheet.js"></script>`) {
		t.Error("the project page does not open the removal in the sheet")
	}
	if strings.Index(b, `<script src="/dashboard-sheet.js">`) < strings.Index(b, `<script src="/dashboard-projects.js">`) {
		t.Error("the sheet script stands before the page's own")
	}
	m := removeModel()
	m.RemoveOn = false
	if _, b = getProjects(t, m, "/projects/cirak"); strings.Contains(b, "dashboard-sheet.js") || strings.Contains(b, "data-sheet") {
		t.Error("the sheet where there is nothing to open")
	}
	_, b = apGet(t, apSource(true), "/projects/api/old-tests/hopper", "")
	wantAll(t, "the agent's page", b, `href="/projects/api/old-tests/hopper/archive" data-sheet="Close"`, `<script src="/dashboard-sheet.js"></script>`)
	_, b = getProjects(t, removeModel(), "/projects/cirak/remove")
	if strings.Contains(b, "dashboard-sheet.js") {
		t.Error("the page of the form loads the sheet (it is the page the sheet shows)")
	}
}

func TestTheSheetHasItsOwnRulesAndSlidesFromTheRightOrUp(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard-sheet.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{"position: fixed; inset: 0 0 0 auto; width: min(100%, 30rem); height: 100dvh", "::backdrop", "inset: auto 0 0; width: 100%", "max-height: 92dvh", "border-radius: 18px 18px 0 0", "@keyframes sheet-side", "@keyframes sheet-below", "prefers-reduced-motion", "env(safe-area-inset-bottom)"} {
		if !strings.Contains(css, want) {
			t.Errorf("the sheet's rules lack %q", want)
		}
	}
	if strings.Contains(mustAsset(t, "assets/dashboard.css"), ".sheet") {
		t.Error("the sheet's rules are in the stylesheet every page loads")
	}
	if len(css) > 4096 {
		t.Errorf("%d bytes", len(css))
	}
}

func TestTheSheetsCloseWordIsInBothLanguages(t *testing.T) {
	if i18n.EN.T("sheet.close") != "Close" || i18n.TR.T("sheet.close") != "Kapat" {
		t.Error("the word")
	}
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if strings.Contains(b, `data-sheet="sheet.close"`) {
		t.Error("the key is shown")
	}
}

// part 2: Settings beside its list.

func TestSettingsRowsOpenBesideTheListOnAWideScreenAndAreLinksEverywhereElse(t *testing.T) {
	_, b := apGet(t, apSource(true), "/settings", "")
	wantAll(t, "Settings", b, `<div class="settings-split">`, `<div class="pane" id="pane"`, `href="/dashboard-sheet.css"`, `<script src="/dashboard-pane.js"></script>`, ` data-pane>`)
	if strings.Index(b, `id="pane"`) < strings.Index(b, `class="srows"`) {
		t.Error("the pane stands before the list")
	}
	if !strings.Contains(b, ` href="/`) || strings.Contains(b, `data-pane><span class="sname">Appearance`) {
		t.Error("rows")
	}
}

func TestThePaneScriptIsGetOnlyAndKeepsThePlainLinkWhenItCannot(t *testing.T) {
	js := mustAsset(t, "assets/dashboard-pane.js")
	for _, want := range []string{"min-width: 64rem", "wide.matches", "window.location.assign(a.href)", "redirect: 'error'", "aria-current", "!skip.test(src)"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if len(js) > 4096 {
		t.Errorf("%d bytes", len(js))
	}
	css := mustAsset(t, "assets/dashboard-sheet.css")
	for _, want := range []string{".settings-split", "grid-template-columns: minmax(16rem, 22rem) minmax(0, 1fr)", "min-width: 64rem", ".pane[hidden]"} {
		if !strings.Contains(css, want) {
			t.Errorf("the rules lack %q", want)
		}
	}
}

// LAYOUT-2 (#3115, D248 points 5 and 6): Home, a project and an agent.

func TestTheLayoutRulesAreLinkedByHomeTheProjectsAndTheAgentAndOnlyThere(t *testing.T) {
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if !strings.Contains(b, `<link rel="stylesheet" href="/dashboard-layout.css">`) {
		t.Error("the project page lacks the layout rules")
	}
	_, b = apGet(t, apSource(true), "/projects/api/old-tests/hopper", "")
	if !strings.Contains(b, `href="/dashboard-layout.css"`) {
		t.Error("the agent's page lacks the layout rules")
	}
	rec := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, Options{}).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), `href="/dashboard-layout.css"`) {
		t.Error("Home lacks the layout rules")
	}
	rec = httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, Options{}).ServeHTTP(rec, httptest.NewRequest("GET", "/audit", nil))
	if strings.Contains(rec.Body.String(), "dashboard-layout.css") {
		t.Error("a page that is none of the three loads the layout rules")
	}
	// B's P3 of #3120: the archive, cleanup and archived pages share the projects' template, and are none of the three
	for _, p := range []string{"/projects/api/old-tests/hopper/archive", "/projects/api/cleanup", "/projects/api/archived"} {
		if code, b := apGet(t, apSource(true), p, ""); code != 200 || strings.Contains(b, "dashboard-layout.css") {
			t.Errorf("%s (%d) loads the layout rules", p, code)
		}
	}
	css := mustAsset(t, "assets/dashboard-layout.css")
	for _, want := range []string{`content: "\203A" / ""`, ".pj-this .lnk--danger { color: var(--error); }", "@media (min-width: 64rem)", ".live-cols { display: grid"} {
		if !strings.Contains(css, want) {
			t.Errorf("the layout rules lack %q", want)
		}
	}
	// B's P2 of #3120: the mark that says "open" stands only on a row that is a link; a row of text or of a tick box opens nothing
	if !strings.Contains(css, "a.hrow::after, a.arow::after {") || regexp.MustCompile(`(^|[\s,}])\.(hrow|arow)::after`).MatchString(css) {
		t.Error("the open mark is for rows that are links only")
	}
	// B's P3 of #3120: the rule against sideways scrolling is pinned (a look at 390 px is still the desk's)
	if !strings.Contains(css, ".home, .pj-this, .agent-grid { max-width: 100%; overflow-wrap: anywhere; }") {
		t.Error("the rule against sideways scrolling is gone")
	}
	if len(css) > 16384 || strings.Contains(mustAsset(t, "assets/dashboard.css"), ".pj-this") {
		t.Error("the layout rules belong in their own file, under 16 KiB")
	}
}

func TestAProjectEndsWithThisProjectPublishingThenResourcesThenRemovingInRed(t *testing.T) {
	m := removeModel()
	_, b := getProjects(t, m, "/projects/cirak")
	h, pub, lim, rm, end := strings.Index(b, `id="h-this"`), strings.Index(b, `class="drow pubrow"`), strings.Index(b, `class="drow limits"`), strings.Index(b, `id="pr-link"`), strings.Index(b, `</section>`+"\n")
	if h < 0 || lim < 0 || rm < 0 {
		t.Fatalf("the parts of \"this project\": %d %d %d", h, lim, rm)
	}
	if !(h < lim && lim < rm) || (pub >= 0 && !(h < pub && pub < lim)) {
		t.Errorf("order: heading %d, publishing %d, resources %d, removing %d", h, pub, lim, rm)
	}
	if !strings.Contains(b[rm-40:rm+80], `class="lnk lnk--danger"`) {
		t.Error("removing is not red")
	}
	if rm > end && end > h {
		t.Error("removing stands after the section")
	}
	_, b = getProjects(t, m, "/projects/cirak")
	_, tr := apGet(t, fakeProjectPages{m: m}, "/projects/cirak", "tr")
	if !strings.Contains(b, `<h2 id="h-this">This project</h2>`) || !strings.Contains(tr, `<h2 id="h-this">Bu proje</h2>`) {
		t.Error("the heading in both languages")
	}
	m.RemoveOn = false
	if _, b = getProjects(t, m, "/projects/cirak"); strings.Contains(b, "pr-link") || !strings.Contains(b, `id="h-this"`) {
		t.Error("with removing off the section stays and the link goes")
	}
}

// LAYOUT-3 (#3119, D248 point 3): an agent's actions stand in its head.

func TestAnAgentsActionsStandInItsHeadAndTheFilledOneIsGoOnInChat(t *testing.T) {
	b := fit2Get(t, &trSource{fakeSource: &fakeSource{}, model: fit2Model()}, fit3Model(), Options{}, "/projects/login-keycloak/main/shannon")
	h := strings.Index(b, `<header class="agent-head">`)
	e := h + strings.Index(b[h:], `</header>`)
	f := strings.Index(b, `<footer class="agent-acts">`)
	if h < 0 || f < h || f > e {
		t.Fatalf("the actions are not inside the head: header %d, actions %d, end %d", h, f, e)
	}
	if strings.Count(b, `class="agent-acts"`) != 1 || strings.Count(b, `id="copy"`) != 1 {
		t.Error("the actions, or the Chat button, stand twice")
	}
	if !strings.HasPrefix(b[f:], `<footer class="agent-acts"><button class="btn btn--primary" type="button" id="copy"`) {
		t.Error("the filled one is not first in the actions")
	}
	if strings.Contains(b[e:], `class="btn" type="button" id="copy"`) {
		t.Error("the sentence section still holds a second copy button")
	}
	css := mustAsset(t, "assets/dashboard-layout.css")
	for _, want := range []string{".agent-head .agent-acts { position: static;", "margin-inline-start: auto", "@media (max-width: 40rem)", "flex: 1 1 100%", ".agent-head .agent-acts #copy { order: -1; }"} {
		if !strings.Contains(css, want) {
			t.Errorf("the layout rules lack %q", want)
		}
	}
	// the Changes tab keeps its own footer at the end: the merge button needs the room it has there
	tab := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	if strings.Count(tab, `class="agent-acts"`) != 1 || strings.Contains(tab, `<header class="agent-head">`) {
		t.Error("the Changes tab has its one footer at the end and no agent head")
	}
}

// LAYOUT-3 (#3119, D248 point 1): on a wide Home the agents are rows and the table is gone; what the table said is in the row.
func TestOnAWideHomeTheAgentsAreRowsAndNothingTheTableSaidIsLost(t *testing.T) {
	m := hlModel()
	b := hlHandler(m)
	i := strings.Index(b, `class="home-table"`)
	if i < 0 {
		t.Fatal("no list of agents")
	}
	tb := b[i:]
	tb = tb[:strings.Index(tb, "</section>")]
	for _, gone := range []string{"<table", "<thead", "<tr", "<th ", "<td"} {
		if strings.Contains(tb, gone) {
			t.Errorf("the table is not gone: %q", gone)
		}
	}
	row := tb[strings.Index(tb, `<li><a class="hrow ht-row" href="/projects/shop/main/kindi">`):]
	row = row[:strings.Index(row, "</li>")]
	for _, want := range []string{`<img class="face"`, `<span class="hrow-name">Kindi</span>`, `<span class="ht-proj-n" title="shop">shop</span>`, `<span class="ht-job`, `<span class="ht-state`, `<time datetime=`, `data-loc="day"`} {
		if !strings.Contains(row, want) && !(want == `<img class="face"` && strings.Contains(row, `face--letter`)) {
			t.Errorf("the row lacks %q: %s", want, row)
		}
	}
	if strings.Contains(row, "<script") || strings.Contains(row, "<button") {
		t.Error("a row holds markup an agent wrote or a control")
	}
	css := mustAsset(t, "assets/dashboard-layout.css")
	for _, want := range []string{".ht-row .hrow-text { flex: 0 0 14rem; }", ".ht-job { flex: 1 1 0;", ".ht-state { flex: 0 0 9rem; }", "@media (min-width: 1000px)"} {
		if !strings.Contains(css, want) {
			t.Errorf("the layout rules lack %q", want)
		}
	}
	if strings.Contains(mustAsset(t, "assets/dashboard.css"), ".ht {") || strings.Contains(mustAsset(t, "assets/dashboard.css"), ".ht th") {
		t.Error("the table's rules are still in the stylesheet")
	}
}

// LAYOUT-4 (#3131, D254 point 8): a project is one row: its name, one line on its state (waits for you, N agents work, asleep), the faces of its agents, a chevron on a wide page; no counts, no second line.
func TestAProjectIsOneRowWithOneLineOnItsStateAndTheFacesOfItsAgents(t *testing.T) {
	mk := func(name string, agents ...ProjectAgentRow) ProjectPageRow {
		r := projectRow(name)
		r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", ID: "ws-aaaaaaaa", Agents: agents}}
		return r
	}
	m := ProjectPagesModel{Rows: []ProjectPageRow{
		mk("web", ProjectAgentRow{Name: "kindi", Waiting: true}, ProjectAgentRow{Name: "popper", Running: true}),
		mk("bills", ProjectAgentRow{Name: "shannon", Running: true}, ProjectAgentRow{Name: "harezmi", Running: true}),
		mk("mobile", ProjectAgentRow{Name: "lovelace"}),
		mk("crowd", ProjectAgentRow{Name: "kindi"}, ProjectAgentRow{Name: "popper"}, ProjectAgentRow{Name: "shannon"}, ProjectAgentRow{Name: "harezmi"}),
	}}
	_, b := getProjects(t, m, "/projects")
	for _, want := range []string{
		`<span class="prj-name">web</span><span class="prj-state"><span class="prj-dot prj-waits" aria-hidden="true"></span>Waits for you</span>`,
		`<span class="prj-name">bills</span><span class="prj-state"><span class="prj-dot prj-works" aria-hidden="true"></span>2 agents work</span>`,
		`<span class="prj-name">mobile</span><span class="prj-state">Asleep, wakes when there is work</span>`,
		`<span class="prj-chev" aria-hidden="true">`, `href="/dashboard-days.css"`} {
		if !strings.Contains(b, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	list := b[strings.Index(b, `id="pj-list"`):]
	list = list[:strings.Index(list, "</ul>")]
	if n := strings.Count(list, `class="prj-row"`); n != 4 || strings.Count(list, `<img class="face"`) != 2+2+1+maxCardFaces {
		t.Errorf("%d rows, %d faces (a project shows at most %d): %s", n, strings.Count(list, `<img class="face"`), maxCardFaces, list)
	}
	for _, bad := range []string{"workspace", "agents,", "<table", "sval"} {
		if strings.Contains(list, bad) {
			t.Errorf("the list still carries %q", bad)
		}
	}
	m.Rows[1].State = "clone_failed"
	if _, b := getProjects(t, m, "/projects"); !strings.Contains(b, `<span class="prj-dot prj-waits" aria-hidden="true"></span>The clone failed`) {
		t.Errorf("a failed clone is not the project's line")
	}
}

// LAYOUT-4 point 11 and 7: a date is on one line, a row is never underlined and hover stays in (hover: hover).
func TestTheDaysAndProjectsRulesKeepDatesWholeAndHoverOnlyWhereThereIsAMouse(t *testing.T) {
	css := mustAsset(t, "assets/dashboard-days.css")
	for _, want := range []string{".days-h {", "white-space: nowrap", ".days-end { flex: none;"} {
		if !strings.Contains(css, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(css, "underline") {
		t.Error("an underline on a row")
	}
	for _, line := range strings.Split(css, "\n") {
		if strings.Contains(line, ":hover") && !strings.HasPrefix(line, "  ") {
			t.Errorf("a hover rule outside @media (hover: hover): %s", line)
		}
	}
	if strings.Count(css, ":hover") != strings.Count(css, "@media (hover: hover)")*1 && strings.Count(css, ":hover") != 2 {
		t.Error("hover rules are not all inside the media query")
	}
}

// LAYOUT-5 (#3145, D254 point 2): when the map is shown Home has no "who works now" beside the needs (the map and the rows below say it); a page with no map keeps no such list either; the heading over the rows is Agents and the first switch All.
func TestWhenTheMapIsShownHomeHasNoWhoWorksNowAndTheRowsAreHeadedAgents(t *testing.T) {
	b := fitGet(fitHandler(), "/")
	rows := hlHandler(hlModel())
	for _, gone := range []string{`id="h-working"`, `class="home-side"`, "home--two"} {
		if strings.Contains(b, gone) {
			t.Errorf("Home still carries %q", gone)
		}
	}
	if !strings.Contains(rows, `<h2 id="h-table" class="home-h">Agents</h2>`) || !strings.Contains(rows, `>All</a>`) {
		t.Error("the rows are not headed Agents, or the first switch is not All")
	}
	m := hlModel()
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return hlNow }, Projects: quietPages{list: m, one: m}})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(langHeader, "tr")
	req.Header.Set(operatorHeader, "ada")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if r := w.Body.String(); !strings.Contains(r, `>Ajanlar</h2>`) || !strings.Contains(r, `>Hepsi</a>`) {
		t.Error("the Turkish rows are not headed Ajanlar with Hepsi first")
	}
}

// LAYOUT-5 (#3145, D254): look.css is a style sheet of its own with its own cap, and every page of the console links it last in the head.
func TestLookCSSHasItsOwnCapAndEveryTemplateLinksItLast(t *testing.T) {
	css := mustAsset(t, "assets/look.css")
	if len(css) > 16*1024 {
		t.Errorf("look.css is %d bytes, over its 16 KiB cap", len(css))
	}
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, _ := os.ReadFile(f)
		for _, part := range strings.Split(string(src), "</head>")[:max(0, strings.Count(string(src), "</head>"))] {
			n++
			i := strings.LastIndex(part, `<link rel="stylesheet"`)
			if i < 0 || !strings.HasPrefix(part[i:], `<link rel="stylesheet" href="/look.css">`) {
				t.Errorf("%s: a head does not end with the link to /look.css", f)
			}
		}
	}
	if n < 16 {
		t.Errorf("only %d heads found, want at least 16", n)
	}
}

// LAYOUT-5 (#3145, D254 point 1): a waiting agent's row has its own class (Home and the project), and History says a waiting job in the colour of attention.
func TestAWaitingAgentsRowCarriesItsOwnClassAndAWaitingJobHasItsWord(t *testing.T) {
	m := wordModel("running", 0, ProjectAgentRow{Name: "kindi", Running: true, Waiting: true}, ProjectAgentRow{Name: "popper", Running: true})
	rows, _, _, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
	w := map[string]bool{}
	for _, r := range rows {
		w[r.Name] = r.Waiting
	}
	if !w["Kindi"] || w["Popper"] {
		t.Errorf("Waiting by agent: %v, want only kindi", w)
	}
	h := &fakeHistory{read: HistoryRead{Since: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), Entries: []HistoryEntry{
		{T: time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC), Session: "opencode:ses_a", Title: "Testing sign-in", State: "waiting_for_permission"},
	}}}
	_, body := histGet(t, h, histRows, "/history")
	if !strings.Contains(body, `<span class="days-out days-wait">`) {
		t.Error("a job that waits is not in the waiting class")
	}
	css := mustAsset(t, "assets/dashboard-days.css")
	if !strings.Contains(css, ".days-out.days-wait, .days-out.days-bad { color: var(--attention); }") {
		t.Error("the waiting and the failed word are not in the colour of attention")
	}
}

// LAYOUT-5b (#3160 item 1, P1-1): Changes is the first row of the agent's facts, a whole-row link of 44 px or more, on a phone and on a wide screen, whether the work is known or not;
// it is said once on the page (no second button, no row above the block).
func TestChangesIsTheFirstRowOfTheFactsAtBothWidthsAndSaidOnce(t *testing.T) {
	for _, known := range []bool{true, false} { // the work of the agent known (its block is drawn) or not
		pm := fit3Model(fit3Ask("pending"))
		if known {
			pm.Rows[0].Workspaces[0].Agents[0].Work = &AgentWork{Files: 2}
		}
		b := fit2Get(t, fit2Source(fit2Model()), pm, Options{}, "/projects/login-keycloak/main/kindi")
		if known != strings.Contains(b, `agent-work--wide`) {
			t.Fatalf("known=%v: the fixture does not draw the work block as it should", known)
		}
		i := strings.Index(b, `<dl class="agent-dl">`)
		if i < 0 {
			t.Fatalf("known=%v: no facts", known)
		}
		dl := b[i:]
		dl = dl[:strings.Index(dl, "</dl>")]
		if !strings.HasPrefix(dl, `<dl class="agent-dl"><div class="agent-dl-changes"><dt><a href="/projects/login-keycloak/main/kindi?tab=changes"`) {
			t.Errorf("known=%v: Changes is not the first row of the facts: %.240s", known, dl)
		}
		if n := strings.Count(b, "?tab=changes"); n != 1 {
			t.Errorf("known=%v: %d links to the Changes tab, want 1", known, n)
		}
		if strings.Contains(b, `agent-facts`) {
			t.Errorf("known=%v: the row above the block is still there", known)
		}
	}
	css := mustAsset(t, "assets/dashboard.css") + mustAsset(t, "assets/look.css")
	if strings.Contains(css, ".agent-dl { display: none") || strings.Contains(css, ".arun, .agent-dl { display: none; }") || strings.Contains(css, ".agent-kind, .agent-facts") {
		t.Error("the facts are hidden on a phone")
	}
	if !strings.Contains(css, ".agent-dl-changes { position: relative; min-height: 44px;") {
		t.Error("the Changes row is not 44 px high")
	}
}

// LAYOUT-5b item 4: nothing builds the time cell that no page shows; "another day" keeps the project; the rules of the lanes are not read by any script.
func TestNoTimeCellAndAnotherDayKeepsTheProjectAndNoScriptForLanes(t *testing.T) {
	if b := fitGet(fitHandler(), "/"); strings.Contains(b, `ht-work"`) {
		t.Error("Home still builds ht-work")
	}
	for _, name := range []string{"assets/dashboard-layout.css", "assets/look.css"} {
		if strings.Contains(mustAsset(t, name), "ht-work ") || strings.Contains(mustAsset(t, name), "ht-work{") {
			t.Errorf("%s still has ht-work", name)
		}
	}
	if strings.Contains(mustAsset(t, "assets/dashboard-time.js"), "hseg") {
		t.Error("dashboard-time.js still draws the lanes' words")
	}
	_, body := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history?project=login-keycloak")
	if strings.Contains(body, `name="project"`) {
		if !strings.Contains(body, `<input type="hidden" name="project" value="login-keycloak">`) {
			t.Error("the form of another day carries another project")
		}
	} else {
		t.Error("the form of another day does not keep the project")
	}
	_, all := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history")
	if strings.Contains(all, `name="project"`) {
		t.Error("the form of another day carries a project when none was chosen")
	}
	_, odd := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history?project=%22%3E%3Cb%3E")
	if strings.Contains(odd, `name="project"`) || strings.Contains(odd, "<b>") {
		t.Error("a project that no row came from is carried")
	}
}

// LAYOUT-5b item 2: the editor link of a root is not lost with the fold: the page of a session carries it and History's rows lead there.
func TestTheEditorLinkOfARootIsOnTheSessionPageAndHistoryLeadsThere(t *testing.T) {
	link := func(_ []string, root string) (string, bool) { return "https://code.example.test/?folder=" + root, true }
	src := &fakeSource{rows: histRows, details: map[string]SessionDetail{"opencode/ses_a": {Session: histRows[0]}}}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return histNow }, CodeLink: link, History: &fakeHistory{read: histEntries()}, AgentWorkspaces: []AgentWorkspace{{Path: "/work/kindi", Label: "kindi", Project: "login-keycloak"}}})
	_, hist, _ := v2Get(t, h, "/history")
	if !strings.Contains(hist, `href="/session/opencode/ses_a"`) {
		t.Error("History's row does not lead to the session page")
	}
	_, page, _ := v2Get(t, h, "/session/opencode/ses_a")
	if !strings.Contains(page, "https://code.example.test/?folder=") || !strings.Contains(page, "Open in VS Code") {
		t.Errorf("the session page has no editor link")
	}
}

// LAYOUT-5b item 3 (P2-2), written again for the new markup: an agent that works now is a row of Home's list, with its state; the real harness of a workspace shows in the overview's JSON twin (the page is gone).
func TestAnAgentThatWorksNowIsARowOnHomeAndTheHarnessHintDoesNotHideTheRealOne(t *testing.T) {
	m := wordModel("running", 0, ProjectAgentRow{Name: "kindi", Running: true, Title: "Fix the footer"}, ProjectAgentRow{Name: "popper"})
	b := hlHandler(m)
	i := strings.Index(b, `<a class="hrow ht-row`)
	if i < 0 || !strings.Contains(b[i:], `ht-state ht-working`) || !strings.Contains(b[i:], "Fix the footer") {
		t.Errorf("a working agent is not a row of Home's list with its state")
	}
	if strings.Count(b, `ht-state ht-working`) != 1 {
		t.Errorf("only the agent that works has the working state")
	}
	ws := AgentWorkspace{Path: "/srv/w/c", Label: "Worker C", Harness: "opencode"} // the session in /srv/w/c is claudecode
	_, js, _ := v2Get(t, agentHandler(agentRowsFixture(), ws), "/api/state/overview")
	if !strings.Contains(js, "Claude Code") && !strings.Contains(js, "claudecode") {
		t.Errorf("the real harness is not in the overview twin: %.300s", js)
	}
}
