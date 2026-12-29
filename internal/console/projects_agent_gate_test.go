package console

import (
	"net/http/httptest"
	"testing"
)

// CONSOLE-S4: the console's gate lets the page of one agent through (GET /projects/<project>/<workspace>/<agent>), each part in its closed shape, and nothing else under /projects/.
func TestGateLetsTheAgentPageThroughAndOnlyItsClosedShape(t *testing.T) {
	for _, ok := range []string{"login-keycloak/main/kindi", "api/dev-2/cezeri-2", "a/b/c"} {
		up, tmpl, _, got := matchProjectPath(ok)
		if !got || up != "/projects/"+ok || tmpl != tmplProjectAgent {
			t.Errorf("%q: %q %q %v", ok, up, tmpl, got)
		}
	}
	for _, bad := range []string{"api/main", "api/main/kindi/x", "api//kindi", "api/main/", "/main/kindi", "api/Main/kindi", "api/main/Kindi", "api/ma in/kindi", "api/../kindi", "api/main/1kindi",
		"API/main/kindi", "api/main/kindi-aaaaaaaaaaaaaaaaaa", "api/%2e%2e/kindi", "api/main/ki.ndi", "", "api/publish/forget", "api/onboard/x", "api/limits/x", "api/publish/x"} {
		if _, _, _, got := matchProjectPath(bad); got {
			t.Errorf("%q accepted", bad)
		}
	}
	if up, tmpl, _, got := matchProjectPath("api"); !got || up != "/projects/api" || tmpl != tmplProject {
		t.Errorf("the project page itself: %q %q %v", up, tmpl, got)
	}
}

// CONSOLE-S5: /history reads one query value, day=YYYY-MM-DD; any other shape is dropped, and no other route reads it.
func TestGateKeepsOnlyAWellFormedDayOnTheHistoryRoute(t *testing.T) {
	for in, want := range map[string]string{"day=2026-12-28": "day=2026-12-28", "day=2026-13-01": "", "day=2026-00-05": "", "day=2026-05-00": "", "day=2026-12-28%00": "", "day=x": "", "day=": "", "day=2026-12-28&evil=1": "day=2026-12-28", "archived=1&day=2026-01-02": "archived=1&day=2026-01-02"} {
		if got := cleanQuery(in, queryPolicy{history: true}); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := cleanQuery("day=2026-12-28", queryPolicy{sessions: true}); got != "" {
		t.Errorf("another route keeps day: %q", got)
	}
}

// R2477-B P3-1: at the level of a request target, /sessions drops day= and /history keeps it.
func TestGateTargetKeepsDayOnlyOnTheHistoryRoute(t *testing.T) {
	for raw, want := range map[string]string{"/history?day=2026-12-28": "day=2026-12-28", "/sessions?day=2026-12-28": "", "/sessions?archived=1&day=2026-12-28": "archived=1", "/executions?day=2026-12-28": ""} {
		r := httptest.NewRequest("GET", raw, nil)
		tg, ok := matchTarget(r)
		if !ok || tg.query != want {
			t.Errorf("%s: ok=%v query=%q, want %q", raw, ok, tg.query, want)
		}
	}
}
