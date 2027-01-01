package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// LIVE-2 (#3002, D245): the live map's answer says for each agent its link, its face (or its letter) and whether it waits for the person: the map draws only what the answer says.

const liveMapSession = "4e59c1bd-4333-4a71-875d-cba9301bd4a9"

func liveMapFixture(t *testing.T, state string, archived bool) http.Handler {
	t.Helper()
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	b.Begin(steps.AgentKey(stepsWS1, "hopper"), t0)
	src := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: stepsWS1, Agents: []ProjectAgentRow{
		{Name: "hopper", Directory: "/work/hopper", Running: true, Session: liveMapSession},
		{Name: "my-helper", Directory: "/work/my-helper", Session: "ffffffff-4333-4a71-875d-cba9301bd4a9"},
	}}}}}}}
	fs := &fakeSource{rows: []Session{{Harness: "claudecode", ID: liveMapSession, Title: "t", Root: "/work/hopper", State: state, Archived: archived, LastActivity: t0}}}
	return NewHandlerOptions(fs, nil, Options{Projects: src, Live: &stepsSource{board: b}, LiveMachine: "box-1"})
}

type liveMapBody struct {
	Agents []struct {
		Agent, State, Href, Face, Letter string
		Waiting                          bool
	}
}

func liveMapGet(t *testing.T, h http.Handler) liveMapBody {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/state/live", nil)
	r.Header.Set(operatorHeader, "alice")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var b liveMapBody
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &b) != nil {
		t.Fatalf("%d: %s", rec.Code, rec.Body)
	}
	return b
}

func TestTheLiveAnswerCarriesTheLinkTheFaceAndWhoWaits(t *testing.T) {
	b := liveMapGet(t, liveMapFixture(t, "waiting_for_permission", false))
	if len(b.Agents) != 2 {
		t.Fatalf("%d agents", len(b.Agents))
	}
	h, m := b.Agents[0], b.Agents[1]
	if h.Agent != "hopper" || h.Href != "/projects/api/main/hopper" || h.Face != "/faces/hopper.svg" || h.Letter != "" || !h.Waiting {
		t.Errorf("hopper: %+v", h)
	}
	if m.Href != "/projects/api/main/my-helper" || m.Face != "" || m.Letter != "M" || m.Waiting {
		t.Errorf("an agent that is no craft: %+v", m)
	}
}

func TestOnlyASessionThatAsksForAPersonMakesAnAgentWait(t *testing.T) {
	for _, c := range []struct {
		state    string
		archived bool
		want     bool
	}{{"waiting_for_input", false, true}, {"running", false, false}, {"idle", false, false}, {"waiting_for_permission", true, false}} {
		if b := liveMapGet(t, liveMapFixture(t, c.state, c.archived)); b.Agents[0].Waiting != c.want {
			t.Errorf("state %s archived %v: waiting = %v", c.state, c.archived, !c.want)
		}
	}
}

func TestTheLiveAnswerNeverCarriesASessionsIdentity(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/state/live", nil)
	r.Header.Set(operatorHeader, "alice")
	rec := httptest.NewRecorder()
	liveMapFixture(t, "waiting_for_input", false).ServeHTTP(rec, r)
	if strings.Contains(rec.Body.String(), liveMapSession) || strings.Contains(rec.Body.String(), "/work/hopper") {
		t.Errorf("the answer holds a session's id or a path: %s", rec.Body)
	}
}

func liveMapHome(t *testing.T, h http.Handler, lang string) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(operatorHeader, "alice")
	r.Header.Set(langHeader, lang)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	return rec.Body.String()
}

// Home carries the hidden live section, its words in the page's language and the script; a page without script keeps the refresh of a minute (the list of today), a page with the script does not refresh by itself.
func TestHomeCarriesTheHiddenLiveSectionWithItsWordsAndTheScript(t *testing.T) {
	h := liveMapFixture(t, "idle", false)
	en := liveMapHome(t, h, "en")
	for _, w := range []string{`<section id="live"`, ` hidden>`, `id="live-svg"`, `id="live-vm"`, `id="live-vl"`, `id="live-now"`, `id="live-feed"`, `id="live-words"`, `src="/dashboard-live.js"`, `<noscript><meta http-equiv="refresh" content="60"></noscript>`, `"state.waiting":"Waiting for you"`} {
		if !strings.Contains(en, w) {
			t.Errorf("Home lacks %q", w)
		}
	}
	if strings.Contains(strings.ReplaceAll(en, `<noscript><meta http-equiv="refresh" content="60"></noscript>`, ""), `http-equiv="refresh"`) {
		t.Error("a page with the live script also refreshes by itself")
	}
	if tr := liveMapHome(t, h, "tr"); !strings.Contains(tr, `"state.waiting":"Sizi bekliyor"`) {
		t.Error("the Turkish page does not carry the Turkish words")
	}
}

func TestAHomeWithNothingToShowHasNoLiveSectionAndKeepsItsRefresh(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(operatorHeader, "alice")
	rec := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, Options{}).ServeHTTP(rec, r)
	b := rec.Body.String()
	if strings.Contains(b, `id="live"`) || strings.Contains(b, "dashboard-live.js") || !strings.Contains(b, `<meta http-equiv="refresh" content="60">`) {
		t.Error("an empty Home draws no map and keeps its refresh")
	}
}

// FIX-3041 item 3 (#3050): dashboard.css has no room and its cap stays; the live map's rules are a stylesheet of their own that only a Home with the live section links, and the page's own stylesheet carries none of them.
func TestTheLiveMapsRulesAreInAStylesheetOfTheirOwnThatOnlyItsHomeLinks(t *testing.T) {
	h := liveMapFixture(t, "idle", false)
	if b := liveMapHome(t, h, "en"); !strings.Contains(b, `<link rel="stylesheet" href="/dashboard-live.css">`) {
		t.Error("Home with the live section does not link its stylesheet")
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(operatorHeader, "alice")
	rec := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, Options{}).ServeHTTP(rec, r)
	if strings.Contains(rec.Body.String(), "dashboard-live.css") {
		t.Error("a Home with no live section links the stylesheet")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/dashboard-live.css", nil))
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") || !strings.Contains(w.Body.String(), ".live-cols") || !strings.Contains(w.Body.String(), ".live-bar") {
		t.Errorf("the stylesheet: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	main := mustAsset(t, "assets/dashboard.css")
	if strings.Contains(main, ".live-") || strings.Contains(main, ".live ") {
		t.Error("dashboard.css carries the live map's rules")
	}
	if len(main) > 62*1024 { // the cap of v3s1_test.go (AGENT-WIDE, D234); this PR does not move it
		t.Errorf("dashboard.css is %d bytes, over its 62 KiB cap", len(main))
	}
	if own := mustAsset(t, "assets/dashboard-live.css"); len(own) > 4096 {
		t.Errorf("the live map's stylesheet is %d bytes: 4 KiB is its bound", len(own))
	}
}
