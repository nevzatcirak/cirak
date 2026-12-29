package dashboard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-S2 (D174, D175, D178): Settings is one page of rows over what exists.

func settingsHandler() http.Handler {
	m := pubModel()
	m.Publish.OperatorOn = true
	return NewHandlerOptions(NullSource{}, nil, Options{
		Projects:  fakeProjectPages{m: m},
		Profiles:  &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{{Name: "claude"}, {Name: "opencode"}}}},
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
	// signing in, publishing, accounts, (workers), machines, chats, health, appearance
	if got := strings.Join(ids, " "); got != "set-signin set-publishing set-accounts set-workers set-machines set-chats set-health set-appearance" {
		t.Errorf("rows: %s", got)
	}
	for _, want := range []string{
		`<a class="srow" href="/signin"><span class="sname">Signing in</span><span class="sval">On, login.example.org</span></a>`,
		`<a class="srow" href="/settings/publishing"><span class="sname">GitHub publishing</span><span class="sval">On</span></a>`,
		`<a class="srow" href="/profiles"><span class="sname">Accounts for agents</span><span class="sval">claude, opencode</span></a>`,
		`<a class="srow" href="/health"><span class="sname">Server health</span>`,
		`<code>cirak machine join</code>`, `<code>cirak connect</code>`, `id="theme-row"`, "Light or dark, on this device",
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
	id := regexp.MustCompile(`<button[^>]* id="([^"]+)"`).FindStringSubmatch(row)
	if id == nil || id[1] == "theme" || !strings.Contains(string(js), "'"+id[1]+"'") || !strings.Contains(string(js), "'theme'") {
		t.Errorf("row %q, id %v: not wired by theme.js", row, id)
	}
}

// FIX-2377-2 (review #2411 P2-1): a row says only what was read. Machines and connected chats have no reader yet: they say so and name the command, never a state.
func TestS2MachinesAndChatsSayNoStateNobodyRead(t *testing.T) {
	_, body := settingsGet(t, settingsHandler(), "/settings")
	for _, id := range []string{"set-machines", "set-chats"} {
		li := between(t, body, `<li id="`+id+`">`, `</li>`)
		if !strings.Contains(li, `<span class="sval">Not shown yet</span>`) || !strings.Contains(li, "<code>cirak ") {
			t.Errorf("%s: %s", id, li)
		}
		for _, claim := range []string{"Claude", "This server"} {
			if strings.Contains(li, claim) {
				t.Errorf("%s states %q, which nobody read", id, claim)
			}
		}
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
		{"no source", NullSource{}, "No data from the Bridge", "All good"},
		{"read failed", &fakeSource{healthErr: errors.New("down")}, "Could not be read just now", "All good"},
		{"one unreachable", &fakeSource{health: reach("reachable", "unreachable")}, "A harness is unreachable, version 1.2.3", "All good"},
		{"nothing read yet", &fakeSource{health: reach("not read", "not read")}, "Not read yet, version 1.2.3", "All good"},
		{"all reachable", &fakeSource{health: reach("reachable", "reachable")}, "All good, version 1.2.3", "unreachable"},
		{"no version", &fakeSource{health: Health{Reach: []Reachability{{Harness: "opencode", State: "reachable"}}}}, "All good", "version"},
		// P2-A of #2428: the three other states of internal/mcp/dashsource.go (claudeReach) beside a reachable OpenCode. "All good" only when every listed harness is reachable.
		{"claude unavailable (error)", &fakeSource{health: reach("reachable", "unavailable (error)")}, "A harness is unavailable, version 1.2.3", "All good"},
		{"claude unavailable (budget)", &fakeSource{health: reach("reachable", "unavailable (budget)")}, "A harness is unavailable, version 1.2.3", "All good"},
		{"claude not read", &fakeSource{health: reach("reachable", "not read")}, "A harness is not read yet, version 1.2.3", "All good"},
		{"opencode not read, claude reachable", &fakeSource{health: reach("not read", "reachable")}, "A harness is not read yet, version 1.2.3", "All good"},
		{"unreachable outranks unavailable", &fakeSource{health: reach("unreachable", "unavailable (error)")}, "A harness is unreachable, version 1.2.3", "unavailable"},
		{"unavailable outranks not read", &fakeSource{health: reach("not read", "unavailable (budget)")}, "A harness is unavailable, version 1.2.3", "not read"},
		{"a state nobody named", &fakeSource{health: reach("reachable", "wat")}, "A harness is not read yet, version 1.2.3", "All good"},
		// P3-A of #2428: the version is capped at 40 characters, not shown whole.
		{"version capped at 40", &fakeSource{health: Health{Version: strings.Repeat("v", 40) + "TAIL", Reach: []Reachability{{Harness: "opencode", State: "reachable"}}}}, "All good, version " + strings.Repeat("v", 40), "TAIL"},
	} {
		got := row(c.src)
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

// P3-5 and P3-1 of #2411: no profile yet is said; Appearance does not claim a state it does not know.
func TestS2NoProfilesIsSaidAndAppearanceClaimsNoState(t *testing.T) {
	h := NewHandlerOptions(NullSource{}, nil, Options{Profiles: &fakeProfiles{}})
	_, body := settingsGet(t, h, "/settings")
	if !strings.Contains(between(t, body, `<li id="set-accounts">`, `</li>`), `<span class="sval">None yet</span>`) {
		t.Error("no profile is not said")
	}
	if strings.Contains(body, "Follows your device") {
		t.Error("Appearance says Follows your device, which stays true or false by the person's choice")
	}
}

// P3-2 of #2411: without publishing the page says so under its title, not nothing.
func TestS2ThePublishingPageSaysWhenPublishingIsNotSetUp(t *testing.T) {
	w, body := getProjects(t, projectModel(), "/settings/publishing") // projectModel has no Publish
	if w.Code != 200 || !strings.Contains(body, `<h1 id="h-main">GitHub publishing</h1>`) || !strings.Contains(body, "publish.enabled") {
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
	for level, want := range map[string]string{"refuse": "All good, version 1.2.3; the disk is too full for agents", "warn": "All good, version 1.2.3; the disk is nearly too full for agents"} {
		if got := row(disk(level)); !strings.Contains(got, `<span class="sval">`+want+"<") {
			t.Errorf("%s: %s", level, got)
		}
	}
	for _, level := range []string{"ok", "unverified"} {
		if got := row(disk(level)); strings.Contains(got, "the disk") {
			t.Errorf("%s: %s", level, got)
		}
	}
	if got := row([]DataNotice{{Label: "OpenCode data", Level: "refuse", Text: "bad"}}); strings.Contains(got, "the disk") {
		t.Errorf("another notice's refusal: %s", got)
	}
	if got := row(nil); !strings.Contains(got, `<span class="sval">All good, version 1.2.3<`) {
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
		if got := page("refuse", target); !strings.Contains(got, `<span class="chip chip--error" title="`) || !strings.Contains(got, ">Disk too full for agents<") {
			t.Errorf("%s with the disk full: no chip", target)
		}
		if got := page("warn", target); !strings.Contains(got, ">Disk nearly full<") || strings.Contains(got, "Disk too full") || !strings.Contains(got, `chip chip--warn`) {
			t.Errorf("%s with the disk nearly full: wrong chip", target)
		}
		for _, level := range []string{"ok", "unverified"} {
			if got := page(level, target); strings.Contains(got, "Disk too full") || strings.Contains(got, "Disk nearly full") {
				t.Errorf("%s with level %s: a chip", target, level)
			}
		}
	}
}
