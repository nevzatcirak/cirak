package dashboard

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// CONSOLE-LIVE-28: the fixture "a quiet real console": the project's two workspaces are stopped and were made before names, nothing ran today, Chat made no session the Bridge lists. It is
// built as the real source builds its model: the list carries numbers (Held), the one-project page carries the rows.

type quietPages struct{ list, one ProjectPagesModel }

func (q quietPages) ProjectPages(context.Context) (ProjectPagesModel, error) { return q.list, nil }
func (q quietPages) ProjectPagesOf(context.Context, string) (ProjectPagesModel, error) {
	return q.one, nil
}

func quietFixture(now time.Time) quietPages {
	one := projectModel()
	one.Rows = []ProjectPageRow{projectRow("cirak")}
	one.Rows[0].Workspaces = []ProjectWorkspaceRow{
		{Name: "main", State: "stopped", ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", IdleStopMinutes: 60, Agents: []ProjectAgentRow{
			{Name: "kindi", Directory: "/work/kindi", Branch: "cirak/kindi", LastRun: now.Add(-40 * time.Hour), Last: &AgentLast{Asked: "Test the sign-in with Keycloak", Answer: "The sign-in works with Keycloak. I added two tests and no file is left unsaved."}},
			{Name: "sinan", Directory: "/work/sinan", Branch: "cirak/sinan", LastRun: now.Add(-3 * 24 * time.Hour)}}},
		{Name: "second", State: "stopped", ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Agents: []ProjectAgentRow{
			{Name: "hopper", Directory: "/work/hopper", Branch: "cirak/hopper"}, {Name: "popper", Directory: "/work/popper", Branch: "cirak/popper", LastRun: now.Add(-5 * 24 * time.Hour)}}},
	}
	list := projectModel()
	list.Rows = []ProjectPageRow{projectRow("cirak")}
	list.Rows[0].Held = &ProjectHeld{Workspaces: 2, Agents: 4}
	return quietPages{list: list, one: one}
}

func quietHandler(hosts ...string) http.Handler {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	o := Options{Now: func() time.Time { return now }, History: &fakeHistory{}, Projects: quietFixture(now), Profiles: &fakeProfiles{model: fitProfiles(now)},
		Signin: fakeSignin{m: LoginPageModel{Mode: "both", ReadAs: "both", State: "on", SignIn: true, Issuer: "keycloak"}},
		Workspaces: &fakeWorkspaces{model: WorkspacesModel{Now: now, ActionsOn: true, Rows: []WorkspaceRow{
			{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "main", Project: "cirak", WorkspaceName: "main", Record: "stopped", Daemon: "stopped", DaemonKnown: true},
			{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "second", Project: "cirak", WorkspaceName: "second", Record: "stopped", Daemon: "stopped", DaemonKnown: true}}}}}
	return NewHandlerOptions(&fakeSource{health: Health{Reach: []Reachability{{Harness: "claudecode", State: "reachable"}}}}, hosts, o)
}

// TestQuietServe serves the quiet console for the picture script; skipped unless QUIETPORT is set.
func TestQuietServe(t *testing.T) {
	port := os.Getenv("QUIETPORT")
	if port == "" {
		t.Skip("set QUIETPORT to serve the fixture of a quiet real console")
	}
	t.Fatal(http.ListenAndServe("127.0.0.1:"+port, quietHandler(DefaultHosts...)))
}

func TestTheQuietConsoleListsItsProjectAsThePageCountsIt(t *testing.T) {
	h := quietHandler()
	list, page := fitGet(h, "/projects"), fitGet(h, "/projects/cirak")
	if !containsAll(page, "2 workspaces, 4 agents") {
		t.Error("the page does not say 2 workspaces, 4 agents")
	}
	if containsAll(list, "2 workspaces, 4 agents") {
		t.Error("the list counts (D254 point 8)") // one line on the state, no counts
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}
