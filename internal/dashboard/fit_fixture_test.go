package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// CONSOLE-FIT-1: the fixture of the approved screens. It has the SAME content as docs/design/console-v4/*.html (Hopper, Kindi, Sinan, Popper, login-keycloak, stuck-worker, the day of the
// History), so a real page and its approved screen can be laid side by side (fitScreens in docs/design/console-v4/fit). Invented data only; later slices of the fit use it again:
// fitHandler() is the console, TestFitServe serves it on 127.0.0.1:$FITPORT for the picture script (scripts/ui is not needed: any browser will do).
func fitSessions() []Session {
	return []Session{
		{Harness: "claudecode", ID: "ses_hopper", Title: "Pull request, all checks passed", Root: "/work/hopper", State: "waiting_for_permission"},
		{Harness: "claudecode", ID: "ses_kindi", Title: "Testing sign-in with Keycloak", Root: "/work/kindi", State: "running"},
		{Harness: "claudecode", ID: "ses_sinan", Title: "Designed the sign-out", Root: "/work/sinan", State: "idle"},
		{Harness: "claudecode", ID: "ses_popper", Title: "Tried the upgrade and the way back", Root: "/work/popper", State: "idle"},
	}
}

func fitHistory(now time.Time) HistoryRead {
	at := func(h, m int) time.Time { return time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, time.UTC) }
	return HistoryRead{Since: now.AddDate(0, 0, -20), Entries: []HistoryEntry{
		{T: at(18, 10), Session: "claudecode:ses_kindi", Title: "Read the sign-in code", State: "running"},
		{T: at(19, 0), Session: "claudecode:ses_kindi", Title: "Testing with Keycloak", State: "running"},
		{T: at(18, 30), Session: "claudecode:ses_sinan", Title: "Designed the sign-out", State: "running"},
		{T: at(19, 20), Session: "claudecode:ses_sinan", Title: "Designed the sign-out", State: "completed"},
		{T: at(19, 10), Session: "claudecode:ses_hopper", Title: "Found the cause and fixed it", State: "running"},
		{T: at(20, 41), Session: "claudecode:ses_hopper", Title: "Found the cause and fixed it", State: "waiting_for_permission"},
		{T: at(18, 50), Session: "claudecode:ses_popper", Title: "Tried the upgrade and the way back", State: "running"},
		{T: at(19, 20), Session: "claudecode:ses_popper", Title: "Tried the upgrade and the way back", State: "completed"},
	}}
}

func fitProjects(now time.Time) ProjectPagesModel {
	m := projectModel()
	m.Rows = []ProjectPageRow{projectRow("cirak")}
	m.Publish = &PublishPage{OperatorOn: true, SameUser: true, TokenSet: true, TokenExpires: "2027-01-31"}
	m.Rows[0].Publish = &ProjectPublish{On: true, PublicOK: true}
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{
		{Name: "login-keycloak", State: "running", ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Agents: []ProjectAgentRow{
			{Name: "kindi", Directory: "/work/kindi", Branch: "cirak/kindi", Running: true, Title: "Testing sign-in with Keycloak", LastRun: now.Add(-14 * time.Minute)},
			{Name: "sinan", Directory: "/work/sinan", Branch: "cirak/sinan", Title: "Designed the sign-out", LastRun: now.Add(-3 * time.Hour)},
		}},
		{Name: "stuck-worker", State: "stopped", ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Agents: []ProjectAgentRow{
			{Name: "hopper", Directory: "/work/hopper", Branch: "cirak/hopper", Title: "Pull request, all checks passed", LastRun: now.Add(-2 * time.Hour)},
			{Name: "popper", Directory: "/work/popper", Branch: "cirak/popper", Title: "Tried the upgrade", LastRun: now.Add(-4 * time.Hour)},
		}},
	}
	m.Merges = []ProjectMergeAsk{{Project: "cirak", Request: "0123456789abcdef0123456789abcdef", Workspace: "stuck-worker", Agent: "hopper", Title: "Hopper fixed the stuck worker", Head: "0123456789abcdef", Org: "acme", Repo: "cirak", State: "pending",
		At: now.Add(-time.Minute).Format(time.RFC3339), Expires: now.Add(29 * time.Minute).Format(time.RFC3339), PR: 7, Files: 3}}
	return m
}

// fitHandler is the whole console on the fixture.
func fitHandler(hosts ...string) http.Handler {
	now := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	o := Options{
		Now: func() time.Time { return now }, History: &fakeHistory{read: fitHistory(now)}, Projects: fakeProjectPages{m: fitProjects(now)},
		Profiles: &fakeProfiles{model: pfModel()}, Signin: fakeSignin{m: LoginPageModel{Mode: "both", ReadAs: "both", State: "on", SignIn: true, Issuer: "keycloak"}},
		Workspaces: &fakeWorkspaces{model: WorkspacesModel{Now: now, ActionsOn: true, Rows: []WorkspaceRow{
			{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "login-keycloak", Project: "cirak", WorkspaceName: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true},
			{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "stuck-worker", Project: "cirak", WorkspaceName: "stuck-worker", Record: "stopped", Daemon: "stopped", DaemonKnown: true}}}},
		AgentWorkspaces: []AgentWorkspace{{Path: "/work/hopper", Label: "hopper", Project: "cirak"}, {Path: "/work/kindi", Label: "kindi", Project: "cirak"}, {Path: "/work/sinan", Label: "sinan", Project: "cirak"}, {Path: "/work/popper", Label: "popper", Project: "cirak"}},
	}
	return NewHandlerOptions(&fakeSource{rows: fitSessions()}, hosts, o) // no hosts: any (the tests); DefaultHosts for a browser
}

// TestFitServe serves the fixture for the picture script; it is skipped unless FITPORT is set.
func TestFitServe(t *testing.T) {
	port := os.Getenv("FITPORT")
	if port == "" {
		t.Skip("set FITPORT to serve the fixture of the approved screens")
	}
	t.Fatal(http.ListenAndServe("127.0.0.1:"+port, fitHandler(DefaultHosts...)))
}

// fitGet is the body of one GET of the fixture console.
func fitGet(h http.Handler, path string) string {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Body.String()
}
