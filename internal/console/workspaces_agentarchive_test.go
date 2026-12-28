package console

import (
	"testing"
	"time"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): POST /workspaces/{id}/agents/{agent}/archive is proxied to the workspaces socket only, with the canonical body {"confirm":"<agent>"} (the
// name the person typed), the removal's bound, and audited with its template and the closed action archive_agent.
func TestTheArchiveAgentTemplateReachesOnlyTheWorkspacesSocketAndIsAudited(t *testing.T) {
	rig := newWsGate(t, true)
	p := "/workspaces/" + wsGateA + "/agents/a1/archive"
	if w := serve(rig.g, wreq(p, ` { "confirm" : "a1" } `)); w.Code != 200 {
		t.Fatalf("archive: %d %s", w.Code, w.Body.String())
	}
	if rig.others() != 0 || rig.wsp.count() != 1 || rig.wsp.calls[0].URL.Path != p || rig.wsp.bodies[0] != `{"confirm":"a1"}` {
		t.Fatalf("calls: other %d workspaces %d bodies %v", rig.others(), rig.wsp.count(), rig.wsp.bodies)
	}
	if d, ok := rig.wsp.calls[0].Context().Deadline(); !ok || time.Until(d) < 50*time.Minute {
		t.Errorf("the gate gives the archive %v, less than the Bridge's own bound", time.Until(d))
	}
	want := ProjectAudit{Event: "workspace_archive_agent", Operator: testUser, Route: "/workspaces/{id}/agents/{agent}/archive", Workspace: wsGateA, Action: "archive_agent", Outcome: "accepted"}
	if len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v, want %+v", rig.audit, want)
	}
	for name, c := range map[string]struct{ path, body string }{
		"no confirmation":         {p, `{}`},
		"another agent":           {p, `{"confirm":"a2"}`},
		"the workspace's ID":      {p, `{"confirm":"` + wsGateA + `"}`},
		"a field":                 {p, `{"confirm":"a1","x":1}`},
		"a name of another shape": {"/workspaces/" + wsGateA + "/agents/A1/archive", `{"confirm":"A1"}`},
		"a long name":             {"/workspaces/" + wsGateA + "/agents/abcdefghijklmnopq/archive", `{"confirm":"abcdefghijklmnopq"}`},
		"no verb":                 {"/workspaces/" + wsGateA + "/agents/a1", `{"confirm":"a1"}`},
		"a sub-path":              {p + "/x", `{"confirm":"a1"}`},
		"an empty name":           {"/workspaces/" + wsGateA + "/agents//archive", `{"confirm":""}`},
		"a bad workspace":         {"/workspaces/ws_x/agents/a1/archive", `{"confirm":"a1"}`},
	} {
		rig := newWsGate(t, true)
		if w := serve(rig.g, wreq(c.path, c.body)); w.Code == 200 || rig.wsp.count() != 0 || rig.others() != 0 {
			t.Errorf("%s: %d, socket calls %d", name, w.Code, rig.wsp.count())
		}
	}
}
