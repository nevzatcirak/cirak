package dashboard

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestFit2Serve is the fixture server of the pictures in docs/design/console-v4/fit/ (CONSOLE-FIT-2). It is OFF unless CIRAK_FIT2_SERVE=host:port is set, then it serves the
// console over the invented content of the approved A-Agent and C-Changes until it is killed: Kindi in login-keycloak working for 14 minutes, and Hopper's three changed files,
// on the projects of CONSOLE-FIT-1's fixture (fitProjects). It
// reads no real file and contacts nothing.
func TestFit2Serve(t *testing.T) {
	addr := os.Getenv("CIRAK_FIT2_SERVE")
	if addr == "" {
		t.Skip("CIRAK_FIT2_SERVE is not set")
	}
	now := time.Now()
	ms := func(it TranscriptItem, d int64) TranscriptItem { it.DurMS, it.HasDur = d, true; return it }
	failed := ms(tool("Bash", ""), 60000)
	failed.Outcome = OutcomeError
	var kindi []TranscriptItem
	for _, f := range []string{"gate.go", "login.go", "oidc.go", "refusal.go", "refusal.html", "keycloak_test.go"} {
		kindi = append(kindi, ms(tool("Read", "/work/kindi/internal/console/"+f), 1333))
	}
	kindi = append(kindi, ms(tool("Edit", "/work/kindi/internal/console/refusal.html"), 3000), prose("Sign-in works. A second person is refused, as it should be."), failed, ms(tool("Bash", ""), 60000))
	models := map[string]TranscriptModel{
		"kindi": {State: TranscriptOK, Runs: []TranscriptRun{{ExecutionID: "e1", Started: now.Add(-14*time.Minute - 10*time.Second), Items: kindi, Prompt: "Try the sign-in with a real Keycloak and say what breaks."}}, Changes: []FileChange{
			{Path: "/work/kindi/internal/console/refusal.html", Edits: 2, Added: 24, Removed: 6}, {Path: "/work/kindi/internal/console/gate.go", Edits: 1, Added: 3, Removed: 1},
			{Path: "/work/kindi/internal/console/login.go", Edits: 1, Added: 9, Removed: 2}, {Path: "/work/kindi/internal/console/oidc.go", Edits: 1, Added: 4},
			{Path: "/work/kindi/internal/console/keycloak_test.go", Writes: 1, Added: 61}}},
		"hopper": {State: TranscriptOK, Runs: []TranscriptRun{{ExecutionID: "e2", State: "completed", Started: now.Add(-26 * time.Hour), Ended: now.Add(-25 * time.Hour), Items: []TranscriptItem{
			ms(tool("Read", "/work/hopper/main.go"), 2000), ms(tool("Edit", "/work/hopper/main.go"), 2000), prose("A second Cirak now stops before it touches the running one.")}}},
			Changes: []FileChange{{Path: "/work/hopper/main.go", Edits: 1, Added: 6, Removed: 2}, {Path: "/work/hopper/listener.go", Edits: 3, Added: 31, Removed: 4}, {Path: "/work/hopper/listener_test.go", Writes: 1, Added: 88}}},
	}
	pm := fitProjects(now) // FIT-STACK (task #2547): the fixture of CONSOLE-FIT-1, the project cirak with login-keycloak (Kindi, Sinan) and stuck-worker (Hopper, Popper)
	rows := []Session{
		{Harness: "claudecode", ID: "11111111-1111-4111-8111-111111111111", Title: "Try the sign-in with a real Keycloak and say what breaks.", Root: "/srv/state/" + fit2WS + "/work/kindi", State: "running", LastActivity: now},
		{Harness: "claudecode", ID: "22222222-2222-4222-8222-222222222222", Title: "Fix the stuck worker", Root: "/srv/state/ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/work/hopper", State: "idle", LastActivity: now.Add(-25 * time.Hour)},
	}
	src := &fit2Models{fakeSource: &fakeSource{rows: rows}, models: models, ids: map[string]string{rows[0].ID: "kindi", rows[1].ID: "hopper"}}
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{
		{ID: fit2WS, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true, Editor: true},
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "login-keycloak-stuck-worker", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true, Editor: true}}}}
	link := func(id string) (string, bool) { return "https://code.example/w/" + id + "/", true }
	// CONSOLE-FIT-3: a request of MRG-2 waits for Hopper, so its Changes tab has the card
	asks := []ProjectMergeAsk{{Project: "cirak", Request: "0123456789abcdef0123456789abcdef", Workspace: "stuck-worker", Agent: "hopper", Title: "Stop a second Cirak before it touches the running one",
		Head: "0123456789abcdef", Org: "acme", Repo: "cirak", State: "pending", At: now.Add(-time.Minute).UTC().Format(time.RFC3339), Expires: now.Add(29 * time.Minute).UTC().Format(time.RFC3339), PR: 42, Files: 3}}
	// CHANGED-LINES-1: Hopper's files open, with the lines of the approved C-Changes (main.go), a long line and a hidden key (listener.go)
	pages := &fitLinesPages{fakeProjectPages: fakeProjectPages{m: func() ProjectPagesModel { pm.Merges = asks; return pm }()}}
	h := NewHandlerOptions(src, DefaultHosts, Options{ // CONSOLE-FIT-6: the browser's font request carries an Origin; without the hosts it is refused and the pictures lose the type
		Projects: pages, Workspaces: ws, WorkspaceCodeLink: link})
	t.Logf("serving on %s", addr)
	if err := http.ListenAndServe(addr, h); err != nil {
		t.Fatal(err)
	}
}

// fit2Models gives each listed session its own model.
type fit2Models struct {
	*fakeSource
	models map[string]TranscriptModel
	ids    map[string]string
}

func (s *fit2Models) TranscriptModel(_ context.Context, _, id string) (TranscriptModel, error) {
	m, ok := s.models[s.ids[id]]
	if !ok {
		return TranscriptModel{}, ErrNotFound
	}
	return m, nil
}

// fitLinesPages is the fixture's reader of one file's lines (CHANGED-LINES-1): invented lines, nothing read.
type fitLinesPages struct{ fakeProjectPages }

func (fitLinesPages) ChangedLines(_ context.Context, q ChangedLinesQuery) ChangedLinesAnswer {
	const head = "0123456789abcdef0123456789abcdef01234567"
	switch q.Path {
	case "main.go":
		return ChangedLinesAnswer{Head: head, Status: "modified", Additions: 6, Deletions: 2, Patch: "@@ -12,3 +12,7 @@ func main() {\n addr := cfg.Listen\n-sockets := openSockets(cfg)\n-l, err := net.Listen(\"tcp\", addr)\n" +
			"+l, err := net.Listen(\"tcp\", addr)\n+if err != nil {\n+    return alreadyRunning(err)\n+}\n+sockets := openSockets(cfg)\n"}
	case "listener.go":
		return ChangedLinesAnswer{Head: head, Status: "modified", Additions: 31, Deletions: 4, Patch: "@@ -40,6 +40,9 @@ func listen(addr string) (net.Listener, error) {\n \tl, err := net.Listen(\"tcp\", addr)\n" +
			"-\treturn l, err\n+\tif errors.Is(err, syscall.EADDRINUSE) {\n+\t\treturn nil, fmt.Errorf(\"another Cirak listens on %s already; this one stops before it touches the running one's sockets, its state or its workspaces\", addr)\n" +
			"+\t}\n+\ttoken := \"ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123\"\n+\treturn l, err\n }\n"}
	}
	return ChangedLinesAnswer{Word: "lines_no_patch", Head: head}
}

// AgentLines is the fixture's reader of an agent's own copy (CHANGED-LINES-2): invented lines for Kindi's refusal page, a stopped workspace for the rest; nothing read.
func (fitLinesPages) AgentLines(_ context.Context, q AgentLinesQuery) ChangedLinesAnswer {
	if q.Path == "internal/console/refusal.html" {
		return ChangedLinesAnswer{Head: "89abcdef0123456789abcdef0123456789abcdef", Patch: "@@ -8,7 +8,9 @@\n <main class=\"refusal\">\n-  <h1>Forbidden</h1>\n-  <p>{{.Reason}}</p>\n" +
			"+  <h1>This sign-in is not one of the identities that may sign in here</h1>\n+  <p>Ask the person who runs this Cirak to add {{.Login}} to console.allowed_logins, or sign in as another person.</p>\n" +
			"+  <p class=\"label\">Reason: {{.Reason}}</p>\n   <a href=\"/signin\">Back to the sign-in</a>\n </main>\n"}
	}
	return ChangedLinesAnswer{Word: "lines_stopped"}
}
