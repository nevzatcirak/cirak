package console

import (
	"net/http"
	"strings"
	"testing"
)

// LIMITS-1 (ADR-022 A2 section 5.1): the limits template has every check of the other write templates and a body of its own; a refusal never reaches the projects socket.

const limitsJSON = `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0}`

func TestTheLimitsTemplateRefusesWithoutTheSocketBeingCalled(t *testing.T) {
	for _, tc := range []struct {
		name   string
		r      *http.Request
		status int
		reason string
	}{
		{"no custom header", wreq("/projects/shyntr/limits", limitsJSON, without("X-Cirak-Console-Action")), 403, "csrf"},
		{"another origin", wreq("/projects/shyntr/limits", limitsJSON, with("Origin", "https://evil.test")), 403, "origin"},
		{"cross-site", wreq("/projects/shyntr/limits", limitsJSON, with("Sec-Fetch-Site", "cross-site")), 403, "csrf"},
		{"a query", wreq("/projects/shyntr/limits?x=1", limitsJSON), 400, "query"},
		{"another content type", wreq("/projects/shyntr/limits", limitsJSON, with("Content-Type", "text/plain")), 415, "content_type"},
		{"a missing field", wreq("/projects/shyntr/limits", `{"cpus":1}`), 400, "json"},
		{"an extra field", wreq("/projects/shyntr/limits", strings.Replace(limitsJSON, "}", `,"x":1}`, 1)), 400, "json"},
		{"a fraction", wreq("/projects/shyntr/limits", strings.Replace(limitsJSON, "3072", "3072.5", 1)), 400, "json"},
		{"over the bound", wreq("/projects/shyntr/limits", strings.Replace(limitsJSON, `"cpus":2`, `"cpus":99`, 1)), 400, "json"},
		{"a bad name", wreq("/projects/SHYNTR/limits", limitsJSON), 404, "path"},
		{"an extra segment", wreq("/projects/shyntr/limits/x/y", limitsJSON), 404, "path"},
		{"PATCH", wreq("/projects/shyntr/limits", limitsJSON, func(r *http.Request) { r.Method = "PATCH" }), 405, "method"},
	} {
		rig := newWriteGate(t, true)
		if w := serve(rig.g, tc.r); w.Code != tc.status {
			t.Errorf("%s: %d, want %d (%q)", tc.name, w.Code, tc.status, w.Body.String())
		}
		if rig.proj.count() != 0 || rig.dash.count() != 0 {
			t.Errorf("%s: a refused request reached a socket", tc.name)
		}
		for _, a := range rig.audit {
			if a.Outcome != "refused" || a.Reason != tc.reason {
				t.Errorf("%s: audit %+v", tc.name, a)
			}
		}
	}
}

func TestAGetOfTheLimitsPathIsNotAReadAndWithoutASocketItDoesNotExist(t *testing.T) {
	rig := newWriteGate(t, true)
	if w := serve(rig.g, req("GET", "/projects/shyntr/limits")); w.Code == 200 || rig.proj.count() != 0 {
		t.Errorf("GET: %d", w.Code)
	}
	off := newWriteGate(t, false)
	if w := serve(off.g, wreq("/projects/shyntr/limits", limitsJSON)); w.Code != 405 || off.proj.count() != 0 {
		t.Errorf("no socket: %d", w.Code)
	}
}

func TestTheLimitsAnswerIsRelayedWithItsNumbers(t *testing.T) {
	rig := newWriteGate(t, true)
	rig.proj.status, rig.proj.body = 400, `{"error_code":"INVALID_INPUT","reason":"over_ceiling","field":"memory_mib","limit":6144}`
	w := serve(rig.g, wreq("/projects/shyntr/limits", limitsJSON))
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"limit":6144`) || len(rig.audit) != 1 || rig.audit[0].Reason != "over_ceiling" || rig.audit[0].Event != "project_limits" {
		t.Fatalf("%d %q %+v", w.Code, w.Body.String(), rig.audit)
	}
}

// LIMITS-FORM: the project pages are two read routes of the dashboard (the list and one project's page); the write stays the one POST template.
func TestTheProjectPagesAreReadRoutesToTheDashboardOnly(t *testing.T) {
	for _, c := range []struct {
		target string
		want   int
		path   string
	}{
		{"/projects", 200, "/projects"},
		{"/projects/shyntr", 200, "/projects/shyntr"},
		{"/dashboard-projects.js", 200, "/dashboard-projects.js"},
		{"/projects/SHYNTR", 404, ""},
		{"/projects/a/b", 404, ""},
		{"/projects/shyntr/limits", 404, ""}, // the write template is not a read
		{"/projects/shyntr/onboard", 404, ""},
		{"/projects/", 404, ""},
		{"/projects/%2e%2e", 404, ""},
	} {
		rig := newWriteGate(t, true)
		w := serve(rig.g, req("GET", c.target))
		if w.Code != c.want {
			t.Errorf("GET %s: %d, want %d", c.target, w.Code, c.want)
		}
		if c.want == 200 && (rig.dash.count() != 1 || rig.dash.calls[0].URL.Path != c.path || rig.proj.count() != 0) {
			t.Errorf("GET %s did not reach the dashboard only (dashboard %d, projects %d)", c.target, rig.dash.count(), rig.proj.count())
		}
		if c.want != 200 && (rig.dash.count() != 0 || rig.proj.count() != 0) {
			t.Errorf("GET %s reached a socket", c.target)
		}
	}
}
