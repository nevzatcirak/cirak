package dashboard

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
)

// SETTINGS-FRAME (task #2845, D234): the settings and the account stand in one frame, the menu at the side from 1000 px; the menu holds only pages that exist and that the person may open.

func frameRig(opts Options) http.Handler { return NewHandlerOptions(NullSource{}, nil, opts) }

func fullFrameOptions() Options {
	m := pubModel()
	m.Publish.OperatorOn = true
	f, _ := archivesRig()
	return Options{
		Projects:     fakeProjectPages{m: m},
		Profiles:     &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: "claude"}}}},
		Signin:       fakeSignin{inMenu: true, m: LoginPageModel{SignIn: true, Issuer: "login.example.org", State: "on", Mode: "both"}},
		WorkerAdd:    &fakeAdd{},
		Machines:     machinesFixture(),
		Archives:     f,
		Audit:        &fakeAudit{entries: sampleAudit()},
		SettingsList: fakeSettingsList{[]SettingsRow{{Key: "liveness.tool_long_s", Value: "600", Source: "default", State: "changeable", Kind: "int"}}},
	}
}

var sideNavRE = regexp.MustCompile(`(?s)<nav class="snav".*?</nav>`)

// sideOf is the side menu of a page and the addresses in it, in order.
func sideOf(page string) (string, []string) {
	nav := sideNavRE.FindString(page)
	var hrefs []string
	for _, m := range regexp.MustCompile(`<a href="([^"]+)"`).FindAllStringSubmatch(nav, -1) {
		hrefs = append(hrefs, m[1])
	}
	return nav, hrefs
}

func TestEverySettingsPageStandsInTheFrameAndMarksItsOwnRow(t *testing.T) {
	h := frameRig(fullFrameOptions())
	for path, row := range map[string]string{
		"/account": "/account", "/audit": "/audit", "/profiles": "/profiles", "/workers/add": "/workers/add", "/settings/publishing": "/settings/publishing",
		"/machines": "/machines", "/signin": "/signin", "/archived": "/archived", "/settings": "", "/settings/keys": "/settings/keys",
	} {
		page := getAs(t, h, path, "ada")
		nav, hrefs := sideOf(page)
		if nav == "" {
			t.Errorf("%s: no side menu", path)
			continue
		}
		if !strings.Contains(nav, `aria-label="Settings"`) {
			t.Errorf("%s: the menu is not a landmark named Settings", path)
		}
		cur := regexp.MustCompile(`<a href="([^"]+)" aria-current="page"`).FindAllStringSubmatch(nav, -1)
		switch {
		case row == "" && len(cur) != 0:
			t.Errorf("%s: a row is marked current on the list of settings: %v", path, cur)
		case row != "" && (len(cur) != 1 || cur[0][1] != row):
			t.Errorf("%s: current rows %v, want only %s (menu %v)", path, cur, row, hrefs)
		}
		if strings.Index(page, `<nav class="snav"`) < strings.Index(page, `</header>`) || strings.Index(page, `<nav class="snav"`) > strings.Index(page, `<main`) {
			t.Errorf("%s: the menu is not between the top bar and the page", path)
		}
		if strings.Count(page, "<main") != 1 || strings.Count(page, "</main>") != 1 {
			t.Errorf("%s: the page has no single main", path)
		}
	}
}

func TestTheMenuHoldsOnlyPagesThatExistInTheWordsOfTheGroupsAndTheirOrder(t *testing.T) {
	_, hrefs := sideOf(getAs(t, frameRig(fullFrameOptions()), "/account", "ada"))
	want := []string{"/account", "/audit", "/profiles", "/workers/add", "/settings/publishing", "/machines", "/signin", "/settings/keys", "/archived"}
	if strings.Join(hrefs, " ") != strings.Join(want, " ") {
		t.Errorf("the menu\n got  %v\n want %v (no /workspaces: no docker provider here; no /health: the source reads nothing)", hrefs, want)
	}
	nav, _ := sideOf(getAs(t, frameRig(fullFrameOptions()), "/account", "ada"))
	last := -1
	for _, g := range []string{"You", "Agents", "Connections", "This Cirak"} {
		i := strings.Index(nav, `aria-label="`+g+`"`)
		if i <= last {
			t.Errorf("group %q is missing or out of order", g)
		}
		last = i
	}
}

func TestAPageThatDoesNotExistHasNoRowAndNoRowSaysSoon(t *testing.T) {
	// only the sign-in page is configured: the menu is the account and Signing in
	h := frameRig(Options{Signin: fakeSignin{inMenu: true, m: LoginPageModel{SignIn: true, Issuer: "login.example.org", State: "on", Mode: "both"}}})
	page := getAs(t, h, "/account", "ada")
	nav, hrefs := sideOf(page)
	if strings.Join(hrefs, " ") != "/account /signin" {
		t.Errorf("the menu is %v", hrefs)
	}
	for _, word := range []string{"soon", "Soon", "Not shown yet", "coming"} {
		if strings.Contains(nav, word) {
			t.Errorf("the menu says %q", word)
		}
	}
	for _, gone := range []string{`aria-label="Agents"`, `aria-label="Connections"`} {
		if strings.Contains(nav, gone) {
			t.Errorf("an empty group %s is in the menu", gone)
		}
	}
	// a request with no person has no frame at all: nothing to open
	withPersonOf(t)
	if nav, _ := sideOf(getAs(t, h, "/account", "")); nav != "" {
		t.Error("a request with no person has a side menu")
	}
}

// withPersonOf makes the console decide the person by the operator's own name for the length of a test (today every operator is the one owner): "default" is the owner, any other name a person the
// Bridge gives nothing to yet (ADR-044).
func withPersonOf(t *testing.T) {
	t.Helper()
	old := personOf
	personOf = func(op string) string {
		if op == "owner" {
			return "default"
		}
		return op
	}
	t.Cleanup(func() { personOf = old })
}

func TestTheMenuLeavesOutWhatThePersonMayNotOpen(t *testing.T) {
	withPersonOf(t)
	h := frameRig(fullFrameOptions())
	// the owner's menu is whole; a person with no right to the pages has only what the gate lets them open
	if _, hrefs := sideOf(getAs(t, h, "/account", "owner")); len(hrefs) != 9 {
		t.Errorf("the owner's menu: %v", hrefs)
	}
	if _, hrefs := sideOf(getAs(t, h, "/account", "bob")); strings.Join(hrefs, " ") != "/signin" { // the sign-in page is open to everybody (access.OpenRoutes): the one row bob may use
		t.Errorf("a person with no right to the pages has the menu %v", hrefs)
	}
	// and every row the owner has is an address the rule of the gate lets the owner open
	_, hrefs := sideOf(getAs(t, h, "/account", "owner"))
	for _, href := range hrefs {
		if !access.RouteAllowed("default", "", href) {
			t.Errorf("a row %s that the gate would refuse", href)
		}
	}
	for _, href := range hrefs {
		if access.RouteAllowed("bob", "", href) && href != "/signin" {
			t.Errorf("bob may open %s: the test no longer shows a person who may not", href)
		}
	}
}

func TestTheMenuIsInTheLanguageOfThePage(t *testing.T) {
	get := func(tag string) string {
		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.Header.Set(operatorHeader, "ada")
		req.Header.Set(langHeader, tag)
		rec := httptest.NewRecorder()
		frameRig(fullFrameOptions()).ServeHTTP(rec, req)
		return rec.Body.String()
	}
	nav, _ := sideOf(get("tr"))
	for _, w := range []string{`aria-label="Ayarlar"`, ">Hesap<", "Bu Cirak", "Bağlantılar", "Girişleri"} {
		if !strings.Contains(nav, w) {
			t.Errorf("the Turkish menu lacks %q", w)
		}
	}
	nav, _ = sideOf(get("en"))
	if !strings.Contains(nav, ">Account<") || strings.Contains(nav, "Hesap") {
		t.Error("the English menu is not English")
	}
}

func TestThePhoneKeepsTheListAndTheFrameShowsOnlyFromAThousandPixels(t *testing.T) {
	css := string(v3CSS(t))
	i := strings.Index(css, ".snav { display: none; }")
	j := strings.Index(css, "@media (min-width: 62.5rem) {\n  .sframe")
	if i < 0 || j < i {
		t.Fatal("the menu is not hidden by default and shown from 62.5rem (1000 px)")
	}
	if strings.Contains(css[j:], "max-width: 59.99rem") && strings.Index(css[j:], ".snav") > strings.Index(css[j:], "max-width: 59.99rem") {
		t.Error("the frame's rules leak below the breakpoint")
	}
	// the list of settings is still the page at /settings, with the same rows and addresses
	page := getAs(t, frameRig(fullFrameOptions()), "/settings", "ada")
	for _, id := range []string{`id="set-signin"`, `id="set-publishing"`, `id="set-accounts"`, `id="set-machines"`, `id="set-workers"`} {
		if !strings.Contains(page, id) {
			t.Errorf("the list lost %s", id)
		}
	}
}

func TestTheAccountShowsWhatThePersonDidLastFromTheRecordAndOnlyThat(t *testing.T) {
	withPersonOf(t)
	many := append(sampleAudit(), sampleAudit()...) // four lines of the owner
	other := AuditEntry{Time: t0, Event: "interrupt", Attrs: []AuditAttr{{"event", "interrupt"}, {"outcome", "accepted"}}, owner: "bob"}
	opts := fullFrameOptions()
	opts.Audit = &fakeAudit{entries: append(many, other)}
	page := getAs(t, frameRig(opts), "/account", "owner")
	sec := regexp.MustCompile(`(?s)<section class="account-did".*?</section>`).FindString(page)
	if sec == "" {
		t.Fatal("no \"What you did last\"")
	}
	if n := strings.Count(sec, `class="srow"`); n != accountDidMax {
		t.Errorf("%d lines, want the last %d", n, accountDidMax)
	}
	if !strings.Contains(sec, "Interrupt: Accepted") || !strings.Contains(sec, `<a href="/audit">Everything you did</a>`) {
		t.Errorf("the lines or the link to all of it: %s", sec)
	}
	// nothing of another person, nothing without a record
	opts.Audit = &fakeAudit{entries: []AuditEntry{other}}
	if p := getAs(t, frameRig(opts), "/account", "owner"); strings.Contains(p, `id="h-did"`) {
		t.Error("another person's line is on the account")
	}
	opts.Audit = nil
	if p := getAs(t, frameRig(opts), "/account", "owner"); strings.Contains(p, `id="h-did"`) {
		t.Error("a section with no record behind it")
	}
	// colours are changed here as on the list of settings (theme.js finds these ids), and the language is still on the page
	if p := getAs(t, frameRig(fullFrameOptions()), "/account", "owner"); !strings.Contains(p, `id="theme-pick"`) || !strings.Contains(p, `id="theme-dark"`) || !strings.Contains(p, `name="lang"`) {
		t.Error("the account has no colours or no language")
	}
}

func TestTheHealthPageStandsInTheFrameWhenTheBridgeReadsItsHealth(t *testing.T) {
	h := NewHandlerOptions(&fakeSource{health: Health{Reach: []Reachability{{Harness: "claudecode", State: "reachable"}}}}, nil, Options{Audit: &fakeAudit{entries: sampleAudit()}})
	for path, row := range map[string]string{"/health": "/health", "/audit": "/audit"} {
		nav, hrefs := sideOf(getAs(t, h, path, "ada"))
		if !strings.Contains(nav, `<a href="`+row+`" aria-current="page">`) || strings.Join(hrefs, " ") != "/account /audit /health" {
			t.Errorf("%s: the menu %v, current row %s: %s", path, hrefs, row, nav)
		}
	}
	// a Bridge that reads nothing has no Health row to lead to an empty page
	if _, hrefs := sideOf(getAs(t, frameRig(Options{}), "/account", "ada")); strings.Join(hrefs, " ") != "/account" {
		t.Errorf("the menu of a Bridge with nothing configured: %v", hrefs)
	}
}
