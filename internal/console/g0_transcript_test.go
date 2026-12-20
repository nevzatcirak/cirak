package console

import (
	"strings"
	"testing"
)

// ADR-041 slice G0 (an ADR-031 amendment): the transcript page /session/{harness}/{id}/transcript, its per-item route
// /session/{harness}/{id}/transcript/output/<execution_id>:<seq>/<input|output>, the transcript query values (view, run, q) and
// the transcript script are in the gate's allowlist; nothing else changes. The dashboard does not serve them yet (404 until T1).

const g0Session = "/session/claudecode/0a1b2c3d-0000-4000-8000-000000000000"

func TestGateAllowsTheTranscriptRoutesAndTheirQuery(t *testing.T) {
	g, up, _ := newGate(t)
	tr := g0Session + "/transcript"
	q64 := strings.Repeat("a", 64)
	cases := []struct{ target, path, query string }{
		{tr, tr, ""},
		{tr + "?view=problems", tr, "view=problems"},
		{tr + "?view=all&run=7&q=exit%20code", tr, "q=exit+code&run=7&view=all"},
		{tr + "?view=conversation", tr, "view=conversation"},
		{tr + "?view=tools&run=123", tr, "run=123&view=tools"},
		{tr + "?run=0", tr, "run=0"},
		{tr + "?q=" + q64, tr, "q=" + q64},
		{tr + "?q=a+b", tr, "q=a+b"},
		{tr + "?q=go%20test%20./internal/x:1_y-z", tr, "q=go+test+.%2Finternal%2Fx%3A1_y-z"},
		{tr + "?q=a/b:c", tr, "q=a%2Fb%3Ac"},
		// dropped: a closed set, a bound, a class
		{tr + "?view=nope", tr, ""},
		{tr + "?view=Problems", tr, ""},
		{tr + "?view=", tr, ""},
		{tr + "?run=abc", tr, ""},
		{tr + "?run=1000", tr, ""},
		{tr + "?run=", tr, ""},
		{tr + "?run=-1", tr, ""},
		{tr + "?q=" + q64 + "a", tr, ""},
		{tr + "?q=%3Cscript%3E", tr, ""},
		{tr + "?q=%22%3E%3Cimg", tr, ""},
		{tr + "?q=a%25b", tr, ""},
		{tr + "?q=a%00b", tr, ""},
		// review #1331 F1 (P3 roll-up #1393): every other control byte is dropped too, below 0x20 and DEL
		{tr + "?q=a%0Ab", tr, ""},
		{tr + "?q=a%09b", tr, ""},
		{tr + "?q=a%0Db", tr, ""},
		{tr + "?q=a%1Fb", tr, ""},
		{tr + "?q=a%7Fb", tr, ""},
		{tr + "?q=%C3%A9", tr, ""},
		{tr + "?q=a%zz", tr, ""},
		{tr + "?q=", tr, ""},
		{tr + "?q=a&b", tr, "q=a"},
		// the first occurrence decides, every other pair is dropped
		{tr + "?view=tools&view=problems", tr, "view=tools"},
		{tr + "?view=nope&view=problems", tr, ""},
		{tr + "?q=first&q=second", tr, "q=first"},
		{tr + "?q=%3C&q=ok", tr, ""},
		{tr + "?run=1&run=2", tr, "run=1"},
		{tr + "?before=x&limit=3&page=2&state=live&repo=abcdefabcdef&archived=1", tr, "archived=1"},
		// the per-item route, input and output
		{g0Session + "/transcript/output/exec_1:42/output", g0Session + "/transcript/output/exec_1:42/output", ""},
		{g0Session + "/transcript/output/0a1b2c3d-0000-4000-8000-000000000000:1/input", g0Session + "/transcript/output/0a1b2c3d-0000-4000-8000-000000000000:1/input", ""},
		{g0Session + "/transcript/output/exec_1:123456789/output?view=all&run=1&q=x", g0Session + "/transcript/output/exec_1:123456789/output", ""},
		// the values are not read anywhere else
		{g0Session + "?view=all&run=1&q=x", g0Session, ""},
		{g0Session + "/timeline?view=all&run=1&q=x", g0Session + "/timeline", ""},
		{"/sessions?view=all&run=1&q=x", "/sessions", ""},
		{"/dashboard-transcript.js?view=all", "/dashboard-transcript.js", ""},
	}
	for _, c := range cases {
		before := up.count()
		w := serve(g, req("GET", c.target))
		if w.Code != 200 {
			t.Errorf("%.90s: status %d", c.target, w.Code)
			continue
		}
		if up.count() != before+1 {
			t.Errorf("%.90s: upstream calls %d", c.target, up.count()-before)
			continue
		}
		got := up.last(t)
		if got.URL.Path != c.path || got.URL.RawQuery != c.query {
			t.Errorf("%.90s: upstream path %q query %q, want %q %q", c.target, got.URL.Path, got.URL.RawQuery, c.path, c.query)
		}
	}
}

func TestGateRefusesMalformedTranscriptPaths(t *testing.T) {
	g, up, _ := newGate(t)
	out := g0Session + "/transcript/output/"
	for _, target := range []string{
		g0Session + "/transcript/", g0Session + "/transcript/x", g0Session + "/Transcript", g0Session + "/transcripts",
		g0Session + "/transcript/output", g0Session + "/transcript/output/", out + "exec_1:42", out + "exec_1:42/",
		out + "exec_1:42/both", out + "exec_1:42/Output", out + "exec_1:42/output/x", out + "exec_1/output",
		out + "exec_1::42/output", out + "exec_1:4:2/output", out + ":42/output", out + "exec_1:/output",
		out + "exec_1:4a/output", out + "exec_1:-1/output", out + "exec_1:1234567890/output",
		out + "../output", out + "exec..1:42/output", out + "exec.1:42/output", out + "exec_1:42..1/output", out + "..:42/output",
		out + "exec_1%3A42/output", out + "exec%2F1:42/output", out + "exec_1:42%2Foutput", out + "exec_1%2F..%2F:42/output", out + "%2e%2e:42/output",
		out + "-x:42/output", out + "_x:42/output", out + strings.Repeat("a", 129) + ":1/output",
		g0Session + "/transcript/item/exec_1:42/output", g0Session + "/transcript/input/exec_1:42/output",
		g0Session + "/timeline/output/exec_1:42/output",
		"/session/other/ses_abc/transcript", "/session/claudecode/.x/transcript", "/api/session/claudecode/ses_abc/transcript",
		"/api/state/session/claudecode/ses_abc/transcript", "/dashboard-transcript.js/x", "/dashboard-transcript.JS",
	} {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, target, serve(g, r), up, 404)
	}
}

// the old routes are unchanged: their query values are not widened by the transcript's.
func TestTheTranscriptPolicyDoesNotWidenTheOldRoutes(t *testing.T) {
	for _, pol := range []queryPolicy{{}, {page: true}, {timeline: true}, {sessions: true}} {
		if got := cleanQuery("view=all&run=1&q=x", pol); got != "" {
			t.Errorf("%+v: %q", pol, got)
		}
	}
	if got := cleanQuery("before=x&limit=3&page=2&state=live&harness=opencode", queryPolicy{transcript: true}); got != "" {
		t.Errorf("the transcript policy reads another route's values: %q", got)
	}
}

// the journal names the template and the session, never the item, the part or a query value.
func TestTranscriptJournalNamesTheTemplateOnly(t *testing.T) {
	var got []Access
	g, _, _ := newGate(t, func(o *Options) { o.Journal = func(a Access) { got = append(got, a) } })
	for target, wantRoute := range map[string]string{
		g0Session + "/transcript?view=problems&q=SECRETQUERY&run=9":    "/session/{harness}/{id}/transcript",
		g0Session + "/transcript/output/exec_SECRETITEM:77/output":     "/session/{harness}/{id}/transcript/output/{item}/{part}",
		g0Session + "/transcript/output/exec_SECRETITEM:77/input?q=ab": "/session/{harness}/{id}/transcript/output/{item}/{part}",
	} {
		got = nil
		if w := serve(g, req("GET", target)); w.Code != 200 {
			t.Fatalf("%s: %d", target, w.Code)
		}
		if len(got) != 1 || got[0].Route != wantRoute || got[0].Outcome != "allowed" || got[0].SessionID != "claudecode:0a1b2c3d-0000-4000-8000-000000000000" {
			t.Fatalf("%s: records = %+v", target, got)
		}
		line := strings.Join([]string{got[0].Route, got[0].Reason, got[0].SessionID, got[0].Operator}, " ")
		for _, banned := range []string{"SECRET", "exec_", ":77", "problems", "view", "?", "/input", "}/output"} {
			if strings.Contains(line, banned) {
				t.Errorf("%s: the journal record carries %q: %s", target, banned, line)
			}
		}
	}
}

// until slice T1 the dashboard serves none of the new routes: through the gate they answer 404 (no handler content in G0).
func TestTheTranscriptRoutesAnswer404UntilTheDashboardServesThem(t *testing.T) {
	g := realGate(t)
	for _, target := range []string{
		g0Session + "/transcript", g0Session + "/transcript?view=problems&q=x",
		g0Session + "/transcript/output/exec_1:42/output", g0Session + "/transcript/output/exec_1:42/input",
	} {
		if code, _ := get(t, g, target); code != 404 {
			t.Errorf("%s: status %d, want 404 until T1", target, code)
		}
	}
	// ADR-041 T5: the dashboard serves the transcript script now, through its own route table
	if code, _ := get(t, g, "/dashboard-transcript.js"); code != 200 {
		t.Errorf("/dashboard-transcript.js: status %d, want 200 since T5", code)
	}
}

func TestValidTranscriptItem(t *testing.T) {
	for v, want := range map[string]bool{
		"exec_1:42": true, "a:0": true, "a-b_c:123456789": true, "exec_1:1234567890": false,
		"exec_1": false, "exec_1:": false, ":1": false, "exec_1::1": false, "exec_1:1:2": false, "a.b:1": false, "..:1": false,
		"a:1.": false, "a:1a": false, "a:+1": false, "a:%31": false, "_a:1": false, "": false,
	} {
		if got := validTranscriptItem(v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}
