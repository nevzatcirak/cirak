package dashboard

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-FIT-4 (D190): Home, a project and the Projects list as the approved screens show them. The fixture is the one of the approved content (fit_fixture_test.go).

func TestFit4HomeHasNoRefreshBarAndRenewsItself(t *testing.T) {
	b := fitGet(fitHandler(), "/")
	for _, gone := range []string{">Refresh</a>", "Updated <time", `id="status"`, "Everything since the Bridge started", "<h2 id=\"h-repos\">"} {
		if strings.Contains(b, gone) {
			t.Errorf("Home still has %q", gone)
		}
	}
	if !strings.Contains(b, `<meta http-equiv="refresh" content="60">`) {
		t.Error("Home does not renew itself")
	}
	if strings.Contains(fitGet(fitHandler(), "/history"), `http-equiv="refresh"`) || strings.Contains(fitGet(fitHandler(), "/projects"), `http-equiv="refresh"`) {
		t.Error("another page reloads itself")
	}
}

func TestFit4TheNamesOfHomeHaveACapitalAndEveryNeedIsCounted(t *testing.T) {
	b := fitGet(fitHandler(), "/")
	for _, want := range []string{"hree things wait for you", "Hopper asks for a permission", "Hopper fixed the stuck worker"} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	if strings.Contains(b, "hopper asks") || strings.Contains(b, "more are not listed") {
		t.Error("a lower-case name, or a count of needs that are listed")
	}
}

func TestFit4AProjectIsRowsThatOpenTheAgentWithTheirWordAtTheRight(t *testing.T) {
	b := fitGet(fitHandler(), "/projects/cirak")
	for _, want := range []string{
		`<a class="arow arow--on" href="/projects/cirak/login-keycloak/kindi">`, `<span class="sname">Kindi</span><span class="akind" lang="en">Security</span><span class="label">Testing sign-in with Keycloak</span></span><span class="sval">14 min</span></a>`,
		`<span class="sname">Sinan</span><span class="akind" lang="en">Architecture</span><span class="label">Designed the sign-out</span></span><span class="sval">Today</span></a>`,
		`data-act="stop" data-ws="ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"`, `data-act="start" data-ws="ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	for _, gone := range []string{"Details", `<span class="chip">stopped</span>`, "Running</", " · cloned", "session_ready", "· branch "} {
		if strings.Contains(b, gone) {
			t.Errorf("the project page still says %q", gone)
		}
	}
	if strings.Count(b, `<span class="chip">`) != 0 {
		t.Error("a chip stands beside a Start or Stop button")
	}
	// Start and Stop stand in the head of their workspace, at the right of its name
	if !regexp.MustCompile(`(?s)<h2>stuck-worker</h2>(<span class="label ws-state">[^<]*</span>)?<span class="ws-tools">.*?data-act="start"`).MatchString(b) {
		t.Error("Start is not at the right of the workspace's name")
	}
}

func TestFit4LimitsAndPublishingAreOneClosedRowEach(t *testing.T) {
	b := fitGet(fitHandler(), "/projects/cirak")
	for _, want := range []string{`<details class="drow limits"><summary><span class="sname">Limits</span><span class="sval">4 GB, 2 cores</span></summary>`, `<details class="drow pubrow"><summary><span class="sname">Publishing</span><span class="sval">On</span></summary>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	if strings.Contains(b, `<details class="drow limits" open`) || strings.Contains(b, `<details class="drow pubrow" open`) {
		t.Error("a row is open")
	}
	// the form of the limits is inside its row (before the next row opens)
	i := strings.Index(b, `class="drow limits"`)
	j := i + strings.Index(b[i:], `</details>`) // LAYOUT-2: publishing stands before the limits now; the row ends where its details end
	if f := strings.Index(b, `id="pl-form"`); f < i || f > j {
		t.Error("the limits form is outside the Limits row")
	}
}

func TestFit4TheLinksOfThePageAreTheActionColourWithoutAnUnderlineAndTheFrameHasSideMargins(t *testing.T) {
	css := readCSS(t, embeddedCSS)
	for _, want := range []string{".back a { display: inline-flex; align-items: center; font-size: 0.9375rem; font-weight: 500; line-height: 44px; color: var(--primary); }", ".foot a { text-decoration: none; }", "padding-inline: var(--side);", "margin: 14px 0 18px;"} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
}

func TestFit4NotAProjectYetAndNoProjectAreOneClosedLineAtTheFoot(t *testing.T) {
	src := &fakeSource{rows: []Session{{Harness: "claudecode", ID: "s1", Title: "t", Root: "/srv/clones/scratch", LifecycleRoot: "/srv/clones/scratch", State: "idle"}}}
	w := httptest.NewRecorder()
	NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: projectModel()}}).ServeHTTP(w, httptest.NewRequest("GET", "/projects", nil))
	b := w.Body.String()
	i := strings.Index(b, `<details class="rest" id="pj-rest"><summary>Not in a project</summary>`)
	if i < 0 {
		t.Fatalf("no closed line at the foot: %d", w.Code)
	}
	if strings.Count(b, `id="pj-rest"`) != 1 || strings.Index(b, `id="pj-list"`) > i || strings.Index(b, `id="h-notyet"`) < i {
		t.Error("the closed line is not one, under the list, with the repositories inside")
	}
	if strings.Contains(b, `id="pj-rest" open`) {
		t.Error("the closed line is open")
	}
}
