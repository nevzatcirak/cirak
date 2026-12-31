package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
)

// LIMITS-IN-CONSOLE (D228): the common value of how long agents work is one more write template, with every check of the others and a body of its own; a refusal never reaches the projects socket.

const workLimitsJSON = `{"steps":600,"hours":12}`

func TestTheWorkLimitsTemplateRefusesWithoutTheSocketBeingCalled(t *testing.T) {
	for _, tc := range []struct {
		name   string
		r      *http.Request
		status int
		reason string
	}{
		{"no custom header", wreq("/work-limits", workLimitsJSON, without("X-Cirak-Console-Action")), 403, "csrf"},
		{"another origin", wreq("/work-limits", workLimitsJSON, with("Origin", "https://evil.test")), 403, "origin"},
		{"a query", wreq("/work-limits?x=1", workLimitsJSON), 400, "query"},
		{"another content type", wreq("/work-limits", workLimitsJSON, with("Content-Type", "text/plain")), 415, "content_type"},
		{"a missing field", wreq("/work-limits", `{"steps":5}`), 400, "json"},
		{"an extra field", wreq("/work-limits", `{"steps":5,"hours":1,"x":1}`), 400, "json"},
		{"steps over the bound", wreq("/work-limits", `{"steps":1001,"hours":1}`), 400, "json"},
		{"hours over a day", wreq("/work-limits", `{"steps":1,"hours":25}`), 400, "json"},
		{"a fraction", wreq("/work-limits", `{"steps":1.5,"hours":1}`), 400, "json"},
		{"an extra segment", wreq("/work-limits/x", workLimitsJSON), 404, "path"},
		{"PATCH", wreq("/work-limits", workLimitsJSON, func(r *http.Request) { r.Method = "PATCH" }), 405, "method"},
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

func TestTheWorkLimitsBodyIsForwardedCanonicallyToTheProjectsSocketOnly(t *testing.T) {
	rig := newWriteGate(t, true)
	w := serve(rig.g, wreq("/work-limits", " { \"hours\" : 12 , \"steps\" : 600 } "))
	if w.Code != 200 || rig.proj.count() != 1 || rig.dash.count() != 0 {
		t.Fatalf("%d, projects %d, dashboard %d", w.Code, rig.proj.count(), rig.dash.count())
	}
	if got := rig.proj.bodies[0]; got != workLimitsJSON {
		t.Errorf("forwarded %q, want the canonical %q", got, workLimitsJSON)
	}
	if rig.proj.calls[0].URL.Path != "/work-limits" {
		t.Errorf("path %q", rig.proj.calls[0].URL.Path)
	}
	if len(rig.audit) != 1 || rig.audit[0].Event != "work_limits" {
		t.Errorf("audit %+v", rig.audit)
	}
	off := newWriteGate(t, false)
	if w := serve(off.g, wreq("/work-limits", workLimitsJSON)); w.Code != 405 || off.proj.count() != 0 {
		t.Errorf("no socket: %d", w.Code)
	}
}

func TestTheWorkLimitsTemplateIsTheOwnersLikeAProjectsLimits(t *testing.T) {
	if access.WriteRows["/work-limits"] != access.WriteRows["/projects/{name}/limits"] || access.WriteRows["/work-limits"] == "" {
		t.Fatalf("rows: %q and %q", access.WriteRows["/work-limits"], access.WriteRows["/projects/{name}/limits"])
	}
	if strings.Contains(string(access.WriteRows["/work-limits"]), "see") {
		t.Error("a write that is a read row")
	}
}

func TestTheLimitsTemplateTakesTheTwoFieldsOfHowLongAgentsWorkAndAPageOfBeforeThemStillWorks(t *testing.T) {
	rig := newWriteGate(t, true)
	body := `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0,"max_steps":800,"max_hours":10}`
	if w := serve(rig.g, wreq("/projects/shyntr/limits", body)); w.Code != 200 || rig.proj.bodies[0] != body {
		t.Fatalf("%d, forwarded %q", w.Code, rig.proj.bodies)
	}
	six := `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0}` // the shape stays: six leave how long agents work as it is
	rig = newWriteGate(t, true)
	if w := serve(rig.g, wreq("/projects/shyntr/limits", ` {"max_workspaces":0,"max_runs":3,"disk_gib":10,"pids":512,"cpus":2,"memory_mib":3072} `)); w.Code != 200 || rig.proj.bodies[0] != six {
		t.Fatalf("six fields: %d, forwarded %q, want %q", w.Code, rig.proj.bodies, six)
	}
	one := strings.Replace(body, `,"max_hours":10`, "", 1) // one of the two is a refusal: both or neither
	rig = newWriteGate(t, true)
	if w := serve(rig.g, wreq("/projects/shyntr/limits", one)); w.Code != 400 || rig.proj.count() != 0 {
		t.Errorf("one of the two: %d", w.Code)
	}
	for _, bad := range []string{strings.Replace(body, `"max_steps":800`, `"max_steps":1001`, 1), strings.Replace(body, `"max_hours":10`, `"max_hours":25`, 1)} {
		rig = newWriteGate(t, true)
		if w := serve(rig.g, wreq("/projects/shyntr/limits", bad)); w.Code != 400 || rig.proj.count() != 0 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
}
