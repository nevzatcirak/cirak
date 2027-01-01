package dashboard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// CONSOLE-S2 (D174, D175, D178): Settings is one page of rows over what exists.

func settingsHandler() http.Handler {
	m := pubModel()
	m.Publish.OperatorOn = true
	m.Rows[0].PublishOn = true // CONSOLE-FIT-5: "On for api"
	return NewHandlerOptions(NullSource{}, nil, Options{
		Projects:  fakeProjectPages{m: m},
		Profiles:  &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: "claude", Secrets: []ProfileSecretRow{{Name: "claude_oauth_token"}}}, {Name: "opencode", OpenCode: "{}"}}}},
		Signin:    fakeSignin{inMenu: true, m: LoginPageModel{SignIn: true, Issuer: "login.example.org", State: "on", Mode: "both"}},
		WorkerAdd: &fakeAdd{},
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
	// signing in, publishing, accounts, (workers), appearance (Machines is left out until it works on this Bridge: CONSOLE-LIVE-27; CONSOLE-FIT-5: connected chats have no reader, so
	// no row, and Server health is away while its reading was not made, which a NullSource never makes)
	if got := strings.Join(ids, " "); got != "set-signin set-publishing set-accounts set-workers set-appearance" {
		t.Errorf("rows: %s", got)
	}
	for _, want := range []string{
		`<a class="srow" href="/signin" data-pane><span class="sname">Signing in</span><span class="sval">login.example.org</span></a>`,
		`<a class="srow" href="/settings/publishing" data-pane><span class="sname">GitHub publishing</span><span class="sval">On for api</span></a>`,
		`<a class="srow" href="/profiles" data-pane><span class="sname">Accounts for agents</span><span class="sval">Claude, OpenCode</span></a>`,
		`<details class="theme-row"><summary class="srow"><span class="sname">Appearance</span><span class="sval" id="theme-now">Follows your device</span></summary>`, `<p class="snote theme-pick" id="theme-pick" hidden>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	for _, gone := range []string{"set-chats", "set-machines", "Not shown yet", "cirak connect", ">Theme</button>"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still has %q", gone)
		}
	}
	if strings.Contains(body, "Read-only") {
		t.Error("the word Read-only is on the page")
	}
	if !strings.Contains(oldNav(body), `<a href="/settings" aria-current="page">Settings</a>`) || strings.Count(body, ` aria-current="page"`) != 1 {
		t.Error("Settings is not the one current item")
	}
	if strings.Count(body, `id="theme"`) != 0 || strings.Count(body, `id="theme-pick"`) != 1 {
		t.Error("the theme choice is not the one Appearance row")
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
	for _, kept := range []string{"set-appearance"} {
		if !strings.Contains(body, kept) {
			t.Errorf("a bare console lacks %s", kept)
		}
	}
	if strings.Contains(body, "set-health") || strings.Contains(body, "set-chats") {
		t.Error("a bare console has a row of no reading")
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
		Profiles: &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: `<script>alert(1)</script>`, Secrets: []ProfileSecretRow{{Name: "claude_oauth_token", Expires: time.Now().Add(48 * time.Hour)}}}, {Name: long, Secrets: []ProfileSecretRow{{Name: "claude_credentials", Expires: time.Now().Add(96 * time.Hour)}}}}}},
		Signin:   fakeSignin{inMenu: true, m: LoginPageModel{SignIn: true, Issuer: `"><img src=x onerror=1>` + long}},
	})
	_, body := settingsGet(t, h, "/settings")
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "<img src=x") || strings.Contains(body, long) {
		t.Error("a value is not escaped or not capped")
	}
	if !strings.Contains(body, "The Claude login of &lt;script&gt;") {
		t.Error("the login block's profile name is not escaped")
	}
}

// D174 (1): the word is gone from every page of the console, not only from the new one. "Read-only" here is the HEADER word (the badge that said the console cannot change anything);
// the lower-case "the Bridge is read-only" of a refusal sentence in connections.go is a condition of the Bridge, a different thing, and this test (it looks for the capitalised word) leaves it.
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
	ids := regexp.MustCompile(`<button[^>]* id="([^"]+)"`).FindAllStringSubmatch(row, -1)
	if len(ids) != 3 {
		t.Fatalf("row %q: %d buttons", row, len(ids))
	}
	for _, id := range append(ids, []string{"", "theme-pick"}, []string{"", "theme-now"}) {
		if !strings.Contains(string(js), "'"+id[1]+"'") || !strings.Contains(row, `id="`+id[1]+`"`) {
			t.Errorf("%s: not wired by theme.js", id[1])
		}
	}
}

// FIX-2377-2 (review #2411 P2-1), CONSOLE-FIT-5: a row says only what was read. Connected chats have no reader yet, so the row is not there at all.
func TestS2ChatsSayNoStateNobodyRead(t *testing.T) {
	_, body := settingsGet(t, settingsHandler(), "/settings")
	if strings.Contains(body, "Connected chats") || strings.Contains(body, "set-chats") {
		t.Error("a row of connected chats, which nobody read")
	}
}

// P3-4 of #2411: the Workers row is drawn only where the add-a-worker page has its source.
func TestS2TheWorkersRowIsDrawnOnlyWhereThePageExists(t *testing.T) {
	_, with := settingsGet(t, settingsHandler(), "/settings")
	_, without := settingsGet(t, NewHandlerOptions(NullSource{}, nil, Options{}), "/settings")
	if !strings.Contains(with, `href="/workers/add"`) || strings.Contains(without, "set-workers") {
		t.Error("the Workers row is not tied to its source")
	}
}

// P2-2 of #2411: the Server health row is a reading, not a version string.
func TestS2TheServerHealthRowIsAReadingOfTheBridge(t *testing.T) {
	row := func(src Source) string {
		_, body := settingsGet(t, NewHandlerOptions(src, nil, Options{}), "/settings")
		if !strings.Contains(body, `<li id="set-health">`) { // CONSOLE-FIT-5/6: a reading that was not made leaves the row away (and no foot link: CONSOLE-FIT-6)
			if strings.Contains(body, "own checks") {
				t.Error("the foot link of the server's checks is back")
			}
			return "(away)"
		}
		return between(t, body, `<li id="set-health">`, `</li>`)
	}
	reach := func(states ...string) Health {
		h := Health{Version: "1.2.3"}
		for i, st := range states {
			h.Reach = append(h.Reach, Reachability{Harness: []string{"opencode", "claudecode"}[i%2], State: st})
		}
		return h
	}
	for _, c := range []struct {
		name string
		src  Source
		want string
		not  string
	}{
		{"no source", NullSource{}, "(away)", "All good"},
		{"read failed", &fakeSource{healthErr: errors.New("down")}, "(away)", "All good"},
		{"one unreachable", &fakeSource{health: reach("reachable", "unreachable")}, "A harness is unreachable", "All good"},
		{"nothing read yet", &fakeSource{health: reach("not read", "not read")}, "(away)", "All good"},
		{"all reachable", &fakeSource{health: reach("reachable", "reachable")}, "All good", "unreachable"},
		{"no version", &fakeSource{health: Health{Reach: []Reachability{{Harness: "opencode", State: "reachable"}}}}, "All good", "version"},
		// P2-A of #2428: the three other states of internal/mcp/dashsource.go (claudeReach) beside a reachable OpenCode. "All good" only when every listed harness is reachable.
		{"claude unavailable (error)", &fakeSource{health: reach("reachable", "unavailable (error)")}, "A harness is unavailable", "All good"},
		{"claude unavailable (budget)", &fakeSource{health: reach("reachable", "unavailable (budget)")}, "A harness is unavailable", "All good"},
		{"claude not read", &fakeSource{health: reach("reachable", "not read")}, "A harness is not read yet", "All good"},
		{"opencode not read, claude reachable", &fakeSource{health: reach("not read", "reachable")}, "A harness is not read yet", "All good"},
		{"unreachable outranks unavailable", &fakeSource{health: reach("unreachable", "unavailable (error)")}, "A harness is unreachable", "unavailable"},
		{"unavailable outranks not read", &fakeSource{health: reach("not read", "unavailable (budget)")}, "A harness is unavailable", "not read"},
		{"a state nobody named", &fakeSource{health: reach("reachable", "wat")}, "A harness is not read yet", "All good"},
		// CONSOLE-LIVE-28 item 6: the version is on the health page only, never in Settings.
		{"version is not on Settings", &fakeSource{health: Health{Version: "vvvvTAIL", Reach: []Reachability{{Harness: "opencode", State: "reachable"}}}}, "All good", "vvvv"},
	} {
		got := row(c.src)
		if c.want == "(away)" {
			if got != c.want {
				t.Errorf("%s: a row of no reading: %s", c.name, got)
			}
			continue
		}
		if !strings.Contains(got, `<span class="sval">`+c.want+"<") || strings.Contains(got, c.not) {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// The strings the table above uses for Claude are the ones the source really makes (claudeReach), so a rename there fails here.
func TestS2TheHealthStatesAreTheRealSourcesOwn(t *testing.T) {
	b, err := os.ReadFile("../mcp/dashsource.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{`"unavailable (budget)"`, `"unavailable (error)"`, `"not read"`, `"reachable"`} {
		if !strings.Contains(string(b), w) {
			t.Errorf("internal/mcp/dashsource.go no longer says %s", w)
		}
	}
}

// P3-5 of #2411: no profile yet is said. CONSOLE-FIT-5 (C-Settings) replaced P3-1: the row says "Follows your device", and theme.js writes the stored choice into the same span when
// the page loads; without the script no stored choice applies either, so the words are true in both cases.
func TestS2NoProfilesIsSaidAndAppearanceSaysWhatApplies(t *testing.T) {
	h := NewHandlerOptions(NullSource{}, nil, Options{Profiles: &fakeProfiles{}})
	_, body := settingsGet(t, h, "/settings")
	if !strings.Contains(between(t, body, `<li id="set-accounts">`, `</li>`), `<span class="sval">None yet</span>`) {
		t.Error("no profile is not said")
	}
	if !strings.Contains(body, `<span class="sval" id="theme-now">Follows your device</span>`) {
		t.Error("Appearance does not say Follows your device in the span the script corrects")
	}
}

// P3-2 of #2411: without publishing the page says so under its title, not nothing.
func TestS2ThePublishingPageSaysWhenPublishingIsNotSetUp(t *testing.T) {
	w, body := getProjects(t, projectModel(), "/settings/publishing") // projectModel has no Publish
	if w.Code != 200 || !strings.Contains(body, `<h1 id="h-main">GitHub</h1>`) || !strings.Contains(body, "Publishing is not switched on for this Bridge.") {
		t.Errorf("%d: %s", w.Code, between(t, body, `<main`, `</main>`))
	}
}

// START-SPACE (task #2505): the Server health row says so when the disk that holds the workspaces is too full for agents, whatever else it reads; "ok" and unverified notices change nothing.
func TestTheServerHealthRowSaysWhenTheDiskIsTooFullForAgents(t *testing.T) {
	src := &fakeSource{health: Health{Version: "1.2.3", Reach: []Reachability{{Harness: "opencode", State: "reachable"}}}}
	row := func(n []DataNotice) string {
		h := NewHandlerOptions(src, nil, Options{DataNotice: func() []DataNotice { return n }})
		_, body := settingsGet(t, h, "/settings")
		return between(t, body, `<li id="set-health">`, `</li>`)
	}
	disk := func(level string) []DataNotice {
		return []DataNotice{{Label: "OpenCode data", Level: "ok", Text: "fine"}, {Label: "Disk for workspaces", Level: level, Text: "x"}}
	}
	// LIVE-EYES-31 item 4 (#3040): one truth with Home ("Server needs a look"): the row never says "All good" over a host check that refuses or warns, and the check's own text, which says what to do, comes first.
	for _, level := range []string{"refuse", "warn"} {
		if got := row(disk(level)); !strings.Contains(got, `<span class="sval">Server needs a look: x<`) || strings.Contains(got, "All good") {
			t.Errorf("%s: %s", level, got)
		}
	}
	if got := row([]DataNotice{{Label: "Disk for workspaces", Level: "warn", Text: "x"}, {Label: "Other", Level: "refuse", Text: "bad"}}); !strings.Contains(got, `Server needs a look: bad<`) {
		t.Errorf("a refusal comes before a warning: %s", got)
	}
	bad := &fakeSource{health: Health{Version: "1.2.3", Reach: []Reachability{{Harness: "opencode", State: "unreachable"}}}}
	hb := NewHandlerOptions(bad, nil, Options{DataNotice: func() []DataNotice { return disk("warn") }})
	if _, body := settingsGet(t, hb, "/settings"); !strings.Contains(between(t, body, `<li id="set-health">`, `</li>`), "Server needs a look: x. A harness is unreachable<") {
		t.Errorf("a harness that is unreachable stays said after the check: %s", between(t, body, `<li id="set-health">`, `</li>`))
	}
	for _, level := range []string{"ok", "unverified"} {
		if got := row(disk(level)); strings.Contains(got, "the disk") {
			t.Errorf("%s: %s", level, got)
		}
	}
	if got := row([]DataNotice{{Label: "OpenCode data", Level: "refuse", Text: "bad"}}); !strings.Contains(got, "Server needs a look: bad<") {
		t.Errorf("another notice's refusal is a look too, as on Home: %s", got)
	}
	if got := row(nil); !strings.Contains(got, `<span class="sval">All good<`) {
		t.Errorf("no notices: %s", got)
	}
}

// START-SPACE (task #2505): every page, Home included, shows a chip in its top bar when the disk that holds the workspaces is too full for agents, so the person learns it before pressing Start.
func TestEveryPageShowsAChipWhenTheDiskIsTooFullForAgents(t *testing.T) {
	src := &fakeSource{health: Health{Version: "1.2.3", Reach: []Reachability{{Harness: "opencode", State: "reachable"}}}}
	page := func(level, target string) string {
		n := []DataNotice{{Label: "Disk for workspaces", Level: level, Text: "x"}}
		_, body := settingsGet(t, NewHandlerOptions(src, nil, Options{DataNotice: func() []DataNotice { return n }}), target)
		return body
	}
	for _, target := range []string{"/", "/settings", "/health", "/executions"} {
		if got := page("refuse", target); !strings.Contains(got, `<span class="chip chip--error tok-row" title="`) || !strings.Contains(got, ">Disk too full for agents<") {
			t.Errorf("%s with the disk full: no chip", target)
		}
		if got := page("warn", target); !strings.Contains(got, ">Disk nearly full<") || strings.Contains(got, "Disk too full") || !strings.Contains(got, `chip chip--warn tok-row`) {
			t.Errorf("%s with the disk nearly full: wrong chip", target)
		}
		for _, level := range []string{"ok", "unverified"} {
			if got := page(level, target); strings.Contains(got, "Disk too full") || strings.Contains(got, "Disk nearly full") {
				t.Errorf("%s with level %s: a chip", target, level)
			}
		}
	}
}
