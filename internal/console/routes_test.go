package console

import (
	"sort"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// TestGateRoutesAreTheDashboardRouteTable keeps the allowlist generated from the dashboard route table: a route added to
// the dashboard without a decision here fails this test instead of silently being reachable or unreachable.
func TestGateRoutesAreTheDashboardRouteTable(t *testing.T) {
	var wantExact, wantPrefix []string
	for _, r := range dashboard.Routes(dashboard.NullSource{}) {
		readOnly := true
		for _, m := range r.Methods {
			if m != "GET" && m != "HEAD" {
				readOnly = false
			}
		}
		if !readOnly {
			continue
		}
		if r.Prefix {
			wantPrefix = append(wantPrefix, r.Path)
		} else {
			wantExact = append(wantExact, r.Path)
		}
	}
	// the routes the gate names ahead of the dashboard (ADR-041 invariant 9); one the dashboard already serves must leave the list
	for _, p := range aheadRoutes {
		for _, d := range wantExact {
			if d == p {
				t.Errorf("%s is served by the dashboard now: remove it from aheadRoutes", p)
			}
		}
		wantExact = append(wantExact, p)
	}
	exact, prefixes := routeTemplates()
	sort.Strings(wantExact)
	sort.Strings(wantPrefix)
	sort.Strings(exact)
	sort.Strings(prefixes)
	if len(exact) == 0 || len(prefixes) == 0 {
		t.Fatalf("the gate has no routes: exact=%v prefixes=%v", exact, prefixes)
	}
	if !equal(exact, wantExact) {
		t.Errorf("exact routes\n gate:      %v\n dashboard: %v", exact, wantExact)
	}
	if !equal(prefixes, wantPrefix) {
		t.Errorf("prefix routes\n gate:      %v\n dashboard: %v", prefixes, wantPrefix)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// The exact routes are pinned literally (R763 C P3-1): the derived test above follows the
// dashboard table, so a new dashboard route would be accepted by the gate silently. A literal
// list forces the reviewer to decide whether the new route is exposed and, if it is, to add it
// here and to the prefix matcher table when needed.
func TestGateExactRoutesArePinned(t *testing.T) {
	exact, prefixes := routeTemplates()
	wantExact := []string{
		"/", "/account", "/api/audit", "/api/state", "/api/state/catalog", "/api/state/executions",
		"/api/state/health", "/api/state/overview", "/archived", "/audit", "/catalog", "/dashboard-agents.js", "/dashboard-archived.js", "/dashboard-ask.js", "/dashboard-audit.js", "/dashboard-connections.js", "/dashboard-detail.js",
		"/dashboard-extensions.js", "/dashboard-list.js", "/dashboard-merge.js", "/dashboard-profiles.js", "/dashboard-projects.js", "/dashboard-publish-key.js", "/dashboard-publish.js", "/dashboard-remove.js", "/dashboard-signin.js", "/dashboard-time.js", "/dashboard-transcript.js", "/dashboard-worklimits.js", "/dashboard-workspaces.js", "/dashboard-wsactions.js", "/dashboard.css", "/dashboard.js", "/executions", "/faces/amdahl.svg", "/faces/arf.svg", "/faces/biruni.svg", "/faces/cezeri.svg", "/faces/curie.svg", "/faces/euler.svg", "/faces/gauss.svg", "/faces/harezmi.svg", "/faces/hopper.svg", "/faces/katipcelebi.svg", "/faces/kindi.svg", "/faces/lovelace.svg", "/faces/nightingale.svg", "/faces/noether.svg", "/faces/popper.svg", "/faces/shannon.svg", "/faces/sinan.svg", "/faces/turing.svg", "/fonts/OFL.txt", "/fonts/schibsted-grotesk-latin-ext.woff2", "/fonts/schibsted-grotesk-latin.woff2", "/health", "/history", "/machines", "/profiles", "/projects", "/sessions", "/settings", "/settings/keys", "/settings/publishing", "/settings/publishing/key", "/settings/publishing/on", "/settings/publishing/public", "/settings/publishing/readkey", "/settings/work", "/signin", "/theme.js", "/workspaces",
	}
	wantPrefixes := []string{"/api/session/", "/api/state/session/", "/archived/", "/machines/", "/profiles/", "/projects/", "/session/", "/workers/", "/workspaces/"}
	if !equal(exact, wantExact) {
		t.Fatalf("exact routes\n gate: %v\n want: %v", exact, wantExact)
	}
	if !equal(prefixes, wantPrefixes) {
		t.Fatalf("prefix routes\n gate: %v\n want: %v", prefixes, wantPrefixes)
	}
	if len(aheadRoutes) != 0 { // ADR-041 T5: the dashboard serves the transcript script, so nothing is named ahead of it any more
		t.Fatalf("routes named ahead of the dashboard: %v", aheadRoutes)
	}
}

// ADR-038 A6 TF1b: /workspaces/{id} is a read route with the workspace ID's closed shape and no other; there is no write template for workspaces yet.
func TestTheWorkspacePrefixAcceptsOnlyAWorkspaceID(t *testing.T) {
	good := "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	if p, tm, _, ok := matchWorkspacePath(good); !ok || p != "/workspaces/"+good || tm != "/workspaces/{id}" {
		t.Errorf("%q: %q %q %v", good, p, tm, ok)
	}
	for _, bad := range []string{"", "x", good + "/", good + "/start", "../profiles", "WS_AAAAAAAAAAAAAAAAAAAAAAAAAA", "ws_" + strings.Repeat("a", 27), "ws_" + strings.Repeat("1", 26), good + "?x=1", " " + good} {
		if _, _, _, ok := matchWorkspacePath(bad); ok {
			t.Errorf("%q was accepted", bad)
		}
	}
}
