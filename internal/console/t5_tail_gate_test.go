package console

import (
	"strings"
	"testing"
)

// ADR-041 T5 (task #1374, an ADR-031 amendment in the shape of ADR-040 section 4.2, whose S1 is not accepted): the transcript's JSON tail
// GET /api/state/session/{harness}/{id}/transcript/tail?after=<execution_id>:<rows> is in the gate's allowlist, with the one query value `after` in the
// exact shape of a transcript item (first occurrence decides, every other pair dropped); nothing else changes.

const t5StateSession = "/api/state/session/claudecode/0a1b2c3d-0000-4000-8000-000000000000"

func TestGateAllowsTheTranscriptTailAndItsCursor(t *testing.T) {
	g, up, _ := newGate(t)
	tail := t5StateSession + "/transcript/tail"
	cases := []struct{ target, path, query string }{
		{tail, tail, ""},
		{tail + "?after=exec_1:0", tail, "after=exec_1:0"},
		{tail + "?after=exec-2:123456789", tail, "after=exec-2:123456789"},
		{tail + "?after=0a1b2c3d-0000-4000-8000-000000000000:17", tail, "after=0a1b2c3d-0000-4000-8000-000000000000:17"},
		// dropped: the item shape only, raw (no escape), bounded
		{tail + "?after=exec_1", tail, ""},
		{tail + "?after=exec_1:", tail, ""},
		{tail + "?after=:1", tail, ""},
		{tail + "?after=exec_1::1", tail, ""},
		{tail + "?after=exec_1:1:1", tail, ""},
		{tail + "?after=exec_1:1a", tail, ""},
		{tail + "?after=exec_1:-1", tail, ""},
		{tail + "?after=exec_1:1234567890", tail, ""},
		{tail + "?after=exec_1%3A1", tail, ""},
		{tail + "?after=..:1", tail, ""},
		{tail + "?after=exec.1:1", tail, ""},
		{tail + "?after=" + strings.Repeat("a", 129) + ":1", tail, ""},
		{tail + "?after=", tail, ""},
		// the first occurrence decides
		{tail + "?after=exec_1:2&after=exec_1:3", tail, "after=exec_1:2"},
		{tail + "?after=bad&after=exec_1:3", tail, ""},
		// the transcript page's and the other routes' values are not read here
		{tail + "?view=all&run=1&q=x&before=x&limit=3&page=2", tail, ""},
		{tail + "?archived=1&after=exec_1:4", tail, "after=exec_1:4&archived=1"},
		// the state route is unchanged
		{t5StateSession, t5StateSession, ""},
	}
	for _, c := range cases {
		before := up.count()
		w := serve(g, req("GET", c.target))
		if w.Code != 200 {
			t.Errorf("%.100s: status %d", c.target, w.Code)
			continue
		}
		if up.count() != before+1 {
			t.Errorf("%.100s: upstream calls %d", c.target, up.count()-before)
			continue
		}
		got := up.last(t)
		if got.URL.Path != c.path || got.URL.RawQuery != c.query {
			t.Errorf("%.100s: upstream path %q query %q, want %q %q", c.target, got.URL.Path, got.URL.RawQuery, c.path, c.query)
		}
	}
}

func TestGateRefusesMalformedTailPaths(t *testing.T) {
	g, up, _ := newGate(t)
	for _, target := range []string{
		t5StateSession + "/transcript", t5StateSession + "/transcript/", t5StateSession + "/transcript/tail/",
		t5StateSession + "/transcript/tail/x", t5StateSession + "/transcript/tails", t5StateSession + "/transcript/Tail",
		t5StateSession + "/tail", t5StateSession + "/transcript/output/exec_1:1/output", t5StateSession + "/x/tail",
		t5StateSession + "/transcript%2Ftail", t5StateSession + "/transcript/%74ail", t5StateSession + "/transcript/./tail",
		"/api/state/session/other/ses_abc/transcript/tail", "/api/state/session/claudecode/.x/transcript/tail",
		"/session/claudecode/ses_abc/transcript/tail", "/api/session/claudecode/ses_abc/transcript/tail",
	} {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, target, serve(g, r), up, 404)
	}
	// GET only, as every console route
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		before := up.count()
		if w := serve(g, req(m, t5StateSession+"/transcript/tail?after=exec_1:1")); w.Code == 200 || up.count() != before {
			t.Errorf("%s: status %d, upstream %d", m, w.Code, up.count()-before)
		}
	}
}

// `after` is read on the tail only; the tail reads no other route's value.
func TestTheTailPolicyIsNarrow(t *testing.T) {
	for _, pol := range []queryPolicy{{}, {page: true}, {timeline: true}, {sessions: true}, {transcript: true}} {
		if got := cleanQuery("after=exec_1:1", pol); got != "" {
			t.Errorf("%+v reads after: %q", pol, got)
		}
	}
	if got := cleanQuery("view=all&run=1&q=x&before=x&limit=3&page=2&state=live&repo=abcdefabcdef&harness=opencode", queryPolicy{tail: true}); got != "" {
		t.Errorf("the tail policy reads another route's values: %q", got)
	}
	// the template, literally, and the session it names
	built, tmpl, session, ok := matchStateSessionPath("claudecode/ses_abc/transcript/tail")
	if !ok || built != "/api/state/session/claudecode/ses_abc/transcript/tail" || tmpl != "/api/state/session/{harness}/{id}/transcript/tail" || session != "claudecode:ses_abc" {
		t.Errorf("matchStateSessionPath = %q %q %q %v", built, tmpl, session, ok)
	}
	if tmplTranscriptTail != "/api/state/session/{harness}/{id}/transcript/tail" {
		t.Errorf("template %q", tmplTranscriptTail)
	}
}

// the journal names the template and the session, never the cursor.
func TestTailJournalNamesTheTemplateOnly(t *testing.T) {
	var got []Access
	g, _, _ := newGate(t, func(o *Options) { o.Journal = func(a Access) { got = append(got, a) } })
	if w := serve(g, req("GET", t5StateSession+"/transcript/tail?after=exec_SECRET:77")); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if len(got) != 1 || got[0].Route != "/api/state/session/{harness}/{id}/transcript/tail" || got[0].SessionID != "claudecode:0a1b2c3d-0000-4000-8000-000000000000" {
		t.Fatalf("records = %+v", got)
	}
	line := strings.Join([]string{got[0].Route, got[0].Reason, got[0].SessionID, got[0].Operator}, " ")
	for _, banned := range []string{"SECRET", ":77", "after", "?"} {
		if strings.Contains(line, banned) {
			t.Errorf("the journal record carries %q: %s", banned, line)
		}
	}
}
