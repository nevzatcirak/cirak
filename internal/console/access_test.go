package console

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
)

// ADR-044 slice P0: a test that finds a route that does not ask. Every route the gate can forward is a template named by internal/access (a row of the table, or open), and
// internal/access names no template the gate does not have.

func readTemplatesOfTheGate() []string {
	exact, _ := routeTemplates()
	out := append([]string{}, exact...)
	return append(out, tmplSession, tmplTurn, tmplTimeline, tmplItem, tmplTimelineJ, tmplTranscript, tmplDetails, tmplTranscriptItem, tmplTranscriptTail,
		"/api/state/session/{harness}/{id}", tmplProject, tmplProjectRemove, tmplProjectAgent, tmplProjectAgentLines, tmplProjectCleanup, tmplProjectArchived, tmplProjectAgentArchive, tmplWorkspace, tmplMachine, tmplArchived, tmplArchivedDownload, tmplProfile, tmplWorkerExtensions, tmplWorkerAddPage, tmplWorkerAddJob, codeRouteTemplate)
}

func TestEveryRouteTheGateForwardsAsksTheAccessTable(t *testing.T) {
	for _, tm := range readTemplatesOfTheGate() {
		if !access.RouteAllowed("default", "", tm) {
			t.Errorf("the read route %q is in neither RouteRows nor OpenRoutes: the one person is refused it", tm)
		}
		if access.RouteAllowed("elif", "default", tm) && !access.OpenRoutes[tm] && !strings.HasPrefix(tm, "/dashboard-") && !strings.HasPrefix(tm, "/faces/") {
			t.Errorf("the read route %q is open to a person who owns nothing", tm)
		}
	}
	for _, tm := range WriteTemplates() {
		if !access.WriteAllowed("default", "", tm) {
			t.Errorf("the write template %q is in neither WriteRows nor OpenRoutes: the one person is refused it", tm)
		}
		if tm != "/login/link/confirm" && access.WriteAllowed("elif", "default", tm) && !access.OpenRoutes[tm] {
			t.Errorf("the write template %q is open to a person who owns nothing", tm)
		}
	}
}

func TestTheAccessTablesNameNoRouteTheGateLacks(t *testing.T) {
	have := map[string]bool{}
	for _, tm := range readTemplatesOfTheGate() {
		have[tm] = true
	}
	for tm := range access.RouteRows {
		if !have[tm] {
			t.Errorf("RouteRows names %q and the gate has no such read route", tm)
		}
	}
	wr := map[string]bool{}
	for _, tm := range WriteTemplates() {
		wr[tm] = true
	}
	for tm := range access.WriteRows {
		if !wr[tm] {
			t.Errorf("WriteRows names %q and the gate has no such write template", tm)
		}
	}
	for tm := range access.OpenRoutes {
		if !have[tm] && !wr[tm] && tm != LangPath { // LANG-1b: the gate's own form route, served before the write path (serveLang)
			t.Errorf("OpenRoutes names %q and the gate has no such route", tm)
		}
	}
}

// A second person (which owners_not_supported keeps out of the product until P7) is refused by the gate itself on a read, a write and the code surface: the check is in the gate, not in a page.
func TestTheGateRefusesASecondPersonOnEveryKindOfRoute(t *testing.T) {
	old := personOf
	defer func() { personOf = old }()
	for _, tm := range append(readTemplatesOfTheGate(), WriteTemplates()...) {
		if access.OpenRoutes[tm] || strings.HasPrefix(tm, "/dashboard-") || strings.HasPrefix(tm, "/faces/") {
			continue
		}
		if access.RouteAllowed("elif", "", tm) || access.WriteAllowed("elif", "", tm) {
			t.Errorf("%q is open to a person who is not the owner", tm)
		}
	}
	g, up, _ := newGate(t)
	personOf = func(string) string { return "elif" }
	for _, path := range []string{"/", "/projects", "/projects/api", "/session/claude/abc", "/workspaces", "/audit", "/catalog", "/api/state/catalog", "/history"} {
		wantStatus(t, "a second person on "+path, serve(g, req("GET", path)), up, 404)
	}
	if w := serve(g, req("GET", "/health")); w.Code != 200 {
		t.Errorf("/health holds nothing of a person's and is open: %d", w.Code)
	}
	personOf = old
	for _, path := range []string{"/", "/projects", "/audit"} {
		before := up.count()
		serve(g, req("GET", path))
		if up.count() != before+1 {
			t.Errorf("the one person is refused %s", path)
		}
	}
}

func TestTheGateRefusesASecondPersonsWrite(t *testing.T) {
	old := personOf
	defer func() { personOf = old }()
	rig := newWriteGate(t, true)
	if w := serve(rig.g, wreq("/projects", regJSON)); w.Code != 200 || rig.proj.count() != 1 {
		t.Fatalf("the one person's write: %d, %d socket calls", w.Code, rig.proj.count())
	}
	personOf = func(string) string { return "elif" }
	w := serve(rig.g, wreq("/projects", regJSON))
	if w.Code != 404 || rig.proj.count() != 1 {
		t.Errorf("a second person's write: %d, %d socket calls (the socket must not be reached)", w.Code, rig.proj.count())
	}
}
