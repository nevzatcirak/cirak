package console

import (
	"strings"
	"testing"
)

// Review #1471 P1-1 (task #1474): the session's details page, /session/{harness}/{id}/details, is the one added route. Through the gate it is the dashboard's page; every other
// suffix stays 404, and the journal names the template only.
func TestTheGateAllowsTheSessionDetailsRouteAndNothingNearIt(t *testing.T) {
	g, up, _ := newGate(t)
	d := g0Session + "/details"
	for _, c := range []struct{ target, query string }{{d, ""}, {d + "?view=all&run=1&q=x&page=2", ""}} {
		before := up.count()
		if w := serve(g, req("GET", c.target)); w.Code != 200 {
			t.Fatalf("%s: status %d", c.target, w.Code)
		}
		if up.count() != before+1 {
			t.Fatalf("%s: upstream calls %d", c.target, up.count()-before)
		}
		if got := up.last(t); got.URL.Path != d || got.URL.RawQuery != c.query {
			t.Errorf("%s: upstream path %q query %q", c.target, got.URL.Path, got.URL.RawQuery)
		}
	}
	g, up, _ = newGate(t) // a fresh gate: the refusals are counted from zero
	for _, target := range []string{
		d + "/", d + "/x", g0Session + "/Details", g0Session + "/detail", g0Session + "/details2", g0Session + "/details%2f", g0Session + "/details/..", g0Session + "/transcript/details",
		g0Session + "/timeline/details", "/session/other/ses_abc/details", "/session/claudecode/.x/details", "/api/session/claudecode/ses_abc/details", "/api/state/session/claudecode/ses_abc/details",
	} {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, target, serve(g, r), up, 404)
	}
}

func TestTheDetailsRouteJournalNamesTheTemplateOnly(t *testing.T) {
	var got []Access
	g, _, _ := newGate(t, func(o *Options) { o.Journal = func(a Access) { got = append(got, a) } })
	if w := serve(g, req("GET", g0Session+"/details?q=SECRETQUERY")); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if len(got) != 1 || got[0].Route != "/session/{harness}/{id}/details" || got[0].Outcome != "allowed" || got[0].SessionID != "claudecode:0a1b2c3d-0000-4000-8000-000000000000" {
		t.Fatalf("records %+v", got)
	}
	if line := strings.Join([]string{got[0].Route, got[0].Reason, got[0].SessionID}, " "); strings.Contains(line, "SECRET") {
		t.Errorf("the journal carries the query: %s", line)
	}
}
