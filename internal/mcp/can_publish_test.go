package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// PUB-3 part 2: the answer of create_session{project} tells can_publish, only for a seeded workspace, as a plain flag (never a path, a URL or a reason text).
func TestTheWorkspaceObjectTellsCanPublishOnlyForASeededWorkspace(t *testing.T) {
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: true, CanPublish: true}); !w.CanPublish {
		t.Error("a seeded workspace that can publish")
	}
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: false, CanPublish: true}); w.CanPublish {
		t.Error("an unseeded workspace has no repository to publish from")
	}
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: true}); w.CanPublish {
		t.Error("a view that does not say yes")
	}
	b, _ := json.Marshal(workspaceInfoOf("ws_x", WorkspaceView{State: "running", Seeded: true, CanPublish: true}))
	if !strings.Contains(string(b), `"can_publish":true`) || !strings.Contains(string(b), `"can_push":false`) {
		t.Errorf("%s", b)
	}
}
