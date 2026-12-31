package mcp

import (
	"context"
	"log/slog"
	"strings"

	"github.com/nevzatcirak/cirak/internal/cleanup"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/owner"
)

// CLEAN-UP-REQUEST (task #2780): request_cleanup makes a request and nothing else; get_cleanup_request reads its state. There is no tool that decides: the yes and the no are the console's
// (internal/console, behind the person's own gate), so no tool, prompt or agent can approve one.

// CleanupRunner is the service of requests. Request makes (or finds) one and View reads one afresh; Decide is not in it, on purpose.
type CleanupRunner interface {
	Request(ctx context.Context, caller, kind, target, reason, key string) (cleanup.Result, *cleanup.Error)
	View(ctx context.Context, id string) (cleanup.Result, *cleanup.Error)
}

// CleanupInput is the request_cleanup request. ID is the thing: a workspace id, a project name, or <workspace>/<agent>.
type CleanupInput struct {
	Kind           string `json:"kind" jsonschema:"agent, workspace or project"`
	ID             string `json:"id" jsonschema:"the workspace id, the project name, or <workspace>/<agent> for an agent"`
	Reason         string `json:"reason,omitempty" jsonschema:"why, as plain text of at most 200 bytes; the person reads it as text"`
	IdempotencyKey string `json:"idempotency_key"`
}

// CleanupGetInput is the get_cleanup_request request.
type CleanupGetInput struct {
	RequestID string `json:"request_id"`
}

// CleanupOutput is what both tools answer: the request, what would go, what stays, what stands against it now, and the console's page.
type CleanupOutput struct {
	RequestID string   `json:"request_id"`
	Kind      string   `json:"kind"`
	ID        string   `json:"id"`
	State     string   `json:"state"`
	Reason    string   `json:"reason,omitempty"`
	Goes      []string `json:"goes"`
	Stays     []string `json:"stays"`
	Against   []string `json:"against"`
	Page      string   `json:"page"`
	Expires   string   `json:"expires"`
	Word      string   `json:"word,omitempty"`
	Replayed  bool     `json:"replayed,omitempty"`
	// FactsUnavailable says what goes, stays and stands against could not be read just now: the empty lists then mean nothing (A's P3-6 of #2964).
	FactsUnavailable bool `json:"facts_unavailable,omitempty"`
}

const requestCleanupDescription = "Ask the person to clean up an agent, a workspace or a project, and nothing else: it removes nothing. The answer names the request, what would go, what stays, what stands against it now " +
	"(a run, stashes, commits that are nowhere else) and the console page (Home, Waiting for you) where the person says Remove or No. The request ends by itself after 24 hours, falls when the thing changes (a new run or commit), " +
	"is bounded per hour, and the same request twice is one. Only the person can approve it, in the console; read its state with get_cleanup_request."

const getCleanupDescription = "Read the state of one clean-up request (pending, done, declined, expired, changed, failed), with what would go, what stays and what stands against it, read afresh. Read-only."

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func cleanupOut(res cleanup.Result) CleanupOutput {
	r := res.Record
	against := nonNil(res.Facts.Against)
	if res.FactsUnavailable {
		against = []string{"the facts could not be read just now: nothing is known to stand against it, and nothing is known to be safe"}
	}
	return CleanupOutput{FactsUnavailable: res.FactsUnavailable, RequestID: r.ID, Kind: r.Kind, ID: r.Target, State: r.State, Reason: r.Reason, Goes: nonNil(res.Facts.Goes), Stays: nonNil(res.Facts.Stays),
		Against: against, Page: "/", Expires: r.Expires, Word: r.Word, Replayed: res.Replay}
}

func cleanupFail(e *cleanup.Error) error {
	code := e.Code
	retry := false
	switch e.Code {
	case cleanup.CodeLimit:
		code, retry = "FORBIDDEN", true
	case cleanup.CodeIdem:
		code = "CONFLICT"
	case cleanup.CodeConflict, cleanup.CodeInvalid, cleanup.CodeNotFound, cleanup.CodeInternal:
	default:
		code = "INTERNAL"
	}
	msg := "clean-up request refused"
	if e.Reason != "" {
		msg = e.Reason
	}
	return &execution.Error{Code: code, Message: msg, Retryable: retry, Reason: e.Reason}
}

func cleanupCaller(principal string) string {
	var b strings.Builder
	for _, r := range principal {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' || r == ':' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || !(out[0] >= 'a' && out[0] <= 'z' || out[0] >= 'A' && out[0] <= 'Z' || out[0] >= '0' && out[0] <= '9') {
		out = "chat" + out
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func (s *Server) cleanupCall(ctx context.Context, name string, a args) (any, error) {
	if s.Projects == nil || s.Projects.Cleanup == nil {
		return nil, execution.Fail("INVALID_INPUT", "unknown tool")
	}
	if s.Owners != nil { // a clean-up is the fixed owner's until the people slice opens it: a second person is refused, as for every tool that names no owned thing
		return nil, execution.Fail("FORBIDDEN", "clean-up requests are not open to more than one person yet")
	}
	if name == "get_cleanup_request" { // a read: the generic audit line of the call stays (A's P3-5 of #2964)
		res, e := s.Projects.Cleanup.View(ctx, a.RequestID)
		if e != nil {
			return nil, cleanupFail(e)
		}
		return cleanupOut(res), nil
	}
	markWritten(ctx)
	if s.ReadOnly {
		slog.Info("cleanup_request", "principal", s.auditPrincipal(), owner.Key, owner.OwnerOf(s.auditPrincipal()), "outcome", "refused:read_only")
		return nil, execution.Fail("FORBIDDEN", "mutations disabled on this bridge")
	}
	res, e := s.Projects.Cleanup.Request(ctx, cleanupCaller(s.auditPrincipal()), a.CleanupKind, a.CleanupID, a.Reason, a.IdempotencyKey)
	if e != nil {
		return nil, cleanupFail(e)
	}
	return cleanupOut(res), nil
}
