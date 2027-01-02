package dashboard

import (
	"strings"
	"testing"
	"time"
)

// AGENT-PAGE item 2 and 3 (task #2720, D212): an agent's page as G-Agent and G-Agent-New. Back to its project; Project and Workspace as rows (three projects may have a "main"); the job;
// what it said last; what it did, as a count that opens the steps; "Why <name>?" (NAMES-WHY); a button that says "Stop the workspace". An agent that has done nothing yet offers the
// sentence for Chat to copy.

func agentPageOfKindi(t *testing.T) string {
	t.Helper()
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true}}}}
	return fit2Get(t, fit2Source(fit2Closed()), fit3Model(), Options{Workspaces: ws}, "/projects/login-keycloak/main/kindi")
}

func TestTheAgentPageIsGAgent(t *testing.T) {
	b := agentPageOfKindi(t)
	wantAll(t, "the agent's page", b,
		`<p class="back"><a href="/projects/login-keycloak">login-keycloak</a></p>`,
		`<h1 id="h-main">Kindi</h1><p class="agent-kind" lang="en">Security</p>`,
		`<dt>Project</dt><dd>login-keycloak</dd>`, `<dt>Workspace</dt><dd>main</dd>`, // LAYOUT-5: rows of the facts, no two rows under the name on a phone
		`<p class="label">Its job, from Chat, <time datetime="`, // AGENT-WIDE item 2: with the day and time of the first request
		`<h2 class="agent-h">What it said last</h2><p>Sign-in works. A second person is refused, as it should be.</p>`,
		`<h2 id="h-did">Step by step</h2>`, `<summary class="fold"><b>Earlier jobs</b></summary>`,
		`<h3 class="agent-h">Why Kindi?</h3><p>`, "Al-Kindi", `<details class="atech"><summary class="fold"><b>Technical details</b></summary>`,
		`>Stop the workspace</button>`)
	wantNone(t, "the agent's page", b, "Back to home", `class="agent-tabs"`, ", in <a", "Stop Kindi")
	// V6-2b: head, job, map, steps, what it said last, result and technical details, then the earlier jobs
	last, in := -1, []string{`<header class="agent-head">`, `class="agent-job"`, `id="asteps"`, "What it said last", `class="ag2-aside"`, `class="ag2-earlier"`}
	for _, o := range in {
		i := strings.Index(b, o)
		if i < last || i < 0 {
			t.Errorf("%q is not in its place (at %d, after %d)", o, i, last)
		}
		last = i
	}
	wantNone(t, "the agent's page says each thing once", b, "What it did", "Latest", `class="agent-work`)
}

func TestTheChangesOfAnAgentAreARowWhileTheWorkRowWaitsForD215(t *testing.T) {
	b := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), Options{}, "/projects/login-keycloak/main/kindi")
	wantAll(t, "the changes row", b, `<div class="agent-dl-changes"><dt><a href="/projects/login-keycloak/main/kindi?tab=changes"`)
	wantNone(t, "the page before WORK-STATE", b, "Its work")
	tab := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	wantAll(t, "the Changes tab", tab, `<p class="back"><a href="/projects/login-keycloak/main/kindi">Kindi</a></p>`)
}

func TestAnAgentWithNothingDoneYetOffersTheSentenceForChat(t *testing.T) {
	b := fit2Get(t, &trSource{fakeSource: &fakeSource{}, model: fit2Model()}, fit3Model(), Options{}, "/projects/login-keycloak/main/shannon")
	wantAll(t, "the new agent's page", b, `<h2 id="h-say" class="home-say-h">Give it a job from Chat</h2>`,
		`<p class="home-say-text">“In login-keycloak, ask Shannon to start on a first job.”</p>`,
		`<button class="btn btn--primary" type="button" id="copy" data-copy="In login-keycloak, ask Shannon to start on a first job." hidden>Go on in Chat</button>`,
		`<script src="/dashboard.js"></script>`, `<h2 class="agent-h">Why Shannon?</h2>`)
	wantNone(t, "the new agent's page", b, "agent-quiet", "What it said last", "What it did")
	tr := turkishGet(t, NewHandlerOptions(&trSource{fakeSource: &fakeSource{}, model: fit2Model()}, nil, Options{Projects: fakeProjectPages{m: fit3Model()}, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/shannon")
	wantAll(t, "the Turkish new agent's page", tr, "Chat&#39;ten ona bir iş verin", "“login-keycloak projesinde Shannon ajanından ilk işine başlamasını iste.”", "Neden Shannon?", ">Proje<", ">Çalışma alanı<")
}

func TestTheJobFallsBackToTheFirstWordsChatSent(t *testing.T) {
	m := fit2Model()
	m.Runs = append([]TranscriptRun{{Prompt: "Read the sign-in code\nand say what is weak.", Started: v2Now.Add(-3 * time.Hour), Ended: v2Now.Add(-2 * time.Hour)}}, m.Runs...)
	for i := range m.Runs[1:] {
		m.Runs[i+1].Prompt = ""
	}
	s := fit2Session("11111111-1111-4111-8111-111111111111", "/srv/state/"+fit2WS+"/work/kindi", v2Now)
	s.Title = ""
	pm := fit3Model()
	for i := range pm.Rows[0].Workspaces[0].Agents {
		pm.Rows[0].Workspaces[0].Agents[i].Title = ""
	}
	b := fit2Get(t, fit2Source(m, s), pm, Options{}, "/projects/login-keycloak/main/kindi")
	wantAll(t, "the job of a session without a title", b, `<p class="label">Its job, from Chat, <time datetime="`+v2Now.Add(-3*time.Hour).UTC().Format(time.RFC3339)+`" data-loc="dt">`+v2Now.Add(-3*time.Hour).UTC().Format("2006-01-02 15:04 UTC")+`</time></p><p>Read the sign-in code and say what is weak.</p>`)
}
