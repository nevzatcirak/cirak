package dashboard

import (
	"strings"
	"testing"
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
