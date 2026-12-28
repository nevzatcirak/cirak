package dashboard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-S2 (D174, D175, D178): Settings is one page of rows over what exists.

func settingsHandler() http.Handler {
	m := pubModel()
	m.Publish.OperatorOn = true
	return NewHandlerOptions(NullSource{}, nil, Options{
		Projects: fakeProjectPages{m: m},
		Profiles: &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: "claude"}, {Name: "opencode"}}}},
		Signin:   fakeSignin{inMenu: true, m: LoginPageModel{SignIn: true, Issuer: "login.example.org", State: "on", Mode: "both"}},
	})
}

func settingsGet(t *testing.T, h http.Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}

func TestS2SettingsIsOnePageOfSevenRowsInTheApprovedOrder(t *testing.T) {
	code, body := settingsGet(t, settingsHandler(), "/settings")
	if code != 200 || !strings.Contains(body, `<h1 id="h-main">Settings</h1>`) {
		t.Fatalf("%d", code)
	}
	var ids []string
	for _, m := range regexp.MustCompile(`<li id="(set-[a-z]+)">`).FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	// signing in, publishing, accounts, (workers), machines, chats, health, appearance
	if got := strings.Join(ids, " "); got != "set-signin set-publishing set-accounts set-workers set-machines set-chats set-health set-appearance" {
		t.Errorf("rows: %s", got)
	}
	for _, want := range []string{
		`<a class="srow" href="/signin"><span class="sname">Signing in</span><span class="sval">On, login.example.org</span></a>`,
		`<a class="srow" href="/settings/publishing"><span class="sname">GitHub publishing</span><span class="sval">On</span></a>`,
		`<a class="srow" href="/profiles"><span class="sname">Accounts for agents</span><span class="sval">claude, opencode</span></a>`,
		`<a class="srow" href="/health"><span class="sname">Server health</span>`,
		`<code>cirak machine join</code>`, `<code>cirak connect</code>`, `id="theme-row"`, "Follows your device",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	// the two rows that have no page yet are not links
	for _, id := range []string{"set-machines", "set-chats"} {
		li := between(t, body, `<li id="`+id+`">`, `</li>`)
		if strings.Contains(li, "<a ") {
			t.Errorf("%s is a link although it has no page: %s", id, li)
		}
	}
	if strings.Contains(body, "Read-only") {
		t.Error("the word Read-only is on the page")
	}
	if !strings.Contains(body, `<a href="/settings" aria-current="page">Settings</a>`) || strings.Count(body, ` aria-current="page"`) != 2 {
		t.Error("the place and the page of its section row are not the two current items")
	}
	if strings.Count(body, `id="theme"`) != 1 {
		t.Error("the page has two elements with the id theme")
	}
}

func TestS2SettingsOnlyHasTheRowsThatExistAndSaysSoWhenAHelperFails(t *testing.T) {
	code, body := settingsGet(t, NewHandlerOptions(NullSource{}, nil, Options{}), "/settings")
	if code != 200 {
		t.Fatal(code)
	}
	for _, gone := range []string{"set-signin", "set-publishing", "set-accounts"} {
		if strings.Contains(body, gone) {
			t.Errorf("a bare console has the row %s", gone)
		}
	}
	for _, kept := range []string{"set-machines", "set-chats", "set-health", "set-appearance"} {
		if !strings.Contains(body, kept) {
			t.Errorf("a bare console lacks the row %s", kept)
		}
	}
	// a source that fails is said in words, never as an empty value
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{err: errors.New("down")}, Signin: fakeSignin{inMenu: true, err: errors.New("down")}})
	_, body = settingsGet(t, h, "/settings")
	if strings.Count(body, "Could not be read just now") != 2 {
		t.Errorf("failing sources: %s", between(t, body, `<ul class="srows">`, `</ul>`))
	}
}

func TestS2SettingsValuesAreTextAndCapped(t *testing.T) {
	long := strings.Repeat("x", 500)
	h := NewHandlerOptions(NullSource{}, nil, Options{
		Profiles: &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: `<script>alert(1)</script>`}, {Name: long}, {Name: "c"}, {Name: "d"}, {Name: "e"}}}},
		Signin:   fakeSignin{inMenu: true, m: LoginPageModel{SignIn: true, Issuer: `"><img src=x onerror=1>` + long}},
	})
	_, body := settingsGet(t, h, "/settings")
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "<img src=x") || strings.Contains(body, long) {
		t.Error("a value is not escaped or not capped")
	}
	if !strings.Contains(body, "…") {
		t.Error("more than three accounts are not said as more")
	}
}

// D174 (1): the word is gone from every page of the console, not only from the new one.
func TestS2NoPageSaysReadOnly(t *testing.T) {
	for _, target := range []string{"/", "/sessions", "/executions", "/catalog", "/audit", "/health", "/settings", "/settings/publishing", "/profiles", "/signin", "/projects", "/workers/add"} {
		code, body := settingsGet(t, settingsHandler(), target)
		if code != 200 {
			t.Errorf("%s: %d", target, code)
		}
		if strings.Contains(body, "Read-only") {
			t.Errorf("%s says Read-only", target)
		}
	}
}

// Move, do not rebuild: every old address still answers, and the old Settings landing pages are rows of the new one.
func TestS2EveryOldSettingsAddressStillAnswers(t *testing.T) {
	for _, target := range []string{"/profiles", "/signin", "/health", "/projects", "/projects/api", "/workers/add"} {
		if code, _ := settingsGet(t, settingsHandler(), target); code != 200 {
			t.Errorf("%s: %d", target, code)
		}
	}
	rec := httptest.NewRecorder()
	settingsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings", nil))
	if rec.Code == 200 {
		t.Error("POST /settings is answered")
	}
}

func TestS2TheSettingsRoutesAreInTheGateTable(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Routes(NullSource{}) {
		if r.Path == "/settings" || r.Path == "/settings/publishing" {
			seen[r.Path] = r.Data && len(r.Methods) == 2
		}
	}
	if len(seen) != 2 || !seen["/settings"] || !seen["/settings/publishing"] {
		t.Errorf("routes: %v", seen)
	}
}

// The Appearance row's button is the one the theme script wires: its id is in the script, and the page's id is not the header's (two elements may not share one).
func TestS2TheAppearanceRowsButtonIsWiredByTheThemeScript(t *testing.T) {
	js, err := assets.ReadFile("assets/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	_, body := settingsGet(t, settingsHandler(), "/settings")
	row := between(t, body, `<li id="set-appearance">`, `</li>`)
	id := regexp.MustCompile(`<button[^>]* id="([^"]+)"`).FindStringSubmatch(row)
	if id == nil || id[1] == "theme" || !strings.Contains(string(js), "'"+id[1]+"'") || !strings.Contains(string(js), "'theme'") {
		t.Errorf("row %q, id %v: not wired by theme.js", row, id)
	}
}
