package console

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// The rc.6 hotfix (D68): the Overview's links reach /sessions with a repository key and a state word. The gate forwards exactly those values, each in
// its one valid form, on /sessions only; a value it does not forward is dropped, never an error and never passed through.

const keyA = "0123456789ab"

func TestGateForwardsTheSessionsFilterInOneSortedForm(t *testing.T) {
	g, up, _ := newGate(t)
	for _, c := range []struct{ target, query string }{
		{"/sessions?repo=" + keyA, "repo=" + keyA},
		{"/sessions?state=running", "state=running"},
		{"/sessions?state=waiting", "state=waiting"},
		{"/sessions?state=waiting_for_input&repo=" + keyA, "repo=" + keyA + "&state=waiting_for_input"}, // D70: a Claude session that waits for an answer
		{"/sessions?state=waiting_for_permission&repo=" + keyA, "repo=" + keyA + "&state=waiting_for_permission"},
		{"/sessions?state=stalled&archived=1&repo=" + keyA, "archived=1&repo=" + keyA + "&state=stalled"},
		{"/sessions?harness=claudecode&state=idle", "harness=claudecode&state=idle"},
		{"/sessions?repo=" + keyA + "&repo=ffffffffffff", "repo=" + keyA}, // the first occurrence decides
	} {
		before := up.count()
		if w := serve(g, req("GET", c.target)); w.Code != 200 || up.count() != before+1 {
			t.Errorf("%s: status %d", c.target, w.Code)
			continue
		}
		if got := up.last(t).URL.RawQuery; got != c.query {
			t.Errorf("%s: upstream query %q, want %q", c.target, got, c.query)
		}
	}
}

func TestGateDropsAFilterValueOutsideItsShape(t *testing.T) {
	g, up, _ := newGate(t)
	for _, target := range []string{
		"/sessions?repo=0123456789AB", "/sessions?repo=0123456789a", "/sessions?repo=0123456789abc", "/sessions?repo=%2Fsrv%2Fa", "/sessions?repo=../x",
		"/sessions?state=completed", "/sessions?state=Running", "/sessions?state=running%20", "/sessions?state=", "/sessions?state=*",
		"/sessions?harness=other", "/sessions?harness=", "/sessions?q=anything", "/sessions?repo&state",
	} {
		w := serve(g, req("GET", target))
		if w.Code != 200 {
			t.Errorf("%s: status %d (a bad value is dropped, not refused)", target, w.Code)
			continue
		}
		if got := up.last(t).URL.RawQuery; got != "" {
			t.Errorf("%s: forwarded %q", target, got)
		}
	}
}

func TestGateForwardsTheSessionsFilterOnSessionsOnly(t *testing.T) {
	g, up, _ := newGate(t)
	for _, target := range []string{"/executions", "/catalog", "/health", "/api/state", "/api/state/overview", "/", "/audit", "/session/opencode/ses_abc"} {
		if w := serve(g, req("GET", target+"?repo="+keyA+"&state=running&harness=opencode")); w.Code != 200 {
			t.Errorf("%s: status %d", target, w.Code)
			continue
		}
		if got := up.last(t).URL.RawQuery; got != "" {
			t.Errorf("%s: the sessions filter reached it: %q", target, got)
		}
	}
}

// The rc.6 report was "/sessions: not found" through the console. The gate allowlists /sessions (the route table is shared), so a plain
// "not found" there is the Bridge's dashboard not serving it. The gate says so in its journal: a refused path is "refused/path", an
// upstream 404 on an allowlisted page route is "upstream_not_found/route_not_served", and the response is passed through unchanged.
func TestGateJournalsAnUpstreamNotFoundOnAnAllowlistedPage(t *testing.T) {
	var got []Access
	up404 := roundTrip404{}
	g, _, _ := newGate(t, func(o *Options) {
		o.Transport = up404
		o.Journal = func(a Access) { got = append(got, a) }
	})
	w := serve(g, req("GET", "/sessions?repo="+keyA))
	if w.Code != 404 {
		t.Fatalf("the upstream 404 was changed: %d", w.Code)
	}
	var found bool
	for _, a := range got {
		if a.Outcome == "upstream_not_found" {
			found = true
			if a.Route != "/sessions" || a.Reason != "route_not_served" || a.Operator != testUser {
				t.Errorf("journal record: %+v", a)
			}
		}
	}
	if !found {
		t.Fatalf("no upstream_not_found record: %+v", got)
	}
	// a session that is not listed legitimately answers 404 and is NOT a route problem
	got = nil
	if w := serve(g, req("GET", "/session/opencode/ses_gone")); w.Code != 404 {
		t.Fatalf("status %d", w.Code)
	}
	for _, a := range got {
		if a.Outcome == "upstream_not_found" {
			t.Errorf("an unlisted session is not a route problem: %+v", a)
		}
	}
	// a refused path is journalled as a refusal, never as an upstream answer
	got = nil
	if w := serve(g, req("GET", "/nope")); w.Code != 404 {
		t.Fatalf("status %d", w.Code)
	}
	for _, a := range got {
		if a.Outcome == "upstream_not_found" {
			t.Errorf("a refused path was recorded as an upstream 404: %+v", a)
		}
	}
}

type roundTrip404 struct{}

func (roundTrip404) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("404 page not found\n")), Request: r}, nil
}

// Review #1065 P3-4: only a 404 on an allowlisted page is a route problem. An upstream 403, 500 or 502 on the same page is not, and writes no
// upstream_not_found line (that word would send the operator looking for a version mismatch that is not there).
func TestGateJournalsNothingForAnUpstreamErrorOtherThanNotFound(t *testing.T) {
	for _, code := range []int{400, 403, 429, 500, 502, 503} {
		var got []Access
		g, _, _ := newGate(t, func(o *Options) {
			o.Transport = roundTripStatus(code)
			o.Journal = func(a Access) { got = append(got, a) }
		})
		if w := serve(g, req("GET", "/sessions")); w.Code != code {
			t.Fatalf("upstream %d: the response was changed to %d", code, w.Code)
		}
		for _, a := range got {
			if a.Outcome == "upstream_not_found" {
				t.Errorf("upstream %d was journalled as upstream_not_found: %+v", code, a)
			}
		}
	}
}

type roundTripStatus int

func (c roundTripStatus) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(c), Header: http.Header{}, Body: io.NopCloser(strings.NewReader("x")), Request: r}, nil
}
