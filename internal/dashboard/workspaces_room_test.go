package dashboard

import (
	"strings"
	"testing"
	"time"
)

// ROOM (D222, task #2759): the Workspaces page says at the top how many workspaces this server has of how many it has room for, and that this is the server's limit.
func TestTheWorkspacesPageSaysHowManyOfTheServersLimit(t *testing.T) {
	m := wsModel()
	m.Limit = 24
	body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces").Body.String()
	want := `<h1 id="h-main">Workspaces</h1>` + "\n" + `<p class="label" id="ws-room">3 of 24: this server has room for 24 workspaces, running and stopped (the operator sets it, max_workspaces in the lifecycle file). A project&#39;s own number of workspaces is on its page.</p>`
	if !strings.Contains(body, want) {
		t.Errorf("the page lacks the count at the top:\n%s", body)
	}
	m.Limit = 3
	if body := wsGet(t, &fakeWorkspaces{model: m}, "/workspaces").Body.String(); !strings.Contains(body, `id="ws-room">3 of 3: this server is full, no new workspace can be made`) {
		t.Errorf("a full server: %s", body)
	}
	empty := WorkspacesModel{Limit: 24}
	if body := wsGet(t, &fakeWorkspaces{model: empty}, "/workspaces").Body.String(); !strings.Contains(body, `id="ws-room">0 of 24:`) {
		t.Error("an empty server has no count")
	}
	if body := wsGet(t, &fakeWorkspaces{model: wsModel()}, "/workspaces").Body.String(); strings.Contains(body, "ws-room") {
		t.Error("a count without a known limit")
	}
}

// ROOM item 7 (D222): a workspace that can go is marked (no project, nothing running, asleep 5 days or more), with its export first; nothing goes by itself.
func TestTheWorkspacesPageMarksWhatCanGo(t *testing.T) {
	const mark = "Can go: no project, nothing running, asleep for 6 days. Removing it exports its work first (on its page); nothing is removed by itself."
	old := WorkspaceRow{ID: wsB, Name: "old", Template: "standard", Record: "stopped", Daemon: "stopped", DaemonKnown: true, LastUse: wsNow.Add(-6 * 24 * time.Hour), SessionsKnown: true}
	body := wsGet(t, &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{old}}}, "/workspaces").Body.String()
	if !strings.Contains(body, `<p class="chip chip--warn chip--wrap ws-cango">`+mark+`</p>`) {
		t.Errorf("an old workspace of no project is not marked:\n%s", body)
	}
	for name, r := range map[string]WorkspaceRow{
		"of a project":        func() WorkspaceRow { x := old; x.Project, x.WorkspaceName = "api", "main"; return x }(),
		"running":             func() WorkspaceRow { x := old; x.Record, x.Daemon = "running", "running"; return x }(),
		"the daemon runs it":  func() WorkspaceRow { x := old; x.Daemon = "running"; return x }(),
		"a session runs":      func() WorkspaceRow { x := old; x.SessionsRunning = 1; return x }(),
		"asleep for 4 days":   func() WorkspaceRow { x := old; x.LastUse = wsNow.Add(-4 * 24 * time.Hour); return x }(),
		"never used, unknown": func() WorkspaceRow { x := old; x.LastUse = time.Time{}; return x }(),
		"failed":              func() WorkspaceRow { x := old; x.Record = "failed"; return x }(),
	} {
		if body := wsGet(t, &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{r}}}, "/workspaces").Body.String(); strings.Contains(body, "ws-cango") {
			t.Errorf("%s is marked", name)
		}
	}
	five := old
	five.LastUse = wsNow.Add(-5 * 24 * time.Hour)
	if body := wsGet(t, &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{five}}}, "/workspaces").Body.String(); !strings.Contains(body, "asleep for 5 days") {
		t.Error("5 days is not marked")
	}
}
