package dashboard

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-FIT-3 (D190): the Changes tab is C-Changes: a sentence title, the files in the text font, and, when a request of MRG-2 waits for this agent, the same card as Home's
// (askWaits is the one rule of both), with Open in VS Code and no Stop.

func fit3Ask(state string) ProjectMergeAsk {
	a := askAt(state, "Stop a second Cirak before it touches the running one")
	a.Project, a.Workspace, a.Agent = "login-keycloak", "main", "kindi"
	return a
}

func fit3Model(asks ...ProjectMergeAsk) ProjectPagesModel {
	m := s4Agents()
	m.Merges = asks
	return m
}

func TestFit3TheChangesTabHasTheWaitingRequestsCard(t *testing.T) {
	link := func(id string) (string, bool) { return "https://code.example/w/" + id + "/", true }
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true, Editor: true}}}}
	o := Options{WorkspaceCodeLink: link, Workspaces: ws}
	body := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), o, "/projects/login-keycloak/main/kindi?tab=changes")
	for _, want := range []string{
		`data-merge="merge" data-project="login-keycloak" data-request="` + askID + `" hidden>Merge</button>`,
		`data-merge="decline" data-project="login-keycloak" data-request="` + askID + `" hidden>Decline</button>`,
		"Commit <code>0123456</code>",
		"All the checks Cirak can read passed.", `data-merge-result`, `<script src="/dashboard-merge.js"></script>`, "Open in VS Code",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the changes tab lacks %q", want)
		}
	}
	// FIT-STACK (task #2547): "See 3 files" is not on this tab, the files are on the page itself
	for _, bad := range []string{`data-act="stop"`, "dashboard-wsactions.js", "Stop Kindi", "See 3 files", "pull/7/files"} {
		if strings.Contains(body, bad) {
			t.Errorf("the changes tab has %q", bad)
		}
	}
	// What it did keeps the Stop and has no merge button: the request's buttons stand on the Changes tab and on Home only
	did := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), o, "/projects/login-keycloak/main/kindi")
	if strings.Contains(did, "data-merge=") || strings.Contains(did, "dashboard-merge.js") || !strings.Contains(did, `data-act="stop"`) {
		t.Error("What it did: a merge button, or no Stop")
	}
}

func TestFit3OnlyARequestThatWaitsForThisAgentIsOffered(t *testing.T) {
	expired := fit3Ask("pending")
	expired.Expires = v2Now.Add(-time.Second).Format(time.RFC3339)
	bad := fit3Ask("pending")
	bad.Request = "not-a-request"
	cases := map[string]ProjectMergeAsk{"expired": expired, "of another shape": bad}
	for _, st := range []string{"deciding", "merged", "declined", "expired", "failed", "unknown"} {
		cases[st] = fit3Ask(st)
	}
	for name, f := range map[string]func(*ProjectMergeAsk){"another agent": func(a *ProjectMergeAsk) { a.Agent = "popper" }, "another workspace": func(a *ProjectMergeAsk) { a.Workspace = "other" },
		"another project": func(a *ProjectMergeAsk) { a.Project = "api" }} {
		a := fit3Ask("pending")
		f(&a)
		cases[name] = a
	}
	for name, a := range cases {
		body := fit2Get(t, fit2Source(fit2Model()), fit3Model(a), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
		if strings.Contains(body, "data-merge=") || strings.Contains(body, "dashboard-merge.js") {
			t.Errorf("%s: offered", name)
		}
	}
	// Home and the tab agree: what one offers, the other offers (one rule, askWaits)
	for name, a := range cases {
		home, _ := homeMerges(i18n.EN, fit3Model(a), v2Now)
		if (len(home) > 0) != (agentAsk(i18n.EN, fit3Model(a), a.Project, a.Workspace, a.Agent, v2Now) != nil) {
			t.Errorf("%s: Home and the tab disagree", name)
		}
	}
	// of two waiting requests the newest is the one offered
	old, newer := fit3Ask("pending"), fit3Ask("pending")
	old.Request, old.At = strings.Repeat("a", 32), v2Now.Add(-10*time.Minute).Format(time.RFC3339)
	if v := agentAsk(i18n.EN, fit3Model(old, newer), "login-keycloak", "main", "kindi", v2Now); v == nil || v.Request != askID {
		t.Errorf("%+v", v)
	}
}

func TestFit3TheTitleIsASentenceAndARequestAloneOffersTheTab(t *testing.T) {
	// no session of the agent is read, but a request waits: the tab is there, counted by the pull request's files
	body := fit2Get(t, NullSource{}, fit3Model(fit3Ask("pending")), Options{}, "/projects/login-keycloak/main/kindi")
	if !strings.Contains(body, `<a class="srow" href="/projects/login-keycloak/main/kindi?tab=changes"><span class="sname">Changes</span><span class="sval">3 files</span></a>`) {
		t.Error("a waiting request does not offer the tab")
	}
	tab := fit2Get(t, NullSource{}, fit3Model(fit3Ask("pending")), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	if !strings.Contains(tab, `<h1 id="h-main" class="agent-big">Kindi changed 3 files</h1>`) || !strings.Contains(tab, "data-merge=\"merge\"") || strings.Contains(tab, "Changed files") {
		t.Error("the tab of a request alone")
	}
	none := fit3Ask("pending")
	none.Files = 0
	if tab := fit2Get(t, NullSource{}, fit3Model(none), Options{}, "/projects/login-keycloak/main/kindi?tab=changes"); !strings.Contains(tab, ">What Kindi changed</h1>") {
		t.Error("a request of no counted file")
	}
	one := fit2Model()
	one.Changes = one.Changes[:1]
	if tab := fit2Get(t, fit2Source(one), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi?tab=changes"); !strings.Contains(tab, ">Kindi changed 1 file</h1>") {
		t.Error("one file")
	}
	// the session's count wins over the pull request's
	if tab := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), Options{}, "/projects/login-keycloak/main/kindi?tab=changes"); !strings.Contains(tab, ">Kindi changed 3 files</h1>") {
		t.Error("the session's count")
	}
	// nothing changed and nothing waits: no tab, and ?tab=changes is What it did
	plain := fit2Get(t, NullSource{}, s4Agents(), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	if strings.Contains(plain, "agent-big") || strings.Contains(plain, "?tab=changes") {
		t.Error("a tab of nothing")
	}
}

func TestFit3TheFilesAreInTheTextFontAndTheSmallWordsAre15px(t *testing.T) {
	body := fit2Get(t, fit2Source(fit2Model()), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi?tab=changes")
	if strings.Contains(body, "hrow-text mono") || !strings.Contains(body, `<ul class="hrows agent-rows agent-files" aria-label="Changed files">`) {
		t.Error("the files are not in the text font's rows")
	}
	css, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".agent-rows { font-size: 1rem; }", ".agent-rows .hrow-when, .agent-job .label { font-size: 0.9375rem; }"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
	did := fit2Get(t, fit2Source(fit2Model()), s4Agents(), Options{}, "/projects/login-keycloak/main/kindi")
	if !strings.Contains(did, `<ul class="hrows agent-rows" aria-label="What it did">`) || !strings.Contains(did, `<div class="agent-job"><p class="label">Its job, from Chat, <time`) {
		t.Error("the steps or the job label are not of the 15 px rule")
	}
}
