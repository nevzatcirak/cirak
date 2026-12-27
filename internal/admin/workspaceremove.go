package admin

import (
	"context"
	"github.com/nevzatcirak/cirak/internal/owner"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// WS-DELETE-2 (ADR-038 A14 slice 3): `cirak workspace delete <id>` on the host is the admin operation workspace_remove. The admin socket is the service user's own (peer uid checked, 0600
// in a 0700 directory): the operator runs the command as that user, names a ticket for the audit line, and **types the workspace's ID again** (Confirm), which the server checks too, so
// that no client of the socket removes a workspace by a request that did not carry it. It asks the lifecycle manager's Remove: stop under the evidence of a stop, export, stashes,
// archive of the sessions, dormant, delete. It is never reachable by Chat: no MCP tool names it.

// WorkspaceRemoveTimeout bounds one removal: the export is bounded by its own thirty minutes and the delete by the cleaner's ten.
const WorkspaceRemoveTimeout = 50 * time.Minute

// WorkspaceRemover is the lifecycle manager's removal (wslife.Manager.Remove, through the Bridge's adapter: this package links no workspace code); nil refuses the operation. A refusal
// is a *ClearRefusal with its closed code and reason; any other error is workspace_unavailable.
type WorkspaceRemover interface {
	Remove(ctx context.Context, id string) error
}

func (s *Server) handleWorkspaceRemove(ctx context.Context, req Request, principal string) Response {
	refuse := func(e *execution.Error) Response {
		s.auditRemove(principal, req, "refused", e)
		r := Response{Outcome: "refused", Error: e}
		if workspaceIDPattern.MatchString(req.WorkspaceID) {
			r.WorkspaceID = req.WorkspaceID
		}
		return r
	}
	if req.SessionID != "" || req.ExecutionID != "" || req.AllowMissingUserMessage || req.RequestID != "" {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "workspace_remove takes a workspace, a ticket and a confirmation only"})
	}
	if !ValidTicket(req.Ticket) {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "ticket must match [A-Za-z0-9._-]{1,64}"})
	}
	if !workspaceIDPattern.MatchString(req.WorkspaceID) {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "invalid workspace ID"})
	}
	if req.Confirm != req.WorkspaceID {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "the confirmation is not the workspace ID"})
	}
	if s.Remover == nil {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "workspaces are not available"})
	}
	ctx, cancel := context.WithTimeout(ctx, WorkspaceRemoveTimeout)
	defer cancel()
	if err := s.Remover.Remove(ctx, req.WorkspaceID); err != nil {
		return refuse(clearError(err))
	}
	s.auditRemove(principal, req, "removed", nil)
	return Response{Outcome: "removed", WorkspaceID: req.WorkspaceID}
}

// auditRemove writes one AUDIT line event=workspace_remove: the outcome, the closed reason of a refusal, the workspace and the ticket when they have their shapes, and the principal. The
// transitions of the removal (stop, export, dormant, delete) write their own lines; no path, no daemon text, no export content is here.
func (s *Server) auditRemove(principal string, req Request, outcome string, e *execution.Error) {
	attrs := []any{"event", "workspace_remove", "tool", "admin", "outcome", outcome, "accepted", e == nil}
	if e != nil {
		attrs = append(attrs, "error_code", e.Code)
		if closedReason.MatchString(e.Message) {
			attrs = append(attrs, "reason", e.Message)
		} else {
			attrs = append(attrs, "reason", "invalid_input")
		}
	}
	if workspaceIDPattern.MatchString(req.WorkspaceID) {
		attrs = append(attrs, "workspace_id", req.WorkspaceID)
	}
	if ValidTicket(req.Ticket) {
		attrs = append(attrs, "ticket", req.Ticket)
	}
	attrs = append(attrs, "principal", principal, owner.Key, owner.OwnerOf(principal))
	s.logger().Info("workspace remove", attrs...)
}
