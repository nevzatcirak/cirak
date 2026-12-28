package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): the socket's archive of one agent and the sessions it archives.

var (
	_ wslife.AgentArchiver = (*docker.Provider)(nil) // the Deleter installRemoval gives the manager is the archiver
	_ wslife.AgentSessions = workspaceSessions{}     // and its Sessions archive one agent's
)

// Only the agent's sessions: work/<agent> and below it, never a neighbour (work/<agent>x, work/), another workspace or a host root.
func TestTheSessionsOfOneAgentAreArchivedAndOnlyThose(t *testing.T) {
	id := workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	other := workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	w := wsSessState + "/" + string(id) + "/work"
	ss, st := sessionsRig([]claudecode.Session{
		{ID: sA, Root: w + "/a1"},
		{ID: sB, Root: w + "/a1/sub"},
		{ID: sC, Root: w + "/a10"},
		{ID: sD, Root: wsSessState + "/" + string(other) + "/work/a1"},
		{ID: "claudecode:55555555-5555-4555-8555-555555555555", Root: w},
	}, nil)
	n, err := ss.ArchiveAgent(context.Background(), id, "a1")
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	if len(st.archived) != 2 || !st.archived[sA] || !st.archived[sB] {
		t.Fatalf("archived %v", st.archived)
	}
	if _, err := ss.ArchiveAgent(context.Background(), id, "../a1"); err == nil {
		t.Error("a name of another shape archived something")
	}
	bad, _ := sessionsRig(nil, errors.New("listing"))
	if _, err := bad.ArchiveAgent(context.Background(), id, "a1"); err == nil {
		t.Error("an unreadable listing is no sessions")
	}
	left, _ := sessionsRigWith(nil, map[string]string{string(id): "budget"}, nil)
	if _, err := left.ArchiveAgent(context.Background(), id, "a1"); err == nil {
		t.Error("a listing that left the workspace out is no sessions")
	}
}

// POST /workspaces/{id}/agents/{agent}/archive with {"confirm":"<agent>"}: the manager's ArchiveAgent, on a context of its own with the removal's bound, the agent in the audit line.
func TestTheWorkspacesSocketArchivesOneAgentAfterItsNameIsTyped(t *testing.T) {
	const path = "/workspaces/" + wspA + "/agents/a1/archive"
	rig := newWspRig(t, "")
	ctx, cancelReq := context.WithCancel(context.Background())
	cancelReq()
	w := rig.post(path, `{"confirm":"a1"}`, func(r *http.Request) { *r = *r.WithContext(ctx) })
	if w.Code != 200 || w.Body.String() != `{}` {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if got := strings.Join(rig.actor.calls, ","); got != "archive_agent a1 "+wspA {
		t.Errorf("calls %s", got)
	}
	if rig.actor.errs[0] != nil {
		t.Error("the archive ran on a context a browser hanging up cancelled")
	}
	if d, ok := rig.actor.ctxs[0].Deadline(); !ok || time.Until(d) < 45*time.Minute {
		t.Errorf("the bound is %v, want the removal's", time.Until(d))
	}
	if want := (workspacesAudit{Operator: "nevzatcirak", Workspace: wspA, Template: "standard", Action: "archive_agent", Outcome: "accepted", Agent: "a1"}); len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWspRig(t, "")
	rig.actor.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentRunning}
	if w := rig.post(path, `{"confirm":"a1"}`); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"workspace_agent_running"`) {
		t.Errorf("a refusal: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct{ name, path, body string }{
		{"no confirmation", path, `{}`},
		{"the workspace's ID", path, wspConfirm},
		{"another agent", path, `{"confirm":"a2"}`},
		{"a field", path, `{"confirm":"a1","force":true}`},
		{"a name of another shape", "/workspaces/" + wspA + "/agents/A1/archive", `{"confirm":"A1"}`},
		{"a dotted name", "/workspaces/" + wspA + "/agents/../archive", `{"confirm":".."}`},
		{"a sub-path", path + "/x", `{"confirm":"a1"}`},
		{"no verb", "/workspaces/" + wspA + "/agents/a1", `{"confirm":"a1"}`},
		{"another verb", "/workspaces/" + wspA + "/agents/a1/remove", `{"confirm":"a1"}`},
	} {
		rig := newWspRig(t, "")
		if w := rig.post(tc.path, tc.body); w.Code == 200 || rig.actor.count() != 0 {
			t.Errorf("%s: %d, the manager asked %d times", tc.name, w.Code, rig.actor.count())
		}
	}
	rig = newWspRig(t, gateSameUser)
	if w := rig.post(path, `{"confirm":"a1"}`); w.Code != 403 || rig.actor.count() != 0 {
		t.Errorf("the same user: %d", w.Code)
	}
	rig = newWspRig(t, "")
	if w := rig.post(path, `{"confirm":"a1"}`, func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }); w.Code != 403 || rig.actor.count() != 0 {
		t.Errorf("no operator: %d", w.Code)
	}
}

// FIX-2270 (P3-1 of #2273): a removal that failed takes the label off the agent's sessions again, and off no other.
func TestTheSessionsOfOneAgentAreUnarchivedAndOnlyThose(t *testing.T) {
	id := workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	w := wsSessState + "/" + string(id) + "/work"
	ss, st := sessionsRig([]claudecode.Session{{ID: sA, Root: w + "/a1"}, {ID: sB, Root: w + "/a1/sub"}, {ID: sC, Root: w + "/a10"}}, nil)
	for _, s := range []string{sA, sB, sC} {
		st.archived[s] = true
	}
	if err := ss.UnarchiveAgent(context.Background(), id, "a1"); err != nil {
		t.Fatal(err)
	}
	if st.archived[sA] || st.archived[sB] || !st.archived[sC] {
		t.Fatalf("archived %v", st.archived)
	}
	if err := ss.UnarchiveAgent(context.Background(), id, "A1"); err == nil {
		t.Error("a name of another shape")
	}
	bad, _ := sessionsRig(nil, errors.New("listing"))
	if err := bad.UnarchiveAgent(context.Background(), id, "a1"); err == nil {
		t.Error("an unreadable listing")
	}
}
