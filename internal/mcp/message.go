package mcp

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/waitmsg"
)

// MSG-1 (task #2423, ADR-043 sections 3(b), 4 and 6; D173, D174): two tools for Chat, `send_message` (leave a message for an agent that is working: it waits, one per session, and goes
// out as an ordinary prompt when the execution it waits behind ended completed or failed) and `resolve_message` (send a HELD message now, or take a waiting or held one back), and the
// `waiting_message` field of get_session. The console has no part in it (D174): no tool here is reachable from the dashboard. The text is the person's own: it is in the Bridge's record
// only while the message waits or is held, and the audit line never has it.

// ClaudeActive is the optional seam that says which execution holds a Claude session's guard now.
type ClaudeActive interface{ ActiveExecution(session string) string }

// WaitingMessage is the record's view of a session's waiting or held message: never its text.
type WaitingMessage struct {
	MessageID string `json:"message_id"`
	From      string `json:"from"`
	Since     string `json:"since"`
	State     string `json:"state"`
	// HeldWhy is why a held message is held: interrupted (the execution it waited behind was stopped) or unresolved (its end is not known, after a restart or an unresolved run).
	HeldWhy       string `json:"held_why,omitempty"`
	WaitingBehind string `json:"waiting_behind,omitempty"`
	Bytes         int    `json:"bytes"`
	ExpiresAt     string `json:"expires_at"`
}

// MessageInput is the whole input of send_message: when is "after" (the only way in this version).
type MessageInput struct {
	SessionID      string `json:"session_id"`
	Prompt         string `json:"prompt"`
	IdempotencyKey string `json:"idempotency_key"`
	When           string `json:"when,omitempty" jsonschema:"after (the default and the only way): the message waits and goes out as an ordinary prompt when the running execution finishes or fails"`
}

// ResolveInput is the whole input of resolve_message.
type ResolveInput struct {
	SessionID string `json:"session_id"`
	MessageID string `json:"message_id"`
	Action    string `json:"action" jsonschema:"send_now (only for a held message) or take_back (a waiting or held message)"`
}

// MessageOutput says where a message is. ExecutionID is set once it was sent as a prompt.
type MessageOutput struct {
	MessageID     string `json:"message_id"`
	State         string `json:"state"`
	WaitingBehind string `json:"waiting_behind,omitempty"`
	ExecutionID   string `json:"execution_id,omitempty"`
	From          string `json:"from,omitempty"`
	Since         string `json:"since,omitempty"`
	ExpiresAt     string `json:"expires_at,omitempty"`
	Bytes         int    `json:"bytes,omitempty"`
	Replay        bool   `json:"replay,omitempty"`
	// Note says in a sentence what the state means for the agent (ADR-043 section 3(b)).
	Note string `json:"note"`
}

var messageIDPattern = regexp.MustCompile(`^msg_[0-9a-f]{16}$`)

// msgHost is the waitmsg engine's view of the Bridge: the same admission, routing and idempotency as send_prompt, because it IS send_prompt (s.call) with the author's name.
type msgHost struct{ s *Server }

func (h msgHost) Active(_ context.Context, session string) (string, error) {
	if cid, ok := h.s.claudeID(session); ok {
		if a, ok := h.s.Claude.(ClaudeActive); ok {
			return a.ActiveExecution(cid), nil
		}
		return "", errors.New("the Claude harness cannot say which execution is running")
	}
	id, e := native(session)
	if e != nil {
		return "", e
	}
	if h.s.Runs == nil {
		return "", errors.New("no executions")
	}
	return h.s.Runs.ActiveExecution(id), nil
}

func (h msgHost) State(ctx context.Context, exec string) (string, bool, bool) {
	var x execution.Execution
	var err error
	switch {
	case h.s.Claude != nil && h.s.Claude.Owns(exec):
		x, err = h.s.Claude.Get(exec)
	case h.s.Runs != nil:
		x, err = h.s.Runs.Get(ctx, exec)
	default:
		return "", false, false
	}
	if err != nil {
		return "", false, false
	}
	return x.State, x.Unresolved != nil, true
}

func (h msgHost) Send(ctx context.Context, session, text, key, _ string) (string, string, error) {
	out, err := h.s.call(ctx, "send_prompt", args{SessionID: session, Prompt: text, IdempotencyKey: key})
	if err != nil {
		return "", envelope(err).Code, err
	}
	if x, ok := out.(execution.Execution); ok {
		return x.ID, "", nil
	}
	return "", "INTERNAL", errors.New("send_prompt answered something that is not an execution")
}

// NewMessages makes the engine of this Server's waiting messages over the registry directory. The caller starts its Run.
func (s *Server) NewMessages(dir string, ttl time.Duration) *waitmsg.Engine {
	e := waitmsg.New(waitmsg.Config{Dir: dir, Host: msgHost{s}, TTL: ttl, Audit: auditMessageEvent})
	s.Messages = e
	return e
}

// auditMessageEvent writes the workspace_message line of the AUDIT-01 family for what happened to a message: the ids, the sizes and the hash prefix, never the text.
func auditMessageEvent(ev waitmsg.Event) {
	slog.Info("workspace_message", "event", "workspace_message", "outcome", ev.Outcome, "step", ev.Name, "session_id", ev.Session, "project", waitmsg.Bucket(ev.Project), "message_id", ev.MessageID,
		"from", ev.From, "way", ev.Way, "prompt_bytes", ev.Bytes, "sha8", ev.SHA8, "execution_id", ev.ExecutionID)
}

// messageProject authorizes the session as send_prompt would and says which project's file holds its message.
func (s *Server) messageProject(ctx context.Context, id string) (string, error) {
	if cid, ok := s.claudeID(id); ok {
		sess, e := s.claudeSession(ctx, cid)
		if e != nil {
			return "", e
		}
		if p := s.claudePlace(ctx, sess.Root); p != nil {
			return p.Name, nil
		}
		return "other", nil
	}
	nid, e := native(id)
	if e != nil {
		return "", e
	}
	if _, _, e := s.authorized(ctx, nid); e != nil {
		return "", e
	}
	return "other", nil
}

func (s *Server) messageCall(ctx context.Context, name string, a args) (any, error) {
	markWritten(ctx) // the record's own line is written below, so the middleware writes none
	project, err := s.messageProject(ctx, a.SessionID)
	if err != nil {
		s.auditMessageRefusal(ctx, name, a, err)
		return nil, err
	}
	from := s.auditPrincipal()
	var res waitmsg.Result
	switch name {
	case "send_message":
		res, err = s.Messages.Submit(ctx, waitmsg.Request{Project: project, Session: a.SessionID, From: from, Text: a.Prompt, Key: a.IdempotencyKey, Owner: personOf(s.principalFor(ctx))})
	default:
		res, err = s.Messages.Resolve(ctx, project, a.SessionID, a.MessageID, a.Action, from)
	}
	if err != nil {
		var we *waitmsg.Error
		if errors.As(err, &we) {
			err = execution.Fail(we.Code, we.Message)
		}
		s.auditMessageRefusal(ctx, name, a, err)
		return nil, err
	}
	return messageOutput(res), nil
}

func (s *Server) auditMessageRefusal(ctx context.Context, name string, a args, err error) {
	slog.Info("workspace_message", "event", "workspace_message", "tool", name, "outcome", "refused", "error_code", envelope(err).Code, "session_id", a.SessionID, "message_id", a.MessageID,
		"from", s.auditPrincipal(), "prompt_bytes", len(a.Prompt), "key_tag", idemTag(a.IdempotencyKey))
}

func messageOutput(r waitmsg.Result) MessageOutput {
	o := MessageOutput{MessageID: r.MessageID, State: r.State, WaitingBehind: r.Behind, ExecutionID: r.ExecutionID, From: r.From, Bytes: r.Bytes, Replay: r.Replay}
	if !r.Since.IsZero() {
		o.Since = r.Since.UTC().Format(time.RFC3339)
	}
	if !r.Expires.IsZero() {
		o.ExpiresAt = r.Expires.UTC().Format(time.RFC3339)
	}
	switch r.State {
	case waitmsg.StateWaiting:
		o.Note = "The agent has not been told yet: it is still working on " + r.Behind + "; it will be told when that execution finishes or fails."
	case waitmsg.StateHeld:
		o.Note = "The agent has not been told as far as the Bridge knows: the execution it waited behind did not finish or fail. If the Bridge restarted meanwhile it may already have been sent: read the session's history first. Then send it now with resolve_message (send_now), or take it back."
	case "sent":
		o.Note = "Sent as execution " + r.ExecutionID + "; whether the agent acted on it is in that execution's result."
	case "taken_back":
		o.Note = "Taken back: the agent was never told."
	default:
		o.Note = "This message ended: " + r.State + "."
	}
	return o
}

// waitingMessageOf is the get_session field of a session, or nil.
func (s *Server) waitingMessageOf(ctx context.Context, id string) *WaitingMessage {
	if s.Messages == nil {
		return nil
	}
	project := "other"
	if cid, ok := s.claudeID(id); ok {
		if sess, e := s.claudeSession(ctx, cid); e == nil {
			if p := s.claudePlace(ctx, sess.Root); p != nil {
				project = p.Name
			}
		}
	}
	v, ok := s.Messages.Waiting(project, id)
	if !ok {
		return nil
	}
	return &WaitingMessage{MessageID: v.MessageID, From: v.From, Since: v.Since.UTC().Format(time.RFC3339), State: v.State, HeldWhy: v.Why, WaitingBehind: v.Behind, Bytes: v.Bytes, ExpiresAt: v.Expires.UTC().Format(time.RFC3339)}
}

const sendMessageDescription = "Leave a message for an agent that is working (ADR-043, D173): it waits, one per session, and goes out as an ordinary prompt when the running execution finishes or fails (after an interrupt, or while an execution is unresolved, it is held until you send it or take it back). If the session is idle it is sent at once. The answer says where the message is and what that means for the agent; an agent is told only when state is sent."

const resolveMessageDescription = "Act on a message left with send_message: action send_now sends a HELD message as an ordinary prompt now; take_back drops a waiting or held message (the agent is never told). Any principal that may send prompts to the session may do either."
