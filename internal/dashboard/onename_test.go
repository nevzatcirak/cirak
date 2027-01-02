package dashboard

import (
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// FIX-3245 (#3255, B's R3245-B #3249): one name per session, on every page.

func nameOnHome(t *testing.T, rows []Session, href string) string {
	t.Helper()
	body := v6Home(t, &fakeSource{rows: rows}, v6Model())
	m := regexp.MustCompile(`<a class="row[^"]*" href="` + regexp.QuoteMeta(href) + `">(?s:.*?)<b class="one">([^<]*)</b>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no row of %s on Home", href)
	}
	return m[1]
}

// P2-1: a newer session does not take an older one's name. OpenCode ids come in descending order and Claude Code's are random: the order is the time a session began, not its id.
func TestANewerSessionNeverRenamesAnOlderOne(t *testing.T) {
	t0 := v6Clock.Add(-3 * time.Hour)
	for _, harness := range []string{"opencode", "claudecode"} {
		old := Session{Harness: harness, ID: "ses_7f", Title: "Fix the build", Root: "/srv/a/one", State: "running", LastActivity: v6Clock, Created: t0}
		newer := Session{Harness: harness, ID: "ses_7e", Title: "Fix the build", Root: "/srv/a/two", State: "running", LastActivity: v6Clock, Created: t0.Add(time.Hour)} // its id sorts BEFORE the old one's
		alone := nameOnHome(t, []Session{old}, "/session/"+harness+"/ses_7f")
		both := nameOnHome(t, []Session{newer, old}, "/session/"+harness+"/ses_7f")
		if alone != both {
			t.Errorf("%s: the older session was %q alone and %q when a newer one came", harness, alone, both)
		}
		if n := nameOnHome(t, []Session{newer, old}, "/session/"+harness+"/ses_7e"); n == both {
			t.Errorf("%s: two sessions have the name %q", harness, n)
		}
	}
}

// a session before it that is archived does not rename the later one (when they did not start from the same name: the one collision a store-less name cannot keep)
func TestAnArchivedSessionBeforeItDoesNotChangeItsName(t *testing.T) {
	t0 := v6Clock.Add(-5 * time.Hour)
	first := Session{Harness: "opencode", ID: "ses_a", Title: "Job", Root: "/srv/a/one", State: "idle", LastActivity: v6Clock.Add(-time.Hour), Created: t0}
	for i := 0; ; i++ {
		id := "ses_b" + strconv.Itoa(i)
		if startName(id, map[string]bool{}) != startName(first.ID, map[string]bool{}) {
			second := Session{Harness: "opencode", ID: id, Title: "Job", Root: "/srv/a/two", State: "running", LastActivity: v6Clock, Created: t0.Add(time.Hour)}
			active := nameOnHome(t, []Session{first, second}, "/session/opencode/"+id)
			first.Archived = true
			if got := nameOnHome(t, []Session{first, second}, "/session/opencode/"+id); got != active {
				t.Errorf("archiving the first session renamed the second: %q then %q", active, got)
			}
			return
		}
	}
}

// P2-2: Home and the map's JSON take the names from one pool: a session has the same name on both, in both languages
func TestASessionHasTheSameNameOnHomeAndOnTheMap(t *testing.T) {
	h, _ := ocFixture(t)
	mapB, _ := ocGet(t, h, "alice")
	if len(mapB.Agents) == 0 {
		t.Fatal("no rows on the map")
	}
	for _, lang := range []string{"en", "tr"} {
		r := httptest.NewRequest("GET", "/?lang="+lang, nil)
		r.Header.Set(operatorHeader, "alice")
		r.Header.Set("Accept-Language", lang)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		seen := 0
		for _, a := range mapB.Agents {
			if !strings.HasPrefix(a.Href, "/session/opencode/") {
				continue
			}
			m := regexp.MustCompile(`<a class="row[^"]*" href="` + regexp.QuoteMeta(a.Href) + `">(?s:.*?)<b class="one">([^<]*)</b>`).FindStringSubmatch(body)
			if m == nil {
				continue // a row that is not on Home (it sleeps): nothing to compare
			}
			seen++
			if m[1] != a.Agent {
				t.Errorf("%s: %s is %q on Home and %q on the map", lang, a.Href, m[1], a.Agent)
			}
		}
		if seen == 0 {
			t.Errorf("%s: no session is on both", lang)
		}
	}
}

// collidingIDs are ids that start from the same name of the list: the order of naming decides which one keeps it
func collidingIDs(n int) []string {
	var out []string
	want := startName("ses_c0", map[string]bool{})
	for i := 0; len(out) < n; i++ {
		if id := "ses_c" + strconv.Itoa(i); startName(id, map[string]bool{}) == want {
			out = append(out, id)
		}
	}
	return out
}

func TestTheOrderOfNamingIsTheTimeASessionBeganThenItsId(t *testing.T) {
	ids := collidingIDs(3)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	start := startName(ids[0], map[string]bool{})
	// the same time: the lower id keeps the name; an earlier time beats a lower id; a session of no known time comes after them all
	got := sessionAgentNames([]nameIn{{ID: ids[1], Created: t0}, {ID: ids[0], Created: t0}}, nil)
	if got[ids[0]] != start || got[ids[1]] == start {
		t.Errorf("the tie: %v", got)
	}
	got = sessionAgentNames([]nameIn{{ID: ids[0], Created: t0.Add(time.Hour)}, {ID: ids[1], Created: t0}}, nil)
	if got[ids[1]] != start || got[ids[0]] == start {
		t.Errorf("the earlier session: %v", got)
	}
	got = sessionAgentNames([]nameIn{{ID: ids[0]}, {ID: ids[1], Created: t0.Add(time.Hour)}}, nil)
	if got[ids[1]] != start || got[ids[0]] == start {
		t.Errorf("no known time comes last: %v", got)
	}
}

// two sessions that start from one name: Home and the map give the older the name and the younger the next, the same on both
func TestHomeAndTheMapAgreeWhenTwoSessionsWantTheSameName(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	ids := collidingIDs(2)
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	b := steps.NewBoard()
	var rows []Session
	for i, id := range ids {
		b.Begin(steps.OpenCodeKey(id), t0)
		rows = append(rows, Session{Harness: "opencode", ID: id, Title: "Job", Root: "/srv/a/x", State: "running", LastActivity: v6Clock, Created: t0.Add(time.Duration(len(ids)-i) * time.Hour)}) // the first id is the younger
	}
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": rows}}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v6Clock }, Projects: quietPages{list: v6Model(), one: v6Model()}, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{b}})
	mapB, _ := ocGet(t, h, "alice")
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set(operatorHeader, "alice")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	home := map[string]string{}
	for _, id := range ids {
		if m := regexp.MustCompile(`<a class="row[^"]*" href="/session/opencode/` + id + `">(?s:.*?)<b class="one">([^<]*)</b>`).FindStringSubmatch(w.Body.String()); m != nil {
			home[id] = m[1]
		}
	}
	if len(home) != 2 || home[ids[0]] == home[ids[1]] {
		t.Fatalf("Home: %v", home)
	}
	for _, a := range mapB.Agents {
		for _, id := range ids {
			if a.Href == "/session/opencode/"+id && a.Agent != home[id] {
				t.Errorf("%s: Home %q, the map %q", id, home[id], a.Agent)
			}
		}
	}
}
