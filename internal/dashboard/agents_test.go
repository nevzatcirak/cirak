package dashboard

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// D78: agent workspaces are shown apart from the repositories.

func agentRowsFixture() []Session {
	at := func(h int) time.Time { return time.Date(2026, 11, 21, h, 0, 0, 0, time.UTC) }
	return []Session{
		{Harness: "claudecode", ID: "ag-1", Title: "agent work", Root: "/srv/w/c", State: "running", LastActivity: at(12), LifecycleRoot: "/srv/w"},
		{Harness: "opencode", ID: "ses_repo", Title: "repo work", Root: "/srv/w/repo", State: "idle", LastActivity: at(11), LifecycleRoot: "/srv/w"},
		{Harness: "opencode", ID: "ses_below", Title: "below the agent", Root: "/srv/w/c/sub", State: "idle", LastActivity: at(10), LifecycleRoot: "/srv/w"},
		{Harness: "opencode", ID: "ses_above", Title: "above the agent", Root: "/srv/w", State: "idle", LastActivity: at(9), LifecycleRoot: "/srv/w"},
	}
}

func agentHandler(rows []Session, ws ...AgentWorkspace) http.Handler {
	o := v2Opts()
	o.AgentWorkspaces = ws
	return NewHandlerOptions(v2Src{&fakeSource{rows: rows}}, nil, o)
}

var agentC = AgentWorkspace{Path: "/srv/w/c", Label: "Worker C", Project: "cirak", Harness: "claudecode"}

func section(body, id string) string {
	i := strings.Index(body, `<h2 id="`+id+`">`)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	if j := strings.Index(rest, "</section>"); j >= 0 {
		return rest[:j]
	}
	return rest
}

func TestAgentWorkspaceOverviewIsApartFromRepositories(t *testing.T) {
	_, body, _ := v2Get(t, agentHandler(agentRowsFixture(), agentC), "/history")
	agents, repos := section(body, "h-agents"), section(body, "h-repos")
	if !strings.Contains(agents, "Worker C") || !strings.Contains(agents, "cirak") {
		t.Fatalf("Agents section lacks the workspace:\n%s", agents)
	}
	if !strings.Contains(agents, `title="/srv/w/c"`) {
		t.Errorf("the agent row does not carry its path")
	}
	if strings.Contains(agents, "repo work") || strings.Contains(agents, "/srv/w/repo") {
		t.Errorf("a repository leaked into Agents")
	}
	if strings.Contains(repos, `title="/srv/w/c"`) || strings.Contains(repos, "Worker C") {
		t.Errorf("the agent workspace is listed under Repositories:\n%s", repos)
	}
	// exact match: a session below or above the workspace is a repository session, not an agent
	for _, p := range []string{"/srv/w/c/sub", "/srv/w/repo"} {
		if !strings.Contains(repos, p) {
			t.Errorf("%s missing from Repositories", p)
		}
	}
	if strings.Contains(agents, "/srv/w/c/sub") {
		t.Errorf("a prefix match put a session below the workspace into Agents")
	}
	if strings.Index(body, `id="h-agents"`) > strings.Index(body, `id="h-repos"`) {
		t.Errorf("Agents must come before Repositories")
	}
}

func TestAgentWorkspacesAbsentChangesNothing(t *testing.T) {
	_, with, _ := v2Get(t, agentHandler(agentRowsFixture()), "/history")
	_, sess, _ := v2Get(t, agentHandler(agentRowsFixture()), "/sessions")
	if strings.Contains(with, "h-agents") || strings.Contains(sess, `class="sessions agents"`) {
		t.Errorf("an Agents section appeared without the key")
	}
	// a configured workspace with no session draws no section either
	_, none, _ := v2Get(t, agentHandler(agentRowsFixture(), AgentWorkspace{Path: "/srv/w/none", Label: "None"}), "/history")
	if strings.Contains(none, "h-agents") {
		t.Errorf("an empty workspace drew a section")
	}
}

func TestAgentWorkspaceSessionsPage(t *testing.T) {
	_, body, _ := v2Get(t, agentHandler(agentRowsFixture(), agentC), "/sessions")
	i := strings.Index(body, `<table class="sessions agents">`)
	j := strings.Index(body, `<table class="sessions">`)
	if i < 0 || j < 0 || i > j {
		t.Fatalf("Agents table must precede the repository groups (%d, %d)", i, j)
	}
	agents, groups := body[i:j], body[j:]
	if !strings.Contains(agents, "agent work") || !strings.Contains(agents, "Worker C") {
		t.Errorf("agent row missing:\n%s", agents)
	}
	if strings.Contains(groups, "agent work") {
		t.Errorf("the agent session is also in a repository group")
	}
	for _, id := range []string{"repo work", "below the agent", "above the agent"} {
		if !strings.Contains(groups, id) {
			t.Errorf("%q missing from the groups", id)
		}
	}
}

func TestAgentWorkspaceJSONTwins(t *testing.T) {
	h := agentHandler(agentRowsFixture(), agentC)
	_, body, _ := v2Get(t, h, "/api/state/overview")
	var ov struct {
		Agents       []struct{ Label, Project, Harness string } `json:"agents"`
		Repositories []struct{ Name string }                    `json:"repositories"`
	}
	if err := json.Unmarshal([]byte(body), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.Agents) != 1 || ov.Agents[0].Label != "Worker C" || ov.Agents[0].Project != "cirak" || ov.Agents[0].Harness == "" {
		t.Errorf("agents = %+v", ov.Agents)
	}
	if len(ov.Repositories) != 3 {
		t.Errorf("repositories = %+v, want the three that are not the agent", ov.Repositories)
	}
	_, list, _ := v2Get(t, h, "/api/state")
	if !strings.Contains(list, `"agent_label":"Worker C"`) || strings.Count(list, `"agent_label"`) != 1 {
		t.Errorf("the list model must mark exactly the agent session:\n%s", list)
	}
	_, plain, _ := v2Get(t, agentHandler(agentRowsFixture()), "/api/state")
	if strings.Contains(plain, "agent_") {
		t.Errorf("agent fields without the key")
	}
}

func TestAgentWorkspaceTextIsRedactedAndCapped(t *testing.T) {
	secret := "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ123456"
	ws := AgentWorkspace{Path: "/srv/w/c", Label: "tok " + secret, Project: strings.Repeat("p", 90)}
	_, body, _ := v2Get(t, agentHandler(agentRowsFixture(), ws), "/history")
	_, list, _ := v2Get(t, agentHandler(agentRowsFixture(), ws), "/api/state")
	for _, b := range []string{body, list} {
		if strings.Contains(b, secret) {
			t.Errorf("the planted secret reached the output")
		}
		if strings.Contains(b, strings.Repeat("p", 60)) {
			t.Errorf("the project text was not capped")
		}
	}
}

// The list script puts a session carrying agent_label in the Agents table and the others in the repository groups, as the server does.
func TestAgentWorkspaceScriptMatchesTheServer(t *testing.T) {
	h := agentHandler(agentRowsFixture(), agentC)
	live, _, model, etag := serverLive(t, h, "/sessions")
	var body any
	if err := json.Unmarshal(model, &body); err != nil {
		t.Fatal(err)
	}
	res := runJS(t, map[string]any{"dom": listDOM(), "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "search": "", "pathname": "/sessions",
		"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
		"steps":     []any{map[string]any{"advance": 5000}}})
	if !strings.Contains(res.Live, `class="sessions agents"`) {
		t.Fatalf("the script drew no Agents table:\n%s", res.Live)
	}
	if normHTML(res.Live) != normHTML(live) {
		t.Errorf("script and server differ.\nscript: %s\nserver: %s", normHTML(res.Live), normHTML(live))
	}
}

// R1238-FIX-1 P3-2: an archived agent session carries the Archived chip in the server HTML and in the script, like a repository row.
func TestAgentWorkspaceArchivedChip(t *testing.T) {
	rows := agentRowsFixture()
	rows[0].Archived = true
	h := agentHandler(rows, agentC)
	live, _, model, etag := serverLive(t, h, "/sessions?archived=1")
	i := strings.Index(live, `<table class="sessions agents">`)
	j := strings.Index(live, `<table class="sessions">`)
	if i < 0 || j < 0 || !strings.Contains(live[i:j], `<span class="chip chip--outline">Archived</span>`) {
		t.Fatalf("the archived agent row has no Archived chip:\n%s", live)
	}
	if strings.Count(live[i:j], "Archived") != 1 {
		t.Errorf("the Archived chip is not on exactly one agent row")
	}
	var body any
	if err := json.Unmarshal(model, &body); err != nil {
		t.Fatal(err)
	}
	res := runJS(t, map[string]any{"dom": listDOM(), "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "search": "?archived=1", "pathname": "/sessions",
		"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
		"steps":     []any{map[string]any{"advance": 5000}}})
	if normHTML(res.Live) != normHTML(live) {
		t.Errorf("script and server differ for an archived agent row.\nscript: %s\nserver: %s", normHTML(res.Live), normHTML(live))
	}
}

// R1238-FIX-1 nit: with both tables on the Sessions page no two regions are labelled by the same element, in the server HTML and the script.
func TestAgentWorkspaceRegionsHaveDistinctNames(t *testing.T) {
	h := agentHandler(agentRowsFixture(), agentC)
	live, _, model, etag := serverLive(t, h, "/sessions")
	check := func(where, html string) {
		for _, id := range []string{"h-agents-cap", "h-groups-cap"} {
			if strings.Count(html, `aria-labelledby="`+id+`"`) != 1 || strings.Count(html, `id="`+id+`"`) != 1 {
				t.Errorf("%s: region label %s is not one region naming one caption:\n%s", where, id, html)
			}
		}
		if strings.Count(html, `aria-labelledby="h-main"`) != 0 {
			t.Errorf("%s: a table region is still labelled by h-main", where)
		}
	}
	check("server", live)
	var body any
	if err := json.Unmarshal(model, &body); err != nil {
		t.Fatal(err)
	}
	res := runJS(t, map[string]any{"dom": listDOM(), "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "search": "", "pathname": "/sessions",
		"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
		"steps":     []any{map[string]any{"advance": 5000}}})
	check("script", res.Live)
	// without an agent workspace the page is unchanged: the one table keeps h-main
	plain, _, _, _ := serverLive(t, agentHandler(agentRowsFixture()), "/sessions")
	if !strings.Contains(plain, `aria-labelledby="h-main"`) || strings.Contains(plain, "h-groups-cap") {
		t.Errorf("without agent workspaces the groups region changed:\n%s", plain)
	}
}

// R1238-FIX-1 P3-3: the configured harness hint does not replace the real harness of a workspace's sessions in the Overview.
func TestAgentWorkspaceHintDoesNotHideTheRealHarness(t *testing.T) {
	ws := AgentWorkspace{Path: "/srv/w/c", Label: "Worker C", Harness: "opencode"} // the session in /srv/w/c is claudecode
	_, body, _ := v2Get(t, agentHandler(agentRowsFixture(), ws), "/history")
	sec := section(body, "h-agents")
	if sec == "" {
		t.Fatalf("no Agents section:\n%s", body)
	}
	if !strings.Contains(sec, "Claude Code") {
		t.Errorf("the real harness (Claude Code) is not shown:\n%s", sec)
	}
}
