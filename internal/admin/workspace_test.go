package admin

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const wsOK = "ws_abcdefghijklmnopqrstuvwxyz"

type fakeClearer struct {
	ids      []string
	err      error
	deadline time.Duration
}

func (f *fakeClearer) ClearCache(ctx context.Context, id string) error {
	f.ids = append(f.ids, id)
	if d, ok := ctx.Deadline(); ok {
		f.deadline = time.Until(d)
	}
	return f.err
}

func clearServer(c WorkspaceCacheClearer) (*Server, *bytes.Buffer) {
	var buf bytes.Buffer
	return &Server{Workspaces: c, Logger: slog.New(slog.NewTextHandler(&buf, nil))}, &buf
}

// WS-CLEAN-2 (ADR-038 A12 section 4): `cirak workspace cache clear` is the admin operation workspace_cache_clear. It needs a ticket and a workspace ID of the closed shape, asks the
// lifecycle manager's ClearCache (the workspace's lock, its attempt and outcome lines), and writes one AUDIT line of its own with the principal and the ticket. Nothing a provider or
// a daemon said is in the answer: only the closed code and reason of a workspace error.
func TestTheAdminSocketClearsAStoppedWorkspacesCacheWithATicket(t *testing.T) {
	c := &fakeClearer{}
	s, buf := clearServer(c)
	resp := s.Handle(context.Background(), Request{Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T-1"}, "admin:uid=1005")
	if resp.Outcome != "cleared" || resp.WorkspaceID != wsOK || resp.Error != nil {
		t.Fatalf("answer %+v", resp)
	}
	if len(c.ids) != 1 || c.ids[0] != wsOK {
		t.Fatalf("the manager was asked %v", c.ids)
	}
	if c.deadline <= 0 || c.deadline > WorkspaceClearTimeout {
		t.Errorf("the clear has no bound of its own: %v", c.deadline)
	}
	line := buf.String()
	for _, want := range []string{"event=workspace_cache_clear", "outcome=cleared", "workspace_id=" + wsOK, "ticket=T-1", `principal="admin:uid=1005"`, "owner=default"} { // owner: ADR-042 M0
		if !strings.Contains(line, want) {
			t.Errorf("the audit line lacks %q: %s", want, line)
		}
	}
	if ops := s.Handle(context.Background(), Request{Op: OpHello}, "p").Ops; !strings.Contains(strings.Join(ops, ","), OpWorkspaceCacheClear) {
		t.Errorf("hello does not list the operation: %v", ops)
	}
}

func TestTheAdminClearRefusesBeforeTheManagerIsAsked(t *testing.T) {
	for name, req := range map[string]Request{
		"no ticket":          {Op: OpWorkspaceCacheClear, WorkspaceID: wsOK},
		"a bad ticket":       {Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "a b"},
		"no workspace":       {Op: OpWorkspaceCacheClear, Ticket: "T"},
		"a bad workspace":    {Op: OpWorkspaceCacheClear, WorkspaceID: "ws_AAAA/../x", Ticket: "T"},
		"a session as well":  {Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T", SessionID: "opencode:ses_x"},
		"an execution":       {Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T", ExecutionID: strings.Repeat("a", 32)},
		"a release flag":     {Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T", AllowMissingUserMessage: true},
		"a release with one": {Op: OpReleaseGuard, WorkspaceID: wsOK, Ticket: "T", SessionID: "opencode:ses_x", ExecutionID: strings.Repeat("a", 32)},
	} {
		c := &fakeClearer{}
		s, buf := clearServer(c)
		resp := s.Handle(context.Background(), req, "admin:uid=1005")
		if resp.Outcome != "refused" || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" {
			t.Errorf("%s: %+v", name, resp)
		}
		if len(c.ids) != 0 {
			t.Errorf("%s: the manager was asked", name)
		}
		if buf.Len() == 0 {
			t.Errorf("%s: no audit line", name)
		}
	}
	s, _ := clearServer(nil)
	if resp := s.Handle(context.Background(), Request{Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T"}, "p"); resp.Outcome != "refused" || resp.Error == nil {
		t.Errorf("a Bridge without workspaces: %+v", resp)
	}
}

func TestTheAdminClearAnswersOnlyTheClosedWordOfARefusal(t *testing.T) {
	for _, tc := range []struct {
		err        error
		code, word string
	}{
		{&ClearRefusal{"CONFLICT", "workspace_busy"}, "CONFLICT", "workspace_busy"},
		{&ClearRefusal{"NOT_FOUND", "workspace_unknown"}, "NOT_FOUND", "workspace_unknown"},
		{&ClearRefusal{"UPSTREAM_FAILURE", "workspace_storage"}, "UPSTREAM_FAILURE", "workspace_storage"},
		{&ClearRefusal{"UPSTREAM_FAILURE", "DAEMONSECRET at /var/lib/docker"}, "INTERNAL", "workspace_unavailable"},
		{&ClearRefusal{"TEAPOT", "workspace_busy"}, "INTERNAL", "workspace_unavailable"},
		{context.DeadlineExceeded, "INTERNAL", "workspace_unavailable"},
	} {
		s, buf := clearServer(&fakeClearer{err: tc.err})
		resp := s.Handle(context.Background(), Request{Op: OpWorkspaceCacheClear, WorkspaceID: wsOK, Ticket: "T"}, "p")
		if resp.Outcome != "refused" || resp.Error == nil || resp.Error.Code != tc.code || resp.Error.Message != tc.word {
			t.Errorf("%v: %+v", tc.err, resp.Error)
		}
		if strings.Contains(buf.String(), "DAEMONSECRET") || strings.Contains(buf.String(), "/var/lib") {
			t.Errorf("a daemon's text in the audit line: %s", buf.String())
		}
		if !strings.Contains(buf.String(), "reason="+tc.word) {
			t.Errorf("the audit line lacks the closed reason %q: %s", tc.word, buf.String())
		}
	}
}
