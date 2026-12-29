package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// PUB-3 part 2: the Publishing card of the project pages. The pages READ through the source; the changes are the script's POSTs to the gate.

func pubModel() ProjectPagesModel {
	m := projectModel()
	m.Publish = &PublishPage{OperatorOn: false, SameUser: true, TokenSet: true, TokenExpires: "2027-01-31"}
	return m
}

func withRow(m ProjectPagesModel, name string, p *ProjectPublish) ProjectPagesModel {
	rows := append([]ProjectPageRow(nil), m.Rows...)
	for i := range rows {
		if rows[i].Name == name {
			rows[i].Publish = p
		}
	}
	m.Rows = rows
	return m
}

func TestTheListCarriesTheTokenFormTheSwitchAndTheWordsWhereTheSwitchIs(t *testing.T) {
	w, body := getProjects(t, pubModel(), "/settings/publishing")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, want := range []string{`id="pub-card"`, `id="pub-token-form"`, `type="password"`, `autocomplete="off"`, `id="pub-expires"`, `id="pub-op-form"`, `data-on="0"`, `id="pub-one-repo"`, `id="pub-ruleset"`,
		"Switch publishing on", `id="pub-token-clear"`, `<script src="/dashboard-publish.js">`, "(write-only)",
		// said where the switch is (D152, D156)
		"CI before a person has read it", "environment with required reviewers", "A public repository needs its own explicit yes",
		"fine-grained token scoped to ONE repository", "open a draft pull request", "Contents and Pull requests read and write", "The Bridge cannot check either of them", "can still write the other branches of that one repository", "scoped to one repository", "protected by a ruleset",
		"A token is set; it expires on 2027-01-31."} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	if strings.Contains(body, "dashboard-projects.js") {
		t.Error("the list loads the limits script")
	}
	if strings.Count(body, "<script src=") != 2 { // theme.js and dashboard-publish.js
		t.Errorf("scripts: %d", strings.Count(body, "<script src="))
	}
}

func TestTheGuardsStatementsAreAskedOnlyWhereTheyApplyAndNeverWhenSwitchingOff(t *testing.T) {
	m := pubModel()
	m.Publish.SameUser = false
	_, body := getProjects(t, m, "/settings/publishing")
	if strings.Contains(body, `id="pub-one-repo"`) || strings.Contains(body, "A program that runs agents may run as the same user") {
		t.Error("the statements are asked where no harness shares the user")
	}
	m = pubModel()
	m.Publish.OperatorOn = true
	_, body = getProjects(t, m, "/settings/publishing")
	if strings.Contains(body, `id="pub-one-repo"`) || !strings.Contains(body, `data-on="1"`) || !strings.Contains(body, "Switch publishing off") {
		t.Errorf("a switch that is on asks the statements again or cannot be turned off")
	}
}

func TestTheTokenIsNeverInTheListAndTheStateIsToldInWords(t *testing.T) {
	for _, c := range []struct {
		p    PublishPage
		want string
	}{
		{PublishPage{}, "Not set up yet: no token is set. Enter it below"},
		{PublishPage{TokenSet: true, TokenUnusable: true}, "will not use it"},
		{PublishPage{TokenUnusable: true}, "will not use it"},                              // an empty 0644 file: no token, and not usable either
		{PublishPage{TokenUnusable: true, TokenNotRegular: true}, "remove it on the host"}, // a link or a directory (P3-2 of #2204)
		{PublishPage{TokenSet: true}, "A token is set; no expiry was said."},
		{PublishPage{TokenSet: true, TokenExpires: "2026-12-01", TokenExpired: true}, "expired on 2026-12-01"},
		{PublishPage{TokenSet: true, TokenExpires: "<b>x</b>"}, "A token is set; it expires on &lt;b&gt;x&lt;/b&gt;."},
	} {
		m := projectModel()
		p := c.p
		m.Publish = &p
		_, body := getProjects(t, m, "/settings/publishing")
		if !strings.Contains(body, c.want) {
			t.Errorf("%+v: lacks %q", c.p, c.want)
		}
		if strings.Contains(body, "<b>x</b>") || strings.Contains(strings.ToLower(body), "github_pat") {
			t.Errorf("%+v: unescaped text or a token shape", c.p)
		}
	}
}

func TestWithoutTheWriteSurfaceTheCardHasNoFormAndNoScript(t *testing.T) {
	m := pubModel()
	m.FormOn = false
	_, body := getProjects(t, m, "/settings/publishing")
	if strings.Contains(body, "<form") || strings.Contains(body, "dashboard-publish.js") || !strings.Contains(body, "not switched on (console.projects_socket)") {
		t.Error("a card with no write surface offers a form")
	}
	m = pubModel()
	m.Publish.Problem = true
	_, body = getProjects(t, m, "/settings/publishing")
	if strings.Contains(body, "<form") || strings.Contains(body, "dashboard-publish.js") || !strings.Contains(body, "could not be read just now") {
		t.Error("a state that cannot be read offers a switch")
	}
	m = projectModel() // a Bridge without publishing
	_, body = getProjects(t, m, "/settings/publishing")
	if !strings.Contains(body, "Publishing is not switched on for this Bridge (publish.enabled)") || strings.Contains(body, "dashboard-publish.js") || strings.Contains(body, `id="pub-token-form"`) {
		t.Error("a Bridge without publishing shows a form")
	}
}

func TestTheProjectPageShowsTheSwitchThePublicYesAndTheLastPublishes(t *testing.T) {
	rows := []PublishedRow{{Workspace: "main", Agent: "a1", Commit: "0123456789abcdef", At: "2026-12-27T10:00:00Z", Branch: "feat/cirak-main-a1"}, {Workspace: "other", Agent: "a2", Commit: "fedcba987654", At: "2026-12-27T09:00:00Z", Branch: "cirak/other/a2", Pending: true}}
	m := withRow(pubModel(), "api", &ProjectPublish{On: false, Published: rows})
	w, body := getProjects(t, m, "/projects/api")
	if w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	for _, want := range []string{`id="pub-proj-form"`, `data-project="api"`, `data-on="0"`, `id="pub-public"`, "publish to it anyway", "Switch publishing on for this project", "Publishing is switched off for this project.",
		"<code>feat/cirak-main-a1</code>", "<code>cirak/other/a2</code>", "0123456789ab", "(push not confirmed)", `id="pub-forget-0"`, `id="pub-forget-1"`, `data-ws="other"`, `data-agent="a2"`, "Forget this branch", "The branch on GitHub is not touched",
		`<script src="/dashboard-publish.js">`, `<script src="/dashboard-projects.js">`, `id="pub-proj-result"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	if strings.Contains(body, "0123456789abc") {
		t.Error("a commit is shown past twelve digits")
	}
	// on: the public yes is not asked again, and the switch offers to turn off
	m = withRow(pubModel(), "api", &ProjectPublish{On: true, PublicOK: true})
	_, body = getProjects(t, m, "/projects/api")
	if strings.Contains(body, `id="pub-public"`) || !strings.Contains(body, `data-on="1"`) || !strings.Contains(body, "Switch publishing off for this project") || !strings.Contains(body, "Nothing was published for this project yet.") {
		t.Error("an on switch")
	}
	// on for the project, off for the Bridge: said
	m = withRow(pubModel(), "api", &ProjectPublish{On: true})
	_, body = getProjects(t, m, "/projects/api")
	if !strings.Contains(body, "off for the whole Bridge: nothing is published") {
		t.Error("a project switch on under an operator switch off is not told")
	}
}

func TestAHostileRecordCannotPutMarkupOrAPathInTheProjectPage(t *testing.T) {
	rows := []PublishedRow{{Workspace: "<script>x</script>", Agent: "a1", Commit: "abc", At: "now"}, {Workspace: "main", Agent: "../x", Commit: "abc", At: "now"},
		{Workspace: "main", Agent: "a1", Commit: "<img src=x>", At: "2026-12-27T10:00:00Z<script>"}, {Workspace: "main", Agent: "a2", Commit: strings.Repeat("a", 5000), At: strings.Repeat("9", 5000)}}
	m := withRow(pubModel(), "api", &ProjectPublish{On: true, Published: rows})
	_, body := getProjects(t, m, "/projects/api")
	for _, bad := range []string{"<script>x", "<img", "../x", "a1</script>", strings.Repeat("a", 40), strings.Repeat("9", 40)} {
		if strings.Contains(body, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	if strings.Count(body, `id="pub-forget-`) != 2 {
		t.Errorf("the rows with a bad name were listed: %d buttons", strings.Count(body, `id="pub-forget-`))
	}
}

func TestTheRecordsOfTheFirstTwentyAreShownAndNoMore(t *testing.T) {
	var rows []PublishedRow
	for i := 0; i < 30; i++ {
		rows = append(rows, PublishedRow{Workspace: "main", Agent: "a" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Commit: "abc", At: "2026-12-27T10:00:00Z"})
	}
	_, body := getProjects(t, withRow(pubModel(), "api", &ProjectPublish{On: true, Published: rows}), "/projects/api")
	if got := strings.Count(body, `id="pub-forget-`); got != 20 {
		t.Errorf("%d rows", got)
	}
}

func TestTheProjectCardOffersNothingWhenItsRecordCannotBeRead(t *testing.T) {
	m := withRow(pubModel(), "api", &ProjectPublish{Problem: true})
	_, body := getProjects(t, m, "/projects/api")
	if strings.Contains(body, `id="pub-proj-form"`) || strings.Contains(body, `id="pub-forget-`) || !strings.Contains(body, "could not be read just now") {
		t.Error("a record that cannot be read offers a switch or a forget")
	}
}

// CONSOLE-S2 (D174): the token and the operator's switch left the list of projects; they are on Settings > GitHub publishing and nowhere else.
func TestThePublishingCardIsOnSettingsAndNoLongerUnderTheListOfProjects(t *testing.T) {
	_, list := getProjects(t, pubModel(), "/projects")
	for _, gone := range []string{`id="pub-card"`, `id="pub-token-form"`, `id="pub-op-form"`, "dashboard-publish.js", "The publishing token"} {
		if strings.Contains(list, gone) {
			t.Errorf("the list of projects still has %q", gone)
		}
	}
	w, page := getProjects(t, pubModel(), "/settings/publishing")
	if w.Code != 200 || !strings.Contains(page, `<h1 id="h-main">GitHub publishing</h1>`) || !strings.Contains(page, `id="pub-token-form"`) || !strings.Contains(page, `aria-current="page">Publishing</a>`) {
		t.Errorf("settings/publishing: %d", w.Code)
	}
	// the project's own switch stays on the project's page
	_, one := getProjects(t, withRow(pubModel(), "api", &ProjectPublish{}), "/projects/api")
	if !strings.Contains(one, `id="pub-card"`) || strings.Contains(one, `id="pub-token-form"`) {
		t.Error("the project page lost its own publishing card, or has the token form")
	}
	// without a source the page does not exist
	h := NewHandlerOptions(NullSource{}, nil, Options{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/settings/publishing", nil))
	if rec.Code != 404 {
		t.Errorf("without projects: %d", rec.Code)
	}
}
