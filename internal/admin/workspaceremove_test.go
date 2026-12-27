package admin

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type fakeRemover struct {
	ids      []string
	err      error
	deadline time.Duration
}

func (f *fakeRemover) Remove(ctx context.Context, id string) error {
	f.ids = append(f.ids, id)
	if d, ok := ctx.Deadline(); ok {
		f.deadline = time.Until(d)
	}
	return f.err
}

func removeServer(r WorkspaceRemover) (*Server, *bytes.Buffer) {
	var buf bytes.Buffer
	return &Server{Remover: r, Logger: slog.New(slog.NewTextHandler(&buf, nil))}, &buf
}

// WS-DELETE-2 (ADR-038 A14 slice 3): `cirak workspace delete` is the admin operation workspace_remove: a ticket, the workspace's ID and the same ID typed again.
func TestTheAdminSocketRemovesAWorkspaceOnATicketAndTheTypedID(t *testing.T) {
	r := &fakeRemover{}
	s, buf := removeServer(r)
	resp := s.Handle(context.Background(), Request{Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T-1", Confirm: wsOK}, "admin:uid=1005")
	if resp.Outcome != "removed" || resp.WorkspaceID != wsOK || resp.Error != nil {
		t.Fatalf("answer %+v", resp)
	}
	if len(r.ids) != 1 || r.ids[0] != wsOK {
		t.Fatalf("the manager was asked %v", r.ids)
	}
	if r.deadline <= 0 || r.deadline > WorkspaceRemoveTimeout {
		t.Errorf("the removal has no bound of its own: %v", r.deadline)
	}
	line := buf.String()
	for _, want := range []string{"event=workspace_remove", "outcome=removed", "workspace_id=" + wsOK, "ticket=T-1", `principal="admin:uid=1005"`, "owner=default"} { // owner: ADR-042 M0
		if !strings.Contains(line, want) {
			t.Errorf("the audit line lacks %q: %s", want, line)
		}
	}
	if ops := s.Handle(context.Background(), Request{Op: OpHello}, "p").Ops; !strings.Contains(strings.Join(ops, ","), OpWorkspaceRemove) {
		t.Errorf("hello does not list the operation: %v", ops)
	}
}

func TestTheAdminRemoveRefusesBeforeTheManagerIsAsked(t *testing.T) {
	for name, req := range map[string]Request{
		"no confirmation":             {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T"},
		"another confirmation":        {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"},
		"a confirmation with a space": {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: wsOK + " "},
		"no ticket":                   {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Confirm: wsOK},
		"a bad ticket":                {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "a b", Confirm: wsOK},
		"no workspace":                {Op: OpWorkspaceRemove, Ticket: "T"},
		"a bad workspace":             {Op: OpWorkspaceRemove, WorkspaceID: "ws_AAAA/../x", Ticket: "T", Confirm: "ws_AAAA/../x"},
		"a session as well":           {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: wsOK, SessionID: "opencode:ses_x"},
		"a request id":                {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: wsOK, RequestID: "abcdefghijklmnop"},
		"a release flag":              {Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: wsOK, AllowMissingUserMessage: true},
	} {
		r := &fakeRemover{}
		s, buf := removeServer(r)
		resp := s.Handle(context.Background(), req, "admin:uid=1005")
		if resp.Outcome != "refused" || resp.Error == nil || resp.Error.Code != "INVALID_INPUT" || len(r.ids) != 0 {
			t.Errorf("%s: %+v, the manager was asked %v", name, resp, r.ids)
		}
		if !strings.Contains(buf.String(), "outcome=refused") || strings.Contains(buf.String(), "outcome=removed") {
			t.Errorf("%s: audit %s", name, buf.String())
		}
	}
	s, _ := removeServer(nil)
	if resp := s.Handle(context.Background(), Request{Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: wsOK}, "p"); resp.Outcome != "refused" || resp.Error == nil {
		t.Errorf("a server with no remover: %+v", resp)
	}
}

func TestAnOperationThatIsNotARemovalRefusesAConfirmation(t *testing.T) {
	for name, req := range map[string]Request{
		"hello":         {Op: OpHello, Confirm: wsOK},
		"release_guard": {Op: OpReleaseGuard, Confirm: wsOK, Ticket: "T", SessionID: "opencode:ses_x", ExecutionID: strings.Repeat("a", 32)},
		"cache clear":   {Op: OpWorkspaceCacheClear, Confirm: wsOK, WorkspaceID: wsOK, Ticket: "T"},
	} {
		c := &fakeClearer{}
		s, _ := clearServer(c)
		resp := s.Handle(context.Background(), req, "p")
		if resp.Outcome == "ok" || resp.Outcome == "cleared" || len(c.ids) != 0 {
			t.Errorf("%s: %+v", name, resp)
		}
	}
}

func TestARemovalRefusalIsTheClosedCodeAndReasonAndNothingElse(t *testing.T) {
	for _, c := range []struct {
		err        error
		code, word string
	}{
		{&ClearRefusal{Code: "CONFLICT", Reason: "workspace_busy"}, "CONFLICT", "workspace_busy"},
		{&ClearRefusal{Code: "CONFLICT", Reason: "workspace_has_stashes"}, "CONFLICT", "workspace_has_stashes"},
		{&ClearRefusal{Code: "CONFLICT", Reason: "/home/x/secret path"}, "INTERNAL", "workspace_unavailable"},
		{errors.New("docker said /var/run/docker.sock denied"), "INTERNAL", "workspace_unavailable"},
	} {
		s, buf := removeServer(&fakeRemover{err: c.err})
		resp := s.Handle(context.Background(), Request{Op: OpWorkspaceRemove, WorkspaceID: wsOK, Ticket: "T", Confirm: wsOK}, "p")
		if resp.Outcome != "refused" || resp.Error == nil || resp.Error.Code != c.code || resp.Error.Message != c.word {
			t.Errorf("%v: %+v", c.err, resp)
		}
		if strings.Contains(buf.String(), "secret") || strings.Contains(buf.String(), "docker.sock") {
			t.Errorf("a path or daemon text is in the audit line: %s", buf.String())
		}
	}
}
