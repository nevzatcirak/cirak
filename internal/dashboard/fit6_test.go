package dashboard

import (
	"strings"
	"testing"
	"time"
)

// CONSOLE-FIT-6 (D190): the last differences to the approved screens: the agent's page (the workspace, one block at the top, the buttons at the foot, the person's own words),
// the Changes tab (a short line, the long one folded, Decline quiet), Settings (the provider's name, no foot link) and History (the wait says for what).

func fit6Model(prompt string, bootstrap bool) TranscriptModel {
	m := fit2Model()
	for i := range m.Runs { // AGENT-WIDE item 2: the job is the first request, so the older runs send none here
		m.Runs[i].Prompt = ""
	}
	m.Runs[len(m.Runs)-1].Prompt = prompt
	m.Runs[len(m.Runs)-1].Bootstrap = bootstrap
	return m
}

func TestFit6TheAgentsPageIsTheApprovedOne(t *testing.T) {
	body := fit2Get(t, fit2Source(fit6Model("Try the sign-in with a real Keycloak and say what breaks.", false)), s4Agents(), Options{Workspaces: &fakeWorkspaces{}}, "/projects/login-keycloak/main/kindi")
	for _, want := range []string{
		`<div class="agent-top"><p class="back"><a href="/projects/login-keycloak">login-keycloak</a></p>
<header class="agent-head">`, // AGENT-PAGE (D212): back to the project, and the kind of work under the name
		`<p class="agent-kind" lang="en">Security</p>`,
		"<p>Try the sign-in with a real Keycloak and say what breaks.</p>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{`id="projects-foot"`, `href="/workspaces">Workspaces</a>`, "<p>Try the sign-in with a real Keycloak</p>"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page has %q", bad)
		}
	}
	// the fixed prompt of a create is never the person's words: the title stays
	body = fit2Get(t, fit2Source(fit6Model("You are an agent of Cirak. Read AGENTS.md.", true)), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	if strings.Contains(body, "You are an agent") || !strings.Contains(body, "<p>Try the sign-in with a real Keycloak</p>") {
		t.Error("the bootstrap prompt was shown as the job")
	}
	// AGENT-WIDE item 2 (D234): its job is the FIRST request, not the newest one (CONSOLE-FIT-6 showed the newest)
	m := fit6Model("go on with the next part", false)
	m.Runs[0].Prompt = "an older job"
	if body := fit2Get(t, fit2Source(m), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi"); !strings.Contains(body, "<p>an older job</p>") || strings.Contains(body, "<p>go on with the next part</p>") {
		t.Error("the first request is not the job")
	}
	// the words are cleaned and cut like the answer, and escaped
	long := "<b>x</b> " + strings.Repeat("word ", 200)
	body = fit2Get(t, fit2Source(fit6Model(long, false)), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	if strings.Contains(body, "<b>x</b>") || !strings.Contains(body, "…</p>") {
		t.Error("the person's words are not escaped or not cut")
	}
	// the project list keeps its foot link
	if body := fit2Get(t, NullSource{}, s4Agents(), Options{Workspaces: &fakeWorkspaces{}}, "/projects"); !strings.Contains(body, `id="projects-foot"`) {
		t.Error("the projects page lost its Workspaces link")
	}
}

func TestFit6TheChangesBarIsShortAndTheRestIsFolded(t *testing.T) {
	link := func(id string) (string, bool) { return "https://code.example/w/" + id + "/", true }
	o := Options{WorkspaceCodeLink: link, Workspaces: &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "main", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true, Editor: true}}}}}
	body := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), o, "/projects/login-keycloak/main/kindi?tab=changes")
	foot := between(t, body, `<footer class="agent-acts">`, `</footer>`)
	if !strings.Contains(foot, `<footer class="agent-acts"><p class="agent-acts-line">All checks passed</p><button class="btn btn--primary" type="button" data-merge="merge"`) || !strings.Contains(foot, ">Open in VS Code</a>") {
		t.Errorf("the bar: %s", foot)
	}
	for _, bad := range []string{"All the checks Cirak can read", "decline", "<code>"} {
		if strings.Contains(foot, bad) {
			t.Errorf("the bar has %q", bad)
		}
	}
	why := between(t, body, `<details class="rest need-checks"><summary>What Cirak checks</summary>`, `</details>`)
	if !strings.Contains(why, "All the checks Cirak can read passed.") || !strings.Contains(why, "<code>0123456</code>") {
		t.Errorf("the folded part: %s", why)
	}
	if !strings.Contains(body, `<button class="btn-quiet" type="button" data-merge="decline"`) {
		t.Error("Decline is not the quiet button")
	}
	// a request that does not wait has no bar of its own (agentAsk offers only one that waits), so "All checks passed" is never said of it
	body = fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("deciding")), o, "/projects/login-keycloak/main/kindi?tab=changes")
	if strings.Contains(body, "All checks passed") {
		t.Error("a request that does not wait says All checks passed")
	}
}

func TestFit6SettingsSaysTheProviderAndHasNoFootLink(t *testing.T) {
	for issuer, want := range map[string]string{"keycloak": "Keycloak", "login.example.org": "login.example.org", "ä": "Ä", "": ""} {
		if got := providerName(issuer); got != want {
			t.Errorf("%q: %q, want %q", issuer, got, want)
		}
	}
	_, body := settingsGet(t, fitHandler(), "/settings")
	for _, want := range []string{`<span class="sname">Signing in</span><span class="sval">Keycloak</span>`, `<span class="sname">Server health</span><span class="sval">All good</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(body, "own checks") || strings.Contains(body, "On, ") {
		t.Error("the foot link or On, is back")
	}
	if !strings.Contains(mustAsset(t, "assets/dashboard.css"), ".soon { margin: 0 0 var(--space-4); padding: 14px var(--space-4); border-radius: 0;") {
		t.Error("the yellow block's corners are not square (C-Settings)")
	}
}

func TestFit6TheWaitSaysWhatItWaitsFor(t *testing.T) {
	_, body := settingsGet(t, fitHandler(), "/history")
	if !strings.Contains(body, `<text class="hseg-words" visibility="hidden" x="6" y="50%">Pull request, waits for you</text>`) {
		t.Error("Hopper's wait does not say it waits for a pull request")
	}
	// without the request the wait that goes on is a permission's
	now := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	pm := fitProjects(now)
	pm.Merges = nil
	h := NewHandlerOptions(&fakeSource{rows: fitSessions()}, nil, Options{Now: func() time.Time { return now }, History: &fakeHistory{read: fitHistory(now)}, Projects: fakeProjectPages{m: pm},
		AgentWorkspaces: []AgentWorkspace{{Path: "/work/hopper", Label: "hopper", Project: "cirak"}}})
	_, body = settingsGet(t, h, "/history")
	if !strings.Contains(body, `<text class="hseg-words" visibility="hidden" x="6" y="50%">Asks for a permission</text>`) || strings.Contains(withoutFrame(body), "Pull request") {
		t.Error("a wait without a request names a pull request")
	}
	// a request that was declined does not wait
	pm = fitProjects(now)
	pm.Merges[0].State = "declined"
	h = NewHandlerOptions(&fakeSource{rows: fitSessions()}, nil, Options{Now: func() time.Time { return now }, History: &fakeHistory{read: fitHistory(now)}, Projects: fakeProjectPages{m: pm},
		AgentWorkspaces: []AgentWorkspace{{Path: "/work/hopper", Label: "hopper", Project: "cirak"}}})
	if _, body = settingsGet(t, h, "/history"); strings.Contains(withoutFrame(body), "Pull request") {
		t.Error("a declined request still waits on the bar")
	}
	// a wait that ended is not the request that waits now
	r := fitHistory(now)
	at := func(hh, mm int) time.Time { return time.Date(2026, 12, 29, hh, mm, 0, 0, time.UTC) }
	r.Entries = []HistoryEntry{{T: at(19, 0), Session: "claudecode:ses_hopper", Title: "Found it", State: "running"}, {T: at(19, 20), Session: "claudecode:ses_hopper", Title: "Found it", State: "waiting_for_permission"},
		{T: at(19, 50), Session: "claudecode:ses_hopper", Title: "Found it", State: "running"}}
	h = NewHandlerOptions(&fakeSource{rows: fitSessions()}, nil, Options{Now: func() time.Time { return now }, History: &fakeHistory{read: r}, Projects: fakeProjectPages{m: fitProjects(now)},
		AgentWorkspaces: []AgentWorkspace{{Path: "/work/hopper", Label: "hopper", Project: "cirak"}}})
	if _, body = settingsGet(t, h, "/history"); strings.Contains(withoutFrame(body), "Pull request") || !strings.Contains(body, ">Asked for a permission</text>") {
		t.Error("a wait that ended names the request that waits now")
	}
}

func TestFit6TheHistoryTitleHasItsButtonsAndTheListItsWidth(t *testing.T) {
	_, body := settingsGet(t, fitHandler(), "/history")
	if !strings.Contains(body, `<div class="hist-top"><h1 id="h-main">Tuesday</h1>
<p class="hist-days">`) {
		t.Error("the buttons are not beside the title")
	}
	css := mustAsset(t, "assets/dashboard.css")
	for _, want := range []string{".hevents { list-style: none; margin: 28px 0 0; padding: 0; max-width: 47.5rem; }", ".hist-top { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between;"} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css lacks %s", want)
		}
	}
}

// FIT-FINAL (R2559-C P2-1): the key of a waiting request on History is project, workspace and agent. A request that waits in ANOTHER project, for a workspace and an agent with the same
// names, never makes this agent's bar say "Pull request, waits for you" (the probe of the review, as a test).
func TestFitFinalARequestOfAnotherProjectNeverLightsABar(t *testing.T) {
	now := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	hist := func(project string) string {
		pm := fitProjects(now)
		pm.Merges[0].Project = project
		h := NewHandlerOptions(&fakeSource{rows: fitSessions()}, nil, Options{Now: func() time.Time { return now }, History: &fakeHistory{read: fitHistory(now)}, Projects: fakeProjectPages{m: pm},
			AgentWorkspaces: []AgentWorkspace{{Path: "/work/hopper", Label: "hopper", Project: "cirak"}}})
		_, body := settingsGet(t, h, "/history")
		return body
	}
	if !strings.Contains(hist("cirak"), "Pull request, waits for you") {
		t.Fatal("the request of this very project does not light the bar")
	}
	if b := hist("some-other-project"); strings.Contains(withoutFrame(b), "Pull request") {
		t.Error("a request of another project, same workspace and agent names, lit a bar")
	}
}

// withoutFrame is a page without the list of agents at its left (AGENT-WIDE): an agent's job title there may say anything.
func withoutFrame(b string) string {
	i := strings.Index(b, `<nav class="anav"`)
	if i < 0 {
		return b
	}
	j := strings.Index(b[i:], "</nav>")
	if j < 0 {
		return b
	}
	return b[:i] + b[i+j+len("</nav>"):]
}
