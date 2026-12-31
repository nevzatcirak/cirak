package dashboard

import (
	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// CONSOLE-S4: Home (what needs a yes, who works now, what finished today) and the page of one agent.

func s4Agents() ProjectPagesModel {
	today := v2Now.Add(-90 * time.Minute)
	yesterday := v2Now.Add(-30 * time.Hour)
	earlier := v2Now.Add(-4 * time.Hour)
	row := projectRow("login-keycloak")
	row.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Agents: []ProjectAgentRow{
		{Name: "kindi", Directory: "/work/kindi", Branch: "cirak/kindi", Running: true, LastRun: v2Now, Title: "Try the sign-in with a real Keycloak"},
		{Name: "nightingale", Directory: "/work/nightingale", Running: true, LastRun: v2Now},
		{Name: "katipcelebi", Directory: "/work/katipcelebi", LastRun: earlier, Title: "Wrote the Traefik guide"},
		{Name: "popper", Directory: "/work/popper", LastRun: today},
		{Name: "hopper", Directory: "/work/hopper", LastRun: yesterday, Title: "Fixed the stuck worker"},
		{Name: "shannon", Directory: "/work/shannon"},
	}}}
	return ProjectPagesModel{Rows: []ProjectPageRow{row}, Template: "go-worker"}
}

func s4Home(t *testing.T, src Source, m *ProjectPagesModel, opts Options) string {
	t.Helper()
	opts.Now = func() time.Time { return v2Now }
	if m != nil {
		opts.Projects = fakeProjectPages{m: *m}
	}
	w := httptest.NewRecorder()
	NewHandlerOptions(src, nil, opts).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET / = %d", w.Code)
	}
	return w.Body.String()
}

func TestS4HomeHeadingSaysHowManyThingsWaitForAYes(t *testing.T) {
	for n, want := range map[int]string{0: "Nothing waits for you", 1: "One thing waits for you", 2: "Two things wait for you", 9: "Nine things wait for you", 10: "10 things wait for you", 14: "14 things wait for you"} {
		if got := homeHeading(i18n.EN, n); got != want {
			t.Errorf("homeHeading(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestS4HomeNeedsAreTheSessionsThatWaitAndNothingElse(t *testing.T) {
	waiting := []Session{
		{Harness: "opencode", ID: "ses_w1", Title: "Config loader", Root: "/srv/a/one", State: "waiting_for_permission", LastActivity: v2Now},
		{Harness: "opencode", ID: "ses_w2", Title: "Docs", Root: "/srv/a/two", State: "waiting_for_input", LastActivity: v2Now},
		{Harness: "opencode", ID: "ses_w3", Title: "Running one", Root: "/srv/a/three", State: "running", LastActivity: v2Now},
		{Harness: "opencode", ID: "ses_w4", Title: "Idle one", Root: "/srv/a/four", State: "idle", LastActivity: v2Now},
		{Harness: "opencode", ID: "ses_w5", Title: "Old one", Root: "/srv/a/five", State: "waiting_for_permission", Archived: true, LastActivity: v2Now},
	}
	body := s4Home(t, &fakeSource{rows: waiting}, nil, Options{})
	if !strings.Contains(body, `<h1 id="h-main">Two things wait for you</h1>`) {
		t.Errorf("the heading does not count the two waiting sessions: %s", regexp.MustCompile(`<h1[^>]*>[^<]*`).FindString(body))
	}
	if n := strings.Count(body, `class="need"`); n != 2 {
		t.Errorf("%d things need a yes, want 2", n)
	}
	for _, want := range []string{"A session asks for a permission", "About “Config loader”. It does not go on until you answer.", "A session has a question", "About “Docs”. It waits for your answer.", "See what it asks", "Answer it"} {
		if !strings.Contains(body, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	// no agent, no craft, so no block of agents is drawn at all
	for _, bad := range []string{"Working now", "Finished today", "home-side"} {
		if strings.Contains(body, bad) {
			t.Errorf("a block without data is drawn: %q", bad)
		}
	}
}

func TestS4HomeWithNothingWaitingSaysSoAndTheOldOverviewIsOnHistory(t *testing.T) {
	body := s4Home(t, &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_i", Title: "Idle one", Root: "/srv/a/four", State: "idle", LastActivity: v2Now}}}, nil, Options{})
	if !strings.Contains(body, `<h1 id="h-main">Nothing waits for you</h1>`) {
		t.Error("the heading does not say nothing waits")
	}
	if strings.Contains(body, `class="needs"`) || strings.Contains(body, `<details class="rest">`) {
		t.Error("an empty block, or a closed fold over a page that has nothing above it")
	}
	if strings.Contains(body, "Repositories") || strings.Contains(body, "Everything since the Bridge started") || strings.Contains(body, `>Refresh</a>`) {
		t.Error("the old Overview, or the Refresh bar, is still on Home (CONSOLE-FIT-4: History has the one, the page renews itself)")
	}
}

func TestS4HomeShowsWhoWorksNowAndWhatFinishedToday(t *testing.T) {
	m := s4Agents()
	body := s4Home(t, &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_w1", Title: "x", Root: "/srv/a/one", State: "waiting_for_permission", LastActivity: v2Now}}}, &m, Options{})
	i, j, k := strings.Index(body, `class="needs"`), strings.Index(body, `id="h-working"`), strings.Index(body, `id="h-finished"`)
	if !(i > 0 && j > i && k > j) {
		t.Fatalf("the order is not needs, working now, finished today: %d %d %d", i, j, k)
	}
	working := body[j:k]
	for _, want := range []string{"Kindi", "Try the sign-in with a real Keycloak", `src="/faces/kindi.svg"`, "Nightingale", `href="/projects/login-keycloak/main/kindi"`} {
		if !strings.Contains(working, want) {
			t.Errorf("Working now lacks %q", want)
		}
	}
	if strings.Contains(working, "Popper") || strings.Contains(working, "Hopper") {
		t.Error("an agent that does not work is in Working now")
	}
	end := strings.Index(body[k:], "</section>")
	finished := body[k : k+end]
	if !strings.Contains(finished, "Popper") || !strings.Contains(finished, "Katip Çelebi") || !strings.Contains(finished, "Wrote the Traefik guide") {
		t.Errorf("Finished today lacks an agent that ran today: %s", finished)
	}
	if strings.Index(finished, "Popper") > strings.Index(finished, "Katip Çelebi") {
		t.Error("the newest finished agent is not first")
	}
	for _, bad := range []string{"Hopper", "Shannon", "Kindi"} {
		if strings.Contains(finished, bad) {
			t.Errorf("%s is in Finished today (ran yesterday, never ran, or still works)", bad)
		}
	}
	if !strings.Contains(finished, `datetime="2026-11-21T16:18:05Z" data-loc="t"`) || !strings.Contains(finished, "16:18 UTC") {
		t.Errorf("the time of the last run is not shown: %s", finished)
	}
	if strings.Contains(body, "Everything since the Bridge started") || !strings.Contains(body, `<meta http-equiv="refresh" content="60">`) {
		t.Error("the old Overview is still on Home, or the page does not renew itself")
	}
}

func TestS4HomeLeavesOutBlocksWhoseDataDoesNotExist(t *testing.T) {
	m := ProjectPagesModel{Rows: []ProjectPageRow{projectRow("api")}}
	body := s4Home(t, &fakeSource{}, &m, Options{})
	for _, bad := range []string{`id="h-working"`, `id="h-finished"`, `id="h-earlier"`, `id="h-idle"`, `class="needs"`} {
		if strings.Contains(body, bad) {
			t.Errorf("a block without data is drawn: %q", bad)
		}
	}
	if !strings.Contains(body, "No agent has worked yet. Start work from Chat") { // CONSOLE-LIVE-28 item 2: a quiet Home says how to start
		t.Error("a Home with no agent does not say how to start work")
	}
	// a source that cannot be read gives no block and no error page
	body = s4Home(t, &fakeSource{}, nil, Options{Projects: fakeProjectPages{err: http.ErrAbortHandler}})
	if strings.Contains(body, `id="h-working"`) {
		t.Error("a block is drawn from a source that failed")
	}
}

func TestS4AnAgentThatIsNotOfTheClosedShapeIsNeverShownOnHome(t *testing.T) {
	m := s4Agents()
	m.Rows[0].Workspaces[0].Agents = append(m.Rows[0].Workspaces[0].Agents,
		ProjectAgentRow{Name: "Evil<script>", Directory: "/work/x", Running: true}, ProjectAgentRow{Name: "ok", Directory: "/etc/passwd", Running: true})
	body := s4Home(t, &fakeSource{}, &m, Options{})
	if strings.Contains(body, "Evil") || strings.Contains(body, "passwd") || strings.Contains(body, ">Ok<") {
		t.Error("a name or directory outside the closed shapes reached Home")
	}
}

func TestS4AgentPageHasTheAgentTheJobAndNoBoxToWriteIn(t *testing.T) {
	m := s4Agents()
	w, body := getProjects(t, m, "/projects/login-keycloak/main/kindi")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, want := range []string{`<h1 id="h-main">Kindi</h1>`, "Working now", "Its job, from Chat", `<p class="agent-kind" lang="en">Security</p>`, "Try the sign-in with a real Keycloak", `src="/faces/kindi.svg"`, `<p class="back"><a href="/projects/login-keycloak">login-keycloak</a></p>`, `href="/projects/login-keycloak"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the agent's page lacks %q", want)
		}
	}
	for _, bad := range []string{"<textarea", "<input", "<form", "contenteditable", "Send"} {
		if strings.Contains(body, bad) {
			t.Errorf("the agent's page has a way to write to the agent: %q", bad)
		}
	}
	_, idle := getProjects(t, m, "/projects/login-keycloak/main/shannon")
	if !strings.Contains(idle, "Idle. No run yet") || strings.Contains(idle, "Its job, from Chat") {
		t.Error("an agent with no run and no job shows one")
	}
}

func TestS4AgentPageRefusesWhatIsNotAnAgentOfTheModel(t *testing.T) {
	m := s4Agents()
	for _, p := range []string{"/projects/login-keycloak/main/nobody", "/projects/login-keycloak/other/kindi", "/projects/nope/main/kindi", "/projects/login-keycloak/main", "/projects/login-keycloak/main/kindi/x",
		"/projects/login-keycloak/../kindi", "/projects/login-keycloak/main/KINDI", "/projects/login-keycloak//kindi"} {
		if w, _ := getProjects(t, m, p); w.Code != 404 {
			t.Errorf("GET %s = %d, want 404", p, w.Code)
		}
	}
}

func TestS4TheWaitingChipIsYellowWithTheInkOfTheScreens(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	if !strings.Contains(css, ".chip--secondary { color: var(--on-attention); background: var(--attention); }") {
		t.Error("the waiting chip is not yellow")
	}
	if n := strings.Count(css, "--on-attention: #17262B;"); n != 3 {
		t.Errorf("--on-attention is defined in %d token blocks, want 3 (dark, light by media query, light by toggle)", n)
	}
	ref, err := os.ReadFile("../../docs/design/dashboard-v2.css")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(ref), "--on-attention: #17262B;") != 3 {
		t.Error("the reference stylesheet does not carry the same token")
	}
}

func TestS4TheListSaysCoresInTheWordsOfAPerson(t *testing.T) {
	for n, want := range map[int]string{1: "1 core", 2: "2 cores", 0: "0 cores", -3: "0 cores"} {
		if got := coresText(i18n.EN, n); got != want {
			t.Errorf("coresText(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestS4HomeCountsEverythingThatWaitsButListsEight(t *testing.T) {
	var rows []Session
	for i := 0; i < 12; i++ {
		rows = append(rows, Session{Harness: "opencode", ID: "ses_n" + string(rune('a'+i)), Title: "T", Root: "/srv/a/n" + string(rune('a'+i)), State: "waiting_for_permission", LastActivity: v2Now})
	}
	body := s4Home(t, &fakeSource{rows: rows}, nil, Options{})
	if !strings.Contains(body, "12 things wait for you") || strings.Count(body, `class="need"`) != 8 || !strings.Contains(body, "4 more are not listed.") {
		t.Errorf("the count, the list or the note of the rest is wrong: %d listed", strings.Count(body, `class="need"`))
	}
}

// RC29-EYES (#2813) item 2: nine things wait: eight are listed and the note says "1 more is not listed."
func TestS4HomeSaysOneMoreInTheSingular(t *testing.T) {
	var rows []Session
	for i := 0; i < 9; i++ {
		rows = append(rows, Session{Harness: "opencode", ID: "ses_n" + string(rune('a'+i)), Title: "T", Root: "/srv/a/n" + string(rune('a'+i)), State: "waiting_for_permission", LastActivity: v2Now})
	}
	body := s4Home(t, &fakeSource{rows: rows}, nil, Options{})
	if !strings.Contains(body, "1 more is not listed.") || strings.Contains(body, "1 more are") {
		t.Errorf("the note of one more: listed %d", strings.Count(body, `class="need"`))
	}
}

func TestS4HomeListsAtMostTwelveAgentsPerBlock(t *testing.T) {
	m := s4Agents()
	var as []ProjectAgentRow
	for i := 0; i < 20; i++ {
		as = append(as, ProjectAgentRow{Name: "kindi-" + string(rune('a'+i)), Directory: "/work/kindi", Running: true, LastRun: v2Now})
	}
	m.Rows[0].Workspaces[0].Agents = as
	body := s4Home(t, &fakeSource{}, &m, Options{})
	if n := strings.Count(body, `<a class="hrow"`); n != 12 {
		t.Errorf("%d agents listed, want 12", n)
	}
}

func TestS4AgentPageHasTheStopAndTheEditorOfItsWorkspaceAndTheirScript(t *testing.T) {
	m := s4Agents()
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true, Editor: true}}}}
	link := func(id string) (string, bool) { return "https://code.example/w/" + id + "/?folder=/work", true }
	body := getProjectsWith(t, m, Options{Workspaces: ws, WorkspaceCodeLink: link}, "/projects/login-keycloak/main/kindi")
	for _, want := range []string{`data-act="stop" data-ws="ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"`, `<script src="/dashboard-wsactions.js"></script>`, `Open in VS Code`} {
		if !strings.Contains(body, want) {
			t.Errorf("the agent's page lacks %q", want)
		}
	}
	// without the workspaces socket there is no button and no script
	plain := getProjectsWith(t, m, Options{}, "/projects/login-keycloak/main/kindi")
	if strings.Contains(plain, "data-act=") || strings.Contains(plain, "dashboard-wsactions.js") || strings.Contains(plain, "Open in VS Code") {
		t.Error("a button or a script without a socket")
	}
}

func TestS4AgentPathsAreOfTheClosedShapesOnly(t *testing.T) {
	for _, ok := range []string{"p/main/kindi", "login-keycloak/dev-2/cezeri-2"} {
		if _, _, _, got := splitAgentPath(ok); !got {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"p/Main/kindi", "p/main/Kindi", "p/ma in/kindi", "P/main/kindi", "p/main", "p/main/kindi/x", "p//kindi", "/main/kindi", "p/../kindi"} {
		if _, _, _, got := splitAgentPath(bad); got {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestS4TextsFromTheOutsideAreCleanedAndCapped(t *testing.T) {
	m := s4Agents()
	m.Rows[0].Workspaces[0].Agents[0].Title = "  line one\n\tline   two " + strings.Repeat("x", 200)
	_, page := getProjects(t, m, "/projects/login-keycloak/main/kindi")
	home := s4Home(t, &fakeSource{}, &m, Options{})
	for name, body := range map[string]string{"agent page": page, "Home": home} {
		if !strings.Contains(body, "line one line two ") || strings.Contains(body, strings.Repeat("x", 81)) {
			t.Errorf("%s: the job title is not cleaned and cut at 80 characters", name)
		}
	}
	q := strings.Repeat("q", 300)
	body := s4Home(t, &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_q", Title: "T", Root: "/srv/a/q", State: "waiting_for_input", WaitingQuestion: q, LastActivity: v2Now}}}, nil, Options{})
	if strings.Contains(body, strings.Repeat("q", 141)) || !strings.Contains(body, strings.Repeat("q", 100)) {
		t.Error("the question is not cut at 140 characters")
	}
}

func TestS4TimesStandInTheReadersZoneThroughOneSmallScriptAndSayUTCWithout(t *testing.T) {
	m := s4Agents()
	home := s4Home(t, &fakeSource{}, &m, Options{})
	if !strings.Contains(home, `<script src="/dashboard-time.js"></script>`) || !strings.Contains(home, `data-loc="day">Today</time>`) {
		t.Error("Home: no script for the days, or the text without it does not say the day")
	}
	none := ProjectPagesModel{Rows: []ProjectPageRow{projectRow("api")}}
	if b := s4Home(t, &fakeSource{}, &none, Options{}); strings.Contains(b, "dashboard-time.js") {
		t.Error("Home loads the time script with no time on it")
	}
	_, idle := getProjects(t, m, "/projects/login-keycloak/main/popper")
	if !strings.Contains(idle, `<time datetime="2026-11-21T16:18:05Z" data-loc="dt">2026-11-21 16:18 UTC</time>`) || !strings.Contains(idle, `<script src="/dashboard-time.js"></script>`) {
		t.Error("the agent's page does not carry its last run as a time with the script")
	}
	_, never := getProjects(t, m, "/projects/login-keycloak/main/shannon")
	if strings.Contains(never, "dashboard-time.js") || strings.Contains(never, "<time") {
		t.Error("an agent with no run has a time or the script")
	}
	b, err := os.ReadFile("assets/dashboard-time.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"innerHTML", "eval(", "fetch(", "XMLHttpRequest", "document.write"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the time script uses %s", bad)
		}
	}
}

func TestS4TwoWordNamesAreWrittenOut(t *testing.T) {
	for in, want := range map[string]string{"katipcelebi": "Katip Çelebi", "katipcelebi-2": "Katip Çelebi-2", "kindi": "Kindi", "cezeri-2": "Cezeri-2", "": ""} {
		if got := displayName(in); got != want {
			t.Errorf("displayName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestS4AgentsLinkToTheirOwnPageUnlessTheWorkspaceNameIsAWriteWord(t *testing.T) {
	if got := agentHref("api", "main", "kindi"); got != "/projects/api/main/kindi" {
		t.Error(got)
	}
	for _, w := range []string{"onboard", "limits", "publish"} {
		if got := agentHref("api", w, "kindi"); got != "/projects/api" {
			t.Errorf("workspace %s: %q", w, got)
		}
	}
	m := s4Agents()
	_, body := getProjects(t, m, "/projects/login-keycloak")
	if !strings.Contains(body, `<a class="arow arow--on" href="/projects/login-keycloak/main/kindi">`) {
		t.Error("the project page does not link an agent to its own page")
	}
}

// R2459-C P2-2: a stalled run is not waiting for a yes. Waiting is yellow (--warn); stalled keeps a colour of its own in the state bar, the legend and the timeline, in the stylesheet and in its reference copy.
func TestS4StalledKeepsItsOwnColourApartFromWaiting(t *testing.T) {
	fillOf := func(src, sel string) string {
		for _, r := range flatRules(src) {
			if r.Sel == sel {
				if m := regexp.MustCompile(`fill\s*:\s*(var\(--[a-z0-9-]+\))`).FindStringSubmatch(r.Body); m != nil {
					return m[1]
				}
			}
		}
		return ""
	}
	for name, src := range map[string]string{"stylesheet": readCSS(t, embeddedCSS)} {
		for _, p := range [][2]string{{".ob-waiting", ".ob-stalled"}, {".mk-perm", ".mk-stall"}} {
			a, b := fillOf(src, p[0]), fillOf(src, p[1])
			if a == "" || b == "" || a == b {
				t.Errorf("%s: %s is %q and %s is %q: they must both be set and differ", name, p[0], a, p[1], b)
			}
		}
	}
}
