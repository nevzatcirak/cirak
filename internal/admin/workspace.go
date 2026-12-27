package admin

import (
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/owner"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// WS-CLEAN-2 (ADR-038 A12 section 4): `cirak workspace cache clear <id>` on the host is the admin operation workspace_cache_clear. The admin socket is the service user's own
// (peer uid checked, 0600 in a 0700 directory), like release_guard: the operator runs the command as that user and names a ticket for the audit line. It asks the lifecycle
// manager's ClearCache, which holds the workspace's lock, writes the transition's attempt and outcome lines and asks the provider (a running workspace is refused, workspace_busy).

// OpWorkspaceCacheClear empties the download cache of one stopped workspace.
const OpWorkspaceCacheClear = "workspace_cache_clear"

// WorkspaceClearTimeout bounds one clear (the provider's cleaner included: a cleaner still running at the bound is stopped and removed, and the answer is workspace_storage).
const WorkspaceClearTimeout = 3 * time.Minute

var (
	workspaceIDPattern = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)
	closedReason       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// WorkspaceCacheClearer is the lifecycle manager's clear (wslife.Manager.ClearCache, through the Bridge's adapter: this package links no workspace code); nil refuses the operation.
// A refusal is a *ClearRefusal with its closed code and reason; any other error is workspace_unavailable.
type WorkspaceCacheClearer interface {
	ClearCache(ctx context.Context, id string) error
}

// ClearRefusal is a closed refusal of a clear: Code is an admin error code (CONFLICT, NOT_FOUND, INVALID_INPUT, UPSTREAM_FAILURE, INTERNAL) and Reason a closed word.
type ClearRefusal struct{ Code, Reason string }

func (r *ClearRefusal) Error() string { return r.Code + " " + r.Reason }

var clearCodes = map[string]bool{"CONFLICT": true, "NOT_FOUND": true, "INVALID_INPUT": true, "UPSTREAM_FAILURE": true, "INTERNAL": true}

func (s *Server) handleWorkspaceClear(ctx context.Context, req Request, principal string) Response {
	refuse := func(e *execution.Error) Response {
		s.auditClear(principal, req, "refused", e)
		r := Response{Outcome: "refused", Error: e}
		if workspaceIDPattern.MatchString(req.WorkspaceID) {
			r.WorkspaceID = req.WorkspaceID
		}
		return r
	}
	if req.SessionID != "" || req.ExecutionID != "" || req.AllowMissingUserMessage || req.RequestID != "" || req.Confirm != "" {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "workspace_cache_clear takes a workspace and a ticket only"})
	}
	if !ValidTicket(req.Ticket) {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "ticket must match [A-Za-z0-9._-]{1,64}"})
	}
	if !workspaceIDPattern.MatchString(req.WorkspaceID) {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "invalid workspace ID"})
	}
	if s.Workspaces == nil {
		return refuse(&execution.Error{Code: "INVALID_INPUT", Message: "workspaces are not available"})
	}
	ctx, cancel := context.WithTimeout(ctx, WorkspaceClearTimeout)
	defer cancel()
	if err := s.Workspaces.ClearCache(ctx, req.WorkspaceID); err != nil {
		return refuse(clearError(err))
	}
	s.auditClear(principal, req, "cleared", nil)
	return Response{Outcome: "cleared", WorkspaceID: req.WorkspaceID}
}

// clearError is the closed code and reason of a refusal: a ClearRefusal's own when both have their closed shapes, anything else INTERNAL workspace_unavailable. The message is the
// reason word, never a provider's or a daemon's text.
func clearError(err error) *execution.Error {
	var r *ClearRefusal
	if !errors.As(err, &r) || !clearCodes[r.Code] || !closedReason.MatchString(r.Reason) {
		return &execution.Error{Code: "INTERNAL", Message: "workspace_unavailable"}
	}
	return &execution.Error{Code: r.Code, Message: r.Reason}
}

// auditClear writes one AUDIT line event=workspace_cache_clear: the outcome, the closed reason of a refusal, the workspace and the ticket when they have their shapes, and the
// principal. No path, no daemon text.
func (s *Server) auditClear(principal string, req Request, outcome string, e *execution.Error) {
	attrs := []any{"event", "workspace_cache_clear", "tool", "admin", "outcome", outcome, "accepted", e == nil}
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
	s.logger().Info("workspace cache clear", attrs...)
}
