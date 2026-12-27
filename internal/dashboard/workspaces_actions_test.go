package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

// STOP-BTN (task #2123): the Start and Stop buttons on the page of a workspace and on its row of the list, when the write socket is on (WorkspacesModel.ActionsOn).

func actionsSrc() *fakeWorkspaces {
	m := wsModel()
	m.ActionsOn = true
	return &fakeWorkspaces{model: m}
}

var actButtonRe = regexp.MustCompile(`<button class="btn" type="button" data-act="(start|stop|stop-anyway)" data-ws="(ws_[a-z2-7]{26})" data-name="([^"]*)"( data-running="(\d+)")?( hidden)?>([^<]*)</button>`)

func acts(body string) map[string][]string { // "act ws" -> [name, running, hidden, label]
	out := map[string][]string{}
	for _, m := range actButtonRe.FindAllStringSubmatch(body, -1) {
		out[m[1]+" "+m[2]] = []string{m[3], m[5], m[6], m[7]}
	}
	return out
}

func TestTheRunningWorkspacesPageHasStopAndAHiddenStopAnywayAndTheScript(t *testing.T) {
	body := wsGet(t, actionsSrc(), "/workspaces/"+wsA).Body.String()
	got := acts(body)
	if len(got) != 2 {
		t.Fatalf("buttons %v\n%s", got, body)
	}
	if s := got["stop "+wsA]; s == nil || s[0] != "acme-api" || s[1] != "1" || s[2] != "" || s[3] != "Stop" {
		t.Errorf("the Stop button: %v", s)
	}
	if s := got["stop-anyway "+wsA]; s == nil || s[2] == "" || s[3] != "Stop anyway" {
		t.Errorf("the Stop anyway button must be hidden until a Stop is refused: %v", s)
	}
	for _, want := range []string{`<script src="/dashboard-wsactions.js"></script>`, `data-out role="status"`, "Start and stop are here"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "are not available from the console yet") || strings.Contains(body, "Delete is not available") {
		t.Error("the page still says start and stop, or removing, are not available")
	}
}

func TestTheStoppedWorkspacesPageHasStartOnly(t *testing.T) {
	body := wsGet(t, actionsSrc(), "/workspaces/"+wsB).Body.String()
	got := acts(body)
	if len(got) != 1 || got["start "+wsB] == nil || got["start "+wsB][3] != "Start" {
		t.Fatalf("buttons %v", got)
	}
	if !strings.Contains(body, `<script src="/dashboard-wsactions.js"></script>`) {
		t.Error("no script")
	}
}

func TestAWorkspaceNeitherRunningNorStoppedHasNoButtonsAndThePageNoScript(t *testing.T) {
	m := wsModel()
	m.ActionsOn = true
	m.Rows = append(m.Rows,
		WorkspaceRow{ID: "ws_dddddddddddddddddddddddddd", Name: "old", Template: "standard", Record: "dormant", Daemon: "stopped", DaemonKnown: true},
		WorkspaceRow{ID: "ws_eeeeeeeeeeeeeeeeeeeeeeeeee", Name: "unknown", Template: "standard", Record: "running", Daemon: "", DaemonKnown: true},
		WorkspaceRow{ID: "ws_ffffffffffffffffffffffffff", Name: "making", Template: "standard", Record: "creating", Daemon: "creating", DaemonKnown: true})
	src := &fakeWorkspaces{model: m}
	for _, id := range []string{wsC, "ws_dddddddddddddddddddddddddd", "ws_eeeeeeeeeeeeeeeeeeeeeeeeee", "ws_ffffffffffffffffffffffffff"} {
		body := wsGet(t, src, "/workspaces/"+id).Body.String()
		if got := acts(body); len(got) != 0 || strings.Contains(body, "dashboard-wsactions.js") {
			t.Errorf("%s: buttons %v or a script", id, got)
		}
	}
}

func TestWithTheSocketOffNoButtonNoScriptAndTheNoteSaysHowToEnableIt(t *testing.T) {
	src := &fakeWorkspaces{model: wsModel()} // ActionsOn false
	for _, target := range []string{"/workspaces", "/workspaces/" + wsA, "/workspaces/" + wsB} {
		body := wsGet(t, src, target).Body.String()
		if got := acts(body); len(got) != 0 || strings.Contains(body, "dashboard-wsactions.js") || strings.Contains(body, "data-act") {
			t.Errorf("%s: buttons %v or a script", target, got)
		}
	}
	body := wsGet(t, src, "/workspaces/"+wsA).Body.String()
	if !strings.Contains(body, "console.workspaces_socket") || !strings.Contains(body, "not switched on") {
		t.Errorf("the page does not say how to switch it on:\n%s", body)
	}
}

func TestTheListHasTheRightButtonOnEachRowAndTheScriptOnce(t *testing.T) {
	body := wsGet(t, actionsSrc(), "/workspaces").Body.String()
	got := acts(body)
	if got["stop "+wsA] == nil || got["stop-anyway "+wsA] == nil || got["start "+wsB] == nil || len(got) != 3 {
		t.Fatalf("buttons %v", got)
	}
	if strings.Count(body, `<script src="/dashboard-wsactions.js">`) != 1 {
		t.Error("the script must be loaded exactly once")
	}
}

// A name with markup is escaped in the attribute; the id is of its closed shape or no button is made.
func TestTheButtonNameIsEscapedAndABadIDMakesNoButton(t *testing.T) {
	m := wsModel()
	m.ActionsOn = true
	m.Rows[0].Name = `"><img src=x onerror=alert(1)>`
	m.Rows[1].ID = "ws_../../x"
	src := &fakeWorkspaces{model: m}
	body := wsGet(t, src, "/workspaces/"+wsA).Body.String()
	if strings.Contains(body, "<img") || strings.Contains(body, `onerror=alert(1)>`) && !strings.Contains(body, "&lt;img") && !strings.Contains(body, "&#34;&gt;&lt;img") {
		t.Errorf("the name is not escaped:\n%s", body)
	}
	list := wsGet(t, src, "/workspaces").Body.String()
	if strings.Contains(list, "ws_../") {
		t.Error("a bad id reached the list")
	}
}
