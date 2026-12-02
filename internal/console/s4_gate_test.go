package console

import (
	"strings"
	"testing"
)

// ADR-031 slice S4: the timeline page, its JSON twin and the per-item expand route are in the gate's path allowlist, and the
// two query values they read (before, limit) pass only in their one valid form on those routes.

func TestGateAllowsTheTimelineRoutesAndTheirQuery(t *testing.T) {
	g, up, _ := newGate(t)
	long := strings.Repeat("a", 4097)
	cases := []struct{ target, path, query string }{
		{"/session/opencode/ses_abc/timeline", "/session/opencode/ses_abc/timeline", ""},
		{"/session/opencode/ses_abc/timeline?before=eyJnIjoiMSJ9&limit=20&archived=1", "/session/opencode/ses_abc/timeline", "archived=1&before=eyJnIjoiMSJ9&limit=20"},
		{"/session/opencode/ses_abc/timeline?before=a%20b&limit=abc", "/session/opencode/ses_abc/timeline", ""},
		{"/session/opencode/ses_abc/timeline?before=a$b", "/session/opencode/ses_abc/timeline", ""},
		{"/session/opencode/ses_abc/timeline?limit=1000", "/session/opencode/ses_abc/timeline", ""},
		{"/session/opencode/ses_abc/timeline?limit=0", "/session/opencode/ses_abc/timeline", ""},
		{"/session/opencode/ses_abc/timeline?before=" + long, "/session/opencode/ses_abc/timeline", ""},
		{"/session/opencode/ses_abc/timeline?before=x&before=y", "/session/opencode/ses_abc/timeline", "before=x"},
		{"/session/opencode/ses_abc/timeline?page=3&x=1", "/session/opencode/ses_abc/timeline", ""},
		{"/session/claudecode/0a1b2c3d-0000-4000-8000-000000000000/timeline", "/session/claudecode/0a1b2c3d-0000-4000-8000-000000000000/timeline", ""},
		{"/session/opencode/ses_abc/timeline/item/msg_1", "/session/opencode/ses_abc/timeline/item/msg_1", ""},
		{"/session/opencode/ses_abc/timeline/item/msg_1:prt_2?before=x&limit=3&archived=1", "/session/opencode/ses_abc/timeline/item/msg_1:prt_2", "archived=1"},
		{"/api/session/opencode/ses_abc/timeline?limit=5&before=Zm9v", "/api/session/opencode/ses_abc/timeline", "before=Zm9v&limit=5"},
		// the values are not accepted anywhere else
		{"/health?before=x&limit=3", "/health", ""},
		{"/session/opencode/ses_abc?before=x&limit=3", "/session/opencode/ses_abc", ""},
		{"/audit?before=x&limit=3&page=2", "/audit", "page=2"},
	}
	for _, c := range cases {
		before := up.count()
		w := serve(g, req("GET", c.target))
		if w.Code != 200 {
			t.Errorf("%.80s: status %d", c.target, w.Code)
			continue
		}
		if up.count() != before+1 {
			t.Errorf("%.80s: upstream calls %d", c.target, up.count()-before)
			continue
		}
		got := up.last(t)
		if got.URL.Path != c.path || got.URL.RawQuery != c.query {
			t.Errorf("%.80s: upstream path %q query %.60q, want %q %q", c.target, got.URL.Path, got.URL.RawQuery, c.path, c.query)
		}
	}
}

func TestGateRefusesMalformedTimelinePaths(t *testing.T) {
	g, up, _ := newGate(t)
	for _, target := range []string{
		"/session/opencode/ses_abc/timeline/", "/session/opencode/ses_abc/timeline/x", "/session/opencode/ses_abc/timeline/item", "/session/opencode/ses_abc/timeline/item/",
		"/session/opencode/ses_abc/timeline/item/a/b", "/session/opencode/ses_abc/timeline/item/msg_1:prt_2:x", "/session/opencode/ses_abc/timeline/item/msg_1%3Aprt",
		"/session/opencode/ses_abc/timeline/item/..", "/session/opencode/ses_abc/timeline/item/.hidden", "/session/opencode/ses_abc/timeline/item/-x", "/session/opencode/ses_abc/timeline/item/:x",
		"/session/opencode/ses_abc/timeline/item/" + strings.Repeat("a", 129), "/session/opencode/ses_abc/timeline/item/msg_1:" + strings.Repeat("b", 129),
		"/session/other/ses_abc/timeline", "/session/opencode/ses_abc/Timeline", "/session/opencode/ses_abc/timeline/item/msg_1/extra",
		"/api/session/opencode/ses_abc", "/api/session/opencode/ses_abc/timeline/x", "/api/session/opencode/ses_abc/turn/msg_1", "/api/session/other/ses_abc/timeline",
		"/api/session/", "/api/session", "/api/session/opencode", "/api/session/opencode/ses_abc/timeline/item/msg_1",
	} {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, target, serve(g, r), up, 404)
	}
}

// the journal names the route templates and, for an allowed request, the session; never the cursor, the item or the query.
func TestTimelineJournalNamesTheTemplateAndNeverTheCursorOrItem(t *testing.T) {
	var got []Access
	g, _, _ := newGate(t, func(o *Options) { o.Journal = func(a Access) { got = append(got, a) } })
	for target, wantRoute := range map[string]string{
		"/session/opencode/ses_abc/timeline?before=SECRETCURSORVALUE&limit=9":     "/session/{harness}/{id}/timeline",
		"/session/opencode/ses_abc/timeline/item/msg_SECRETITEM:prt_SECRETPART":   "/session/{harness}/{id}/timeline/item/{item}",
		"/api/session/opencode/ses_abc/timeline?before=SECRETCURSORVALUE&limit=9": "/api/session/{harness}/{id}/timeline",
	} {
		got = nil
		if w := serve(g, req("GET", target)); w.Code != 200 {
			t.Fatalf("%s: %d", target, w.Code)
		}
		if len(got) != 1 || got[0].Route != wantRoute || got[0].Outcome != "allowed" || got[0].SessionID != "opencode:ses_abc" {
			t.Fatalf("%s: records = %+v", target, got)
		}
		line := strings.Join([]string{got[0].Route, got[0].Reason, got[0].SessionID, got[0].Operator}, " ")
		for _, banned := range []string{"SECRET", "before", "limit", "msg_", "prt_", "?"} {
			if strings.Contains(line, banned) {
				t.Errorf("%s: the journal record carries %q: %s", target, banned, line)
			}
		}
	}
}
