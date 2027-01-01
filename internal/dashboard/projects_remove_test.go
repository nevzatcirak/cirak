package dashboard

import (
	"strings"
	"testing"
)

// PROJECT-REMOVE: the page that takes a project off the list.

func removeModel(workspaces ...ProjectWorkspaceRow) ProjectPagesModel {
	m := projectModel()
	m.FormOn, m.RemoveOn = true, true
	m.Rows[0].Name, m.Rows[0].Remote = "cirak", "example/lamp"
	m.Rows[0].Workspaces = workspaces
	return m
}

func TestTheRemovePageSaysWhatGoesAndWhatStaysAndOffersTheButtonWhenNothingIsHeld(t *testing.T) {
	w, b := getProjects(t, removeModel(), "/projects/cirak/remove")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	for _, want := range []string{`<h1 id="h-main">Remove cirak</h1>`, `<h2>What goes</h2>`, `<h2>What stays</h2>`, "The branch and the pull requests at GitHub, and the archives.", "Before the copy goes, Cirak archives it",
		`<form id="pr-form" data-project="cirak" action="/projects/cirak/remove" method="post" class="pform">`, `id="pr-go" hidden>Remove cirak</button>`, `id="pr-cancel" href="/projects/cirak">Cancel</a>`,
		`<a class="btn" id="pr-back" href="/projects" hidden>`, `<script src="/dashboard-remove.js">`, `example/lamp`} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(b, "Decide first") {
		t.Error("it asks for a decision where nothing is held")
	}
}

func TestAProjectThatHoldsWorkspacesIsToldFirstAndHasNoButton(t *testing.T) {
	m := removeModel(
		ProjectWorkspaceRow{Name: "main", ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", State: "running", Agents: []ProjectAgentRow{{Name: "ada"}, {Name: "bob"}}},
		ProjectWorkspaceRow{Name: "second", ID: "../bad", State: "stopped"})
	_, b := getProjects(t, m, "/projects/cirak/remove")
	for _, want := range []string{`<h2>Decide first</h2>`, `href="/workspaces/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa?from=remove"`, `<span class="sname">main</span><span class="sval">2 agents</span>`, `<span class="sname">second</span><span class="sval">0 agents</span>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(b, `id="pr-form"`) || strings.Contains(b, "dashboard-remove.js") || strings.Contains(b, `id="pr-go"`) {
		t.Errorf("a button stands over workspaces: form=%v js=%v go=%v", strings.Contains(b, `id="pr-form"`), strings.Contains(b, "dashboard-remove.js"), strings.Contains(b, `id="pr-go"`))
	}
	if strings.Contains(b, `href="/workspaces/../bad"`) || strings.Contains(b, "..%2f") {
		t.Error("a workspace ID outside its shape became a link")
	}
}

func TestTheRemovePageIsOffWhereTheConsoleCannotRemove(t *testing.T) {
	m := removeModel()
	m.RemoveOn = false
	_, b := getProjects(t, m, "/projects/cirak/remove")
	if strings.Contains(b, `id="pr-form"`) || strings.Contains(b, "dashboard-remove.js") || !strings.Contains(b, "not switched on") {
		t.Error("a form stands where removing is off")
	}
	m = removeModel()
	m.FormOn = false
	if _, b = getProjects(t, m, "/projects/cirak/remove"); strings.Contains(b, `id="pr-form"`) {
		t.Error("a form stands where the write surface is off")
	}
	if w, _ := getProjects(t, removeModel(), "/projects/unknown/remove"); w.Code != 404 {
		t.Errorf("an unknown project: %d", w.Code)
	}
	if w, _ := getProjects(t, removeModel(), "/projects/..%2fx/remove"); w.Code == 200 {
		t.Errorf("a bad name: %d", w.Code)
	}
}

func TestTheLinkToTheRemovePageStandsOnTheProjectPageOnlyWhereRemovingIsOn(t *testing.T) {
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if !strings.Contains(b, `<a class="lnk lnk--danger" id="pr-link" href="/projects/cirak/remove" data-sheet="Close" data-back="/projects">Remove this project</a>`) {
		t.Error("no link")
	}
	m := removeModel()
	m.RemoveOn = false
	if _, b = getProjects(t, m, "/projects/cirak"); strings.Contains(b, "pr-link") {
		t.Error("a link where removing is off")
	}
}

// ARCHIVES-ALL (#3051): after a removal the words link to Archives; the bare time stamp is gone.

func TestTheRemovePageHoldsAHiddenLinkToArchivesAndTheScriptShowsItNotTheStamp(t *testing.T) {
	_, b := getProjects(t, removeModel(), "/projects/cirak/remove")
	if !strings.Contains(b, `<a id="pr-arch" href="/archived" hidden>Its copy is in Archives</a>`) {
		t.Error("the page lacks the hidden link to Archives")
	}
	js := readAsset(t, scriptRemove)
	for _, want := range []string{"getElementById('pr-arch')", "ar.hidden = false", "STAMP.test(body.archive)"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if strings.Contains(js, "Its copy is archived") || strings.Contains(js, "' + body.archive + '") {
		t.Error("the script still prints the bare time stamp")
	}
}
