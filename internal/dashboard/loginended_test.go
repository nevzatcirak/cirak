package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// LOGIN-ENDED (#2951): Home says a Claude login that ended, once for each login and not once for each agent, in the page's language.

type fakeLogins []string

func (f fakeLogins) EndedLogins(context.Context) []string { return f }

func homeWithLogins(t *testing.T, l LoginsSource, lang string) string {
	t.Helper()
	h := NewHandlerOptions(&fakeSource{health: Health{Reach: []Reachability{{Harness: "claudecode", State: "reachable"}}}}, nil, Options{Logins: l})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET / = %d", w.Code)
	}
	return w.Body.String()
}

func TestHomeSaysAnEndedLoginOnceWhateverTheNumberOfAgentsThatUsedIt(t *testing.T) {
	b := homeWithLogins(t, fakeLogins{"host", "host", "host"}, "")
	if n := strings.Count(b, "The Claude login has ended"); n != 1 {
		t.Fatalf("said %d times, want once:\n%s", n, b)
	}
	for _, want := range []string{"One thing waits for you", "Every agent that uses it stands still", "/login", `class="wait"`} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	if strings.Contains(b, "Nothing waits for you") {
		t.Error("Home says nothing waits")
	}
	// two logins are two things, each once, the worker's and the agents' in their own words
	b = homeWithLogins(t, fakeLogins{"worker", "container", "worker"}, "")
	for _, want := range []string{"Two things wait for you", "The worker&#39;s Claude login has ended", "The agents&#39; Claude login has ended", "Connections card"} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
}

func TestHomeSaysAnEndedLoginInTurkishAndNoEnglishIsLeft(t *testing.T) {
	b := homeWithLogins(t, fakeLogins{"host"}, "tr")
	for _, want := range []string{"Claude girişi sona erdi", "Onu kullanan her ajan durdu", "/login"} {
		if !strings.Contains(b, want) {
			t.Errorf("the Turkish Home lacks %q", want)
		}
	}
	if strings.Contains(b, "has ended") || strings.Contains(b, "stands still") {
		t.Error("English is left on the Turkish Home")
	}
}

func TestHomeSaysNothingOfLoginsWhereNoneEndedAndIgnoresAWordItDoesNotKnow(t *testing.T) {
	for name, l := range map[string]LoginsSource{"nil": nil, "none": fakeLogins{}, "an unknown word": fakeLogins{"<script>", "other"}} {
		b := homeWithLogins(t, l, "")
		if strings.Contains(b, "login has ended") || strings.Contains(b, "<script>") {
			t.Errorf("%s: Home says a login ended", name)
		}
		if !strings.Contains(b, "Nothing waits for you") {
			t.Errorf("%s: Home does not say that nothing waits", name)
		}
	}
}

// A login that ended stands every agent of it still, so it is first among the things that wait; the count is of both, and the cap of the list is kept.
func TestAnEndedLoginIsFirstAmongTheNeedsAndCountedWithThem(t *testing.T) {
	d := &dash{logins: fakeLogins{"host"}}
	rows := []sessionRow{{State: "waiting_for_permission", Title: "Fix it", Href: "/session/a"}, {State: "waiting_for_input", Title: "Ask me", Href: "/session/b"}}
	h := d.buildHome(context.Background(), rows, time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC), homeQuery{})
	if len(h.Needs) != 3 || h.Needs[0].Title != "The Claude login has ended" || h.Heading != "Three things wait for you" {
		t.Fatalf("needs %d, first %q, heading %q", len(h.Needs), h.Needs[0].Title, h.Heading)
	}
	many := make([]sessionRow, 0, 12)
	for i := 0; i < 12; i++ {
		many = append(many, sessionRow{State: "waiting_for_permission", Title: "x", Href: "/session/c"})
	}
	h = d.buildHome(context.Background(), many, time.Now(), homeQuery{})
	if len(h.Needs) != maxHomeNeeds || h.Needs[0].Title != "The Claude login has ended" || h.Heading != "13 things wait for you" || h.More == "" {
		t.Errorf("a long list: %d needs, first %q, heading %q, more %q", len(h.Needs), h.Needs[0].Title, h.Heading, h.More)
	}
}

// FIX-2960 P3-1 (A's #2963): the order of the needs is the one CONTRACTS says: a request to merge from Chat first (it asks for the heaviest yes), then an ended login, then the sessions that wait.
func TestAnEndedLoginStandsAfterARequestToMergeAndBeforeTheSessionsThatWait(t *testing.T) {
	pm := fit3Model(fit3Ask("pending"))
	d := &dash{logins: fakeLogins{"host"}, projects: fakeProjectPages{m: pm}}
	rows := []sessionRow{{State: "waiting_for_permission", Title: "Fix it", Href: "/session/a"}}
	h := d.buildHome(context.Background(), rows, v2Now, homeQuery{})
	if len(h.Needs) != 3 {
		t.Fatalf("%d needs, want 3 (a request, the login, a session): %+v", len(h.Needs), h.Needs)
	}
	if h.Needs[1].Title != "The Claude login has ended" || h.Needs[0].Title == "The Claude login has ended" || h.Needs[2].Title != "A session asks for a permission" {
		t.Errorf("the order is %q, %q, %q", h.Needs[0].Title, h.Needs[1].Title, h.Needs[2].Title)
	}
}
