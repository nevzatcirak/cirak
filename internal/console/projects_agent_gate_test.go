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

// CHANGED-LINES-1 (task #2551): one file's lines, GET /projects/<project>/<workspace>/<agent>/changes/<n>, n a place in the tab's list (0 to 99 by shape, no sign, no leading zero), and its
// row is "see: changes"; no query reaches it (a path in a query is dropped before the dashboard).
func TestGateLetsOneFilesLinesThroughByItsPlaceOnly(t *testing.T) {
	for _, ok := range []string{"login-keycloak/main/kindi/changes/0", "api/dev-2/cezeri-2/changes/9", "a/b/c/changes/49"} {
		up, tmpl, _, got := matchProjectPath(ok)
		if !got || up != "/projects/"+ok || tmpl != tmplProjectAgentLines {
			t.Errorf("%q: %q %q %v", ok, up, tmpl, got)
		}
	}
	for _, bad := range []string{"api/main/kindi/changes/", "api/main/kindi/changes/00", "api/main/kindi/changes/-1", "api/main/kindi/changes/+1", "api/main/kindi/changes/100",
		"api/main/kindi/changes/1x", "api/main/kindi/changes/0/x", "api/main/kindi/lines/0", "api/main/kindi/changes/README.md", "api/main/kindi/changes/..%2f..%2fetc",
		"api/publish/kindi/changes/0", "API/main/kindi/changes/0", "api/main/Kindi/changes/0", "api/main/kindi/Changes/0", "api/main/kindi/changes/0\n"} {
		if _, _, _, got := matchProjectPath(bad); got {
			t.Errorf("%q accepted", bad)
		}
	}
	if q := cleanQuery("path=/etc/passwd&request=x", queryPolicy{}); q != "" {
		t.Errorf("a query reaches the lines: %q", q)
	}
}

// ARCHIVE-PAGES (task #2722): G-Cleanup and G-Archived of a project, and G-Archive of one agent, are pages to read (the archive itself stays the POST of the workspaces socket).
func TestGateLetsTheArchivePagesThrough(t *testing.T) {
	for path, want := range map[string]string{"api/cleanup": tmplProjectCleanup, "api/archived": tmplProjectArchived, "api/main/kindi/archive": tmplProjectAgentArchive, "login-keycloak/dev-2/cezeri-2/archive": tmplProjectAgentArchive} {
		up, tmpl, _, got := matchProjectPath(path)
		if !got || up != "/projects/"+path || tmpl != want {
			t.Errorf("%q: %q %q %v", path, up, tmpl, got)
		}
	}
	for _, bad := range []string{"api/clean", "api/cleanup/x/y/z", "api/Archived", "API/cleanup", "api/main/kindi/archive/x", "api/publish/kindi/archive", "api/main/Kindi/archive", "api/main/kindi/Archive", "api/archived\n"} {
		if _, _, _, got := matchProjectPath(bad); got {
			t.Errorf("%q accepted", bad)
		}
	}
}
