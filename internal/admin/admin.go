// Package admin is the ADR-020 (b) operator-only administrative channel: a
// private Unix socket opened only by the writer, peer-checked with SO_PEERCRED.
// It is not an MCP tool, has no TCP or HTTP listener and is not reachable
// through the remote connector.
package admin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

const (
	// OpReleaseGuard releases one session guard. OpStatus is the read-only
	// in-flight count of ADR-029 S3: it changes nothing and needs no ticket.
	OpReleaseGuard = "release_guard"
	OpStatus       = "status"
	// OpOAuthPending lists the authorization requests the Bridge holds (ADR-039 S2, `cirak oauth pair`); OpOAuthPair issues the pairing code of one of them. Both are served only when the
	// Bridge runs an authorization server (auth.mode both or oauth); in bearer mode they are not in the hello list and are refused as unsupported.
	OpOAuthPending = "oauth_pending"
	OpOAuthPair    = "oauth_pair"
	// OpOAuthDrop ends one waiting authorization request at once (D143, `cirak oauth pair --drop`).
	OpOAuthDrop = "oauth_drop"
	// OpWorkspaceRemove removes one workspace (WS-DELETE-2, ADR-038 A14 slice 3, `cirak workspace delete`): export, archive, delete. It is the service user's own act on the admin socket
	// and takes the workspace, a ticket and the workspace's ID typed again as the confirmation.
	OpWorkspaceRemove = "workspace_remove"
	// OpHello is the versioned handshake of ADR-032 item 2: the request is exactly {"op":"hello"}, the answer names the protocol,
	// the version and the operations this server serves. It is read-only and writes no audit line.
	OpHello = "hello"
	// Protocol is the admin protocol version this server speaks. A server that refuses hello is protocol 0.
	Protocol = 1
	// ListenUnknown is the bound address reported before the listener is bound.
	ListenUnknown = "unknown"
	// MaxRequestBytes bounds one newline-delimited JSON request.
	MaxRequestBytes = 4096
	// MaxConns is the number of connections served at once. A connection over
	// the cap is refused at once with TOO_MANY_CONNECTIONS; nothing is queued.
	MaxConns        = 4
	maxResponseSize = 64 << 10
)

var (
	ticketPattern    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	executionPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// ValidTicket reports whether a ticket matches [A-Za-z0-9._-]{1,64}.
func ValidTicket(ticket string) bool { return ticketPattern.MatchString(ticket) }

// Request is one admin request. Unknown fields are refused, so no free-text
// reason can be sent.
type Request struct {
	Op                      string `json:"op"`
	SessionID               string `json:"session_id"`
	ExecutionID             string `json:"execution_id"`
	Ticket                  string `json:"ticket"`
	AllowMissingUserMessage bool   `json:"allow_missing_user_message,omitempty"`
	// RequestID names the pending authorization request of OpOAuthPair.
	RequestID string `json:"request_id,omitempty"`
	// Confirm is the workspace ID typed again by the person (OpWorkspaceRemove); every other operation refuses it.
	Confirm string `json:"confirm,omitempty"`
	// WorkspaceID names the workspace of OpWorkspaceCacheClear (WS-CLEAN-2); every other operation refuses it.
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// PendingRequest is one waiting authorization request as the operator sees it: what the consent page shows, never the challenge, the state or a token.
type PendingRequest struct {
	ID          string `json:"id"`
	ClientID    string `json:"client_id"`
	Redirect    string `json:"redirect"`
	Resource    string `json:"resource"`
	Fingerprint string `json:"fingerprint"`
	ExpiresAt   string `json:"expires_at"`
}

// OAuthPairer is the authorization side of the Bridge (ADR-039 S2). Pair returns the code once; nothing else ever has it.
type OAuthPairer interface {
	PendingRequests() []PendingRequest
	Pair(id string) (string, error)
	Drop(id string) error
}

// Status is the read-only answer of OpStatus (ADR-029 S3).
type Status struct {
	InFlight int `json:"in_flight"`
	// Unresolved lists, bounded, the executions that still count in InFlight although their child is gone (exited, process group
	// empty) and whose verdict is unknown (R4-INFLIGHT). Absent from an older server: the reader then knows only the count.
	Unresolved []execution.UnresolvedRun `json:"unresolved,omitempty"`
	// InFlightRuns lists, bounded, the runs that count in InFlight with their session, execution, start time and one closed word
	// (working or no_answer). Absent from an older server: the reader then knows only the count.
	InFlightRuns []execution.InFlightRun `json:"in_flight_runs,omitempty"`
	// Protocol, Version and Listen are added by protocol 1 (ADR-032 S2). An older server omits them, and an older client
	// ignores them (Call decodes without DisallowUnknownFields).
	Protocol int       `json:"protocol,omitempty"`
	Version  string    `json:"version,omitempty"`
	Listen   *Listener `json:"listen,omitempty"`
}

// Listener is the MCP listener the process actually bound (ADR-032 item 1): the address the kernel returned, never the
// configured spelling; Bound is ListenUnknown before the bind. No path, certificate or token is ever part of it.
type Listener struct {
	Bound     string `json:"bound"`
	TLS       bool   `json:"tls"`
	StartedAt string `json:"started_at,omitempty"`
}

// Hello is the answer of OpHello. Protocol 0 means the server refused hello (rc.2 to rc.6): it serves at most the legacy
// status and release_guard requests.
type Hello struct {
	Protocol int
	Version  string
	Ops      []string
}

// Report is what a client learns from Probe: the handshake and the status.
type Report struct {
	Protocol int
	Version  string
	Status   Status
}

// ops is the operation list of OpHello, in a fixed order.
var ops = []string{OpHello, OpStatus, OpReleaseGuard, OpWorkspaceCacheClear, OpWorkspaceRemove}

// Response is the JSON evidence returned to the operator.
type Response struct {
	Outcome     string                     `json:"outcome"`
	WorkspaceID string                     `json:"workspace_id,omitempty"`
	SessionID   string                     `json:"session_id,omitempty"`
	ExecutionID string                     `json:"execution_id,omitempty"`
	Status      *Status                    `json:"status,omitempty"`
	Evidence    *execution.ReleaseEvidence `json:"evidence,omitempty"`
	// ClaudeEvidence is the Claude harness release evidence (ADR-021 slice 4): there is no
	// native read in it.
	ClaudeEvidence *claudecode.ReleaseEvidence `json:"claude_evidence,omitempty"`
	Error          *execution.Error            `json:"error,omitempty"`
	// Protocol, Version and Ops answer OpHello only.
	Protocol int      `json:"protocol,omitempty"`
	Version  string   `json:"version,omitempty"`
	Ops      []string `json:"ops,omitempty"`
	// OAuthPending and PairingCode answer the two OAuth operations; the code is shown to the operator who asked and is never logged.
	OAuthPending []PendingRequest `json:"oauth_pending,omitempty"`
	PairingCode  string           `json:"pairing_code,omitempty"`
}

// Releaser is the execution manager's release operation.
type Releaser interface {
	ReleaseGuard(context.Context, string, string, execution.ReleaseOptions) (execution.ReleaseEvidence, error)
}

// StatusReporter is the read-only in-flight source of OpStatus. The execution
// manager implements it; a nil reporter refuses the operation.
type StatusReporter interface {
	InFlight() int
}

// UnresolvedReporter is the optional second source of OpStatus: the executions that count in flight with their child gone.
type UnresolvedReporter interface {
	UnresolvedExited() []execution.UnresolvedRun
}

// InFlightRunReporter is the optional second source of OpStatus: the bounded list of runs that count in flight.
type InFlightRunReporter interface {
	InFlightRuns() []execution.InFlightRun
}

// ClaudeReleaser is the Claude Code release (ADR-021 §3 last bullet, D14 Q8): the same admin
// operation with Claude-specific preconditions in place of native reads. It is nil until the
// Claude Executor is constructed in production, which it is not: then a claudecode: session is
// refused with a clear reason (default off).
type ClaudeReleaser interface {
	ReleaseGuard(context.Context, string, string, claudecode.ReleaseOptions) (claudecode.ReleaseEvidence, error)
}

// Server serves one request per connection.
type Server struct {
	Runs Releaser
	// Status answers OpStatus; nil refuses the read ("status is not available").
	Status StatusReporter
	// Claude releases claudecode: guards; nil refuses them ("not enabled").
	Claude ClaudeReleaser
	// Workspaces clears a stopped workspace's download cache (OpWorkspaceCacheClear, WS-CLEAN-2); nil refuses it.
	Workspaces WorkspaceCacheClearer
	// Remover removes a workspace (OpWorkspaceRemove, WS-DELETE-2); nil refuses it.
	Remover WorkspaceRemover
	// UID is the only peer UID accepted (the service user's effective UID).
	UID int
	// Settle overrides the release settle interval (0: the manager default).
	Settle time.Duration
	// Logger receives the AUDIT-01 guard_release lines (nil: slog.Default()).
	Logger *slog.Logger
	// ReadTimeout bounds reading the request (0: 5 s); HandleTimeout bounds
	// the whole connection (0: 60 s).
	ReadTimeout, HandleTimeout time.Duration
	// Version is the build version reported by hello and status (set before Serve).
	Version string
	// OAuth serves OpOAuthPending and OpOAuthPair; nil (bearer mode) leaves both unsupported.
	OAuth OAuthPairer

	mu     sync.Mutex
	listen *Listener // the bound MCP listener, set once it is bound (SetListen); nil reads as ListenUnknown
	conns  int
	ln     net.Listener
	wg     sync.WaitGroup
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
}

// Serve accepts connections on ln until Close; it returns nil after Close.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	s.ln = ln
	s.ctx, s.cancel = context.WithCancel(context.Background())
	ctx := s.ctx
	s.mu.Unlock()
	for {
		conn, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return err
		}
		if !s.admit() {
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.refuseOverCap(conn)
			}()
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer s.release()
			s.serveConn(ctx, conn)
		}()
	}
}

// admit takes a connection slot, or reports that all MaxConns are in use.
func (s *Server) admit() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns >= MaxConns {
		return false
	}
	s.conns++
	return true
}

// refuseOverCap answers a connection over the cap without reading from it and
// closes it. The peer UID is still recorded in the one audit line.
func (s *Server) refuseOverCap(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	principal := "admin:uid=unknown"
	if uid, err := peerUID(conn); err == nil {
		principal = "admin:uid=" + strconv.Itoa(uid)
	}
	e := &execution.Error{Code: "TOO_MANY_CONNECTIONS", Message: "too many admin connections; retry", Retryable: true}
	s.reply(conn, s.refuse(principal, Request{}, nil, e))
}

func (s *Server) release() {
	s.mu.Lock()
	s.conns--
	s.mu.Unlock()
}

// active reports the number of connections currently being served.
func (s *Server) active() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

// Close stops accepting, cancels in-flight requests and waits for them. The
// socket file is removed by the listener.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	ln, cancel := s.ln, s.cancel
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

func (s *Server) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func (s *Server) serveConn(base context.Context, conn net.Conn) {
	defer conn.Close()
	handle := orDefault(s.HandleTimeout, 60*time.Second)
	_ = conn.SetDeadline(time.Now().Add(handle))
	ctx, cancel := context.WithTimeout(base, handle)
	defer cancel()
	uid, err := peerUID(conn)
	principal := "admin:uid=unknown"
	if err == nil {
		principal = "admin:uid=" + strconv.Itoa(uid)
	}
	if err != nil || uid != s.UID {
		s.reply(conn, s.refuse(principal, Request{}, nil, execution.Fail("FORBIDDEN", "peer is not the service user")))
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(orDefault(s.ReadTimeout, 5*time.Second)))
	req, err := readRequest(conn)
	if errors.Is(err, errEmptyConnection) {
		return // FIX-2324 (review #2320 P3-1): a connection that sent nothing (a second start asking whether anybody answers) is no request: no answer, no audit line
	}
	if err != nil {
		s.reply(conn, s.refuse(principal, Request{}, nil, err))
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	if req.Op == OpWorkspaceCacheClear { // a clear has its own bound (the provider's cleaner), longer than a release's: the connection lives that long, and a little more to answer
		_ = conn.SetDeadline(time.Now().Add(WorkspaceClearTimeout + 15*time.Second))
		cctx, ccancel := context.WithTimeout(base, WorkspaceClearTimeout+10*time.Second)
		defer ccancel()
		ctx = cctx
	}
	if req.Op == OpWorkspaceRemove { // a removal exports a work tree: it has the longest bound
		_ = conn.SetDeadline(time.Now().Add(WorkspaceRemoveTimeout + 15*time.Second))
		cctx, ccancel := context.WithTimeout(base, WorkspaceRemoveTimeout+10*time.Second)
		defer ccancel()
		ctx = cctx
	}
	s.reply(conn, s.Handle(ctx, req, principal))
}

func (s *Server) reply(conn net.Conn, r Response) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(b, '\n'))
}

// errEmptyConnection is a connection closed before its first byte: not a request.
var errEmptyConnection = errors.New("empty connection")

// readRequest reads exactly one bounded JSON object terminated by a newline. A connection closed before its first byte is errEmptyConnection.
func readRequest(r io.Reader) (Request, error) {
	var req Request
	line, err := bufio.NewReaderSize(io.LimitReader(r, MaxRequestBytes+1), MaxRequestBytes+1).ReadBytes('\n')
	if len(line) == 0 && errors.Is(err, io.EOF) {
		return req, errEmptyConnection
	}
	if len(line) > MaxRequestBytes {
		return req, execution.Fail("INVALID_INPUT", "request too large")
	}
	if err != nil {
		return req, execution.Fail("INVALID_INPUT", "request must be one newline-terminated JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&req); err != nil {
		return Request{}, execution.Fail("INVALID_INPUT", "malformed request")
	}
	if dec.More() {
		return Request{}, execution.Fail("INVALID_INPUT", "malformed request")
	}
	return req, nil
}

// SetListen records the MCP listener the process bound; status reports it from then on. The address comes from the
// process's own listener, never from a request.
func (s *Server) SetListen(l Listener) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listen = &l
}

func (s *Server) listener() *Listener {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listen == nil {
		return &Listener{Bound: ListenUnknown}
	}
	l := *s.listen
	return &l
}

// Handle validates and executes one decoded request. A guard release writes
// exactly one audit line; the read-only hello and status operations write none.
func (s *Server) Handle(ctx context.Context, req Request, principal string) Response {
	if req.Op == OpHello {
		if req.SessionID != "" || req.ExecutionID != "" || req.Ticket != "" || req.AllowMissingUserMessage || req.RequestID != "" || req.WorkspaceID != "" || req.Confirm != "" {
			// the hello request is exactly {"op":"hello"} on the server side too (#986 A P3-6): refused and audited
			// like any malformed request
			return s.refuse(principal, req, nil, execution.Fail("INVALID_INPUT", "hello takes no fields"))
		}
		list := append([]string(nil), ops...)
		if s.OAuth != nil {
			list = append(list, OpOAuthPending, OpOAuthPair, OpOAuthDrop)
		}
		return Response{Outcome: "ok", Protocol: Protocol, Version: s.Version, Ops: list}
	}
	if (req.Op == OpOAuthPending || req.Op == OpOAuthPair || req.Op == OpOAuthDrop) && s.OAuth != nil {
		return s.handleOAuth(req, principal)
	}
	if req.Op == OpStatus {
		if s.Status == nil {
			return Response{Outcome: "refused", Error: &execution.Error{Code: "INVALID_INPUT", Message: "status is not available"}}
		}
		st := &Status{InFlight: s.Status.InFlight(), Protocol: Protocol, Version: s.Version, Listen: s.listener()}
		if u, ok := s.Status.(UnresolvedReporter); ok {
			st.Unresolved = u.UnresolvedExited()
		}
		if r, ok := s.Status.(InFlightRunReporter); ok {
			st.InFlightRuns = r.InFlightRuns()
			if len(st.InFlightRuns) > execution.MaxInFlightListed {
				st.InFlightRuns = st.InFlightRuns[:execution.MaxInFlightListed]
			}
		}
		return Response{Outcome: "ok", Status: st}
	}
	if req.Op == OpWorkspaceCacheClear {
		return s.handleWorkspaceClear(ctx, req, principal)
	}
	if req.Op == OpWorkspaceRemove {
		return s.handleWorkspaceRemove(ctx, req, principal)
	}
	if req.Op != OpReleaseGuard {
		return s.refuse(principal, req, nil, execution.Fail("INVALID_INPUT", "unsupported operation"))
	}
	if req.WorkspaceID != "" || req.RequestID != "" || req.Confirm != "" {
		return s.refuse(principal, req, nil, execution.Fail("INVALID_INPUT", "release_guard takes no workspace, no request id and no confirmation"))
	}
	if !ValidTicket(req.Ticket) {
		return s.refuse(principal, req, nil, execution.Fail("INVALID_INPUT", "ticket must match [A-Za-z0-9._-]{1,64}"))
	}
	if strings.HasPrefix(req.SessionID, claudecode.SessionPrefix) {
		return s.handleClaude(ctx, req, principal)
	}
	session, ok := nativeSession(req.SessionID)
	if !ok || !executionPattern.MatchString(req.ExecutionID) {
		return s.refuse(principal, req, nil, execution.Fail("INVALID_INPUT", "invalid session or execution ID"))
	}
	ev, err := s.Runs.ReleaseGuard(ctx, session, req.ExecutionID, execution.ReleaseOptions{AllowMissingUserMessage: req.AllowMissingUserMessage, Settle: s.Settle})
	if err != nil {
		return s.refuse(principal, req, &ev, err)
	}
	s.audit(principal, req, &ev, nil)
	return Response{Outcome: "released", SessionID: req.SessionID, ExecutionID: req.ExecutionID, Evidence: &ev}
}

var requestIDPattern = regexp.MustCompile(`^[a-z2-7]{16}$`)

// shortRequestID is the request id as the audit names it: its first six characters (the id is not a secret, and the logs still keep no whole one; review #2028 P3-2).
func shortRequestID(id string) string {
	if len(id) < 6 {
		return ""
	}
	return id[:6]
}

// handleOAuth is the operator's side of the consent (ADR-039 S2). Listing is read-only and writes no audit line; pairing and dropping write one each, with the short request id and never the code.
func (s *Server) handleOAuth(req Request, principal string) Response {
	if req.Op == OpOAuthPending {
		if req.SessionID != "" || req.ExecutionID != "" || req.Ticket != "" || req.AllowMissingUserMessage || req.RequestID != "" || req.WorkspaceID != "" || req.Confirm != "" {
			return Response{Outcome: "refused", Error: &execution.Error{Code: "INVALID_INPUT", Message: "oauth_pending takes no fields"}}
		}
		return Response{Outcome: "ok", OAuthPending: s.OAuth.PendingRequests()}
	}
	log := s.Logger
	if log == nil {
		log = slog.Default()
	}
	if req.SessionID != "" || req.ExecutionID != "" || req.Ticket != "" || req.AllowMissingUserMessage || req.WorkspaceID != "" || req.Confirm != "" || !requestIDPattern.MatchString(req.RequestID) {
		log.Info("oauth pairing", "event", "oauth_pair", "tool", "admin", "principal", principal, owner.Key, owner.OwnerOf(principal), "outcome", "refused", "error_code", "INVALID_INPUT")
		return Response{Outcome: "refused", Error: &execution.Error{Code: "INVALID_INPUT", Message: "oauth_pair takes one request_id"}}
	}
	if req.Op == OpOAuthDrop {
		if err := s.OAuth.Drop(req.RequestID); err != nil {
			log.Info("oauth drop", "event", "oauth_drop", "tool", "admin", "principal", principal, owner.Key, owner.OwnerOf(principal), "outcome", "refused", "request_id", shortRequestID(req.RequestID), "error_code", "NOT_FOUND")
			return Response{Outcome: "refused", Error: &execution.Error{Code: "NOT_FOUND", Message: "no such pending request (it may have expired)"}}
		}
		log.Info("oauth drop", "event", "oauth_drop", "tool", "admin", "principal", principal, owner.Key, owner.OwnerOf(principal), "outcome", "dropped", "request_id", shortRequestID(req.RequestID))
		return Response{Outcome: "dropped"}
	}
	code, err := s.OAuth.Pair(req.RequestID)
	if err != nil {
		log.Info("oauth pairing", "event", "oauth_pair", "tool", "admin", "principal", principal, owner.Key, owner.OwnerOf(principal), "outcome", "refused", "request_id", shortRequestID(req.RequestID), "error_code", "NOT_FOUND")
		return Response{Outcome: "refused", Error: &execution.Error{Code: "NOT_FOUND", Message: "no such pending request (it may have expired)"}}
	}
	log.Info("oauth pairing", "event", "oauth_pair", "tool", "admin", "principal", principal, owner.Key, owner.OwnerOf(principal), "outcome", "paired", "request_id", shortRequestID(req.RequestID))
	return Response{Outcome: "paired", PairingCode: code}
}

// claudeSession reports whether id is a canonical claudecode:<uuid> session ID.
func claudeSession(id string) bool {
	uuid, err := claudecode.ParseSessionID(id)
	return err == nil && id == claudecode.SessionPrefix+uuid
}

// handleClaude is the Claude harness release: validation, the nil-releaser refusal, one call,
// exactly one audit line.
func (s *Server) handleClaude(ctx context.Context, req Request, principal string) Response {
	switch {
	case !claudeSession(req.SessionID) || !executionPattern.MatchString(req.ExecutionID):
		return s.refuseClaude(principal, req, nil, execution.Fail("INVALID_INPUT", "invalid session or execution ID"))
	case req.AllowMissingUserMessage:
		return s.refuseClaude(principal, req, nil, execution.Fail("INVALID_INPUT", "allow_missing_user_message does not apply to a claudecode session"))
	case s.Claude == nil:
		return s.refuseClaude(principal, req, nil, execution.Fail("INVALID_INPUT", "claudecode sessions are not enabled: no Claude Code adapter is running"))
	}
	ev, err := s.Claude.ReleaseGuard(ctx, req.SessionID, req.ExecutionID, claudecode.ReleaseOptions{Settle: s.Settle})
	if err != nil {
		return s.refuseClaude(principal, req, &ev, err)
	}
	s.auditClaude(principal, req, &ev, nil)
	return Response{Outcome: "released", SessionID: req.SessionID, ExecutionID: req.ExecutionID, ClaudeEvidence: &ev}
}

func (s *Server) refuseClaude(principal string, req Request, ev *claudecode.ReleaseEvidence, err error) Response {
	e := typed(err)
	s.auditClaude(principal, req, ev, e)
	r := Response{Outcome: "refused", Error: e}
	if claudeSession(req.SessionID) {
		r.SessionID = req.SessionID
	}
	if executionPattern.MatchString(req.ExecutionID) {
		r.ExecutionID = req.ExecutionID
	}
	if ev != nil && ev.Harness != "" {
		r.ClaudeEvidence = ev
	}
	return r
}

// auditClaude writes the one AUDIT-01 guard_release line of a Claude release: validated values
// only, the harness, the child and group facts, no native-read keys, no free text.
func (s *Server) auditClaude(principal string, req Request, ev *claudecode.ReleaseEvidence, e *execution.Error) {
	outcome := "released"
	if e != nil {
		outcome = "refused"
	}
	attrs := []any{"event", "guard_release", "tool", "admin", "harness", "claudecode", "outcome", outcome, "accepted", e == nil}
	if e != nil {
		attrs = append(attrs, "error_code", e.Code)
	}
	if claudeSession(req.SessionID) {
		attrs = append(attrs, "session_id", req.SessionID)
	}
	if executionPattern.MatchString(req.ExecutionID) {
		attrs = append(attrs, "execution_id", req.ExecutionID)
	}
	if ev != nil && ev.Harness != "" {
		attrs = append(attrs, "child_exited", ev.ChildExited, "group_empty", ev.GroupEmpty, "rechecked", ev.Rechecked)
		if ev.Row != "" {
			attrs = append(attrs, "row", ev.Row)
		}
		if ev.ExitClass != "" {
			attrs = append(attrs, "exit_class", ev.ExitClass)
		}
		if ev.SettleMS > 0 {
			attrs = append(attrs, "settle_ms", ev.SettleMS)
		}
	}
	if ValidTicket(req.Ticket) {
		attrs = append(attrs, "ticket", req.Ticket)
	}
	attrs = append(attrs, "principal", principal, owner.Key, owner.OwnerOf(principal))
	s.logger().Info("guard release", attrs...)
}

func nativeSession(id string) (string, bool) {
	native, ok := strings.CutPrefix(id, "opencode:")
	return native, ok && opencode.ValidID(native, "ses")
}

func typed(err error) *execution.Error {
	var e *execution.Error
	if errors.As(err, &e) {
		return e
	}
	return &execution.Error{Code: "INTERNAL", Message: "internal error"}
}

func (s *Server) refuse(principal string, req Request, ev *execution.ReleaseEvidence, err error) Response {
	e := typed(err)
	s.audit(principal, req, ev, e)
	r := Response{Outcome: "refused", Error: e}
	if _, ok := nativeSession(req.SessionID); ok {
		r.SessionID = req.SessionID
	}
	if executionPattern.MatchString(req.ExecutionID) {
		r.ExecutionID = req.ExecutionID
	}
	if ev != nil && ev.NativeRead {
		r.Evidence = ev
	}
	return r
}

// audit writes one AUDIT-01 event=guard_release line. Only validated values are
// logged; there is no free text and no prompt content.
func (s *Server) audit(principal string, req Request, ev *execution.ReleaseEvidence, e *execution.Error) {
	outcome := "released"
	if e != nil {
		outcome = "refused"
	}
	attrs := []any{"event", "guard_release", "tool", "admin", "outcome", outcome, "accepted", e == nil}
	if e != nil {
		attrs = append(attrs, "error_code", e.Code)
	}
	if _, ok := nativeSession(req.SessionID); ok {
		attrs = append(attrs, "session_id", req.SessionID)
	}
	if executionPattern.MatchString(req.ExecutionID) {
		attrs = append(attrs, "execution_id", req.ExecutionID)
	}
	if ev != nil && ev.NativeRead {
		attrs = append(attrs, "native_state", ev.NativeState, "unfinished", ev.Unfinished, "permission_pending", ev.PermissionPending, "correlated_user", ev.CorrelatedUser)
	}
	if ev != nil && ev.SettleMS > 0 {
		attrs = append(attrs, "settle_ms", ev.SettleMS)
	}
	if req.AllowMissingUserMessage {
		attrs = append(attrs, "allow_missing_user_message", true)
	}
	if ValidTicket(req.Ticket) {
		attrs = append(attrs, "ticket", req.Ticket)
	}
	attrs = append(attrs, "principal", principal, owner.Key, owner.OwnerOf(principal))
	s.logger().Info("guard release", attrs...)
}

// Call sends one request to the admin socket and returns the decoded response.
func Call(ctx context.Context, socket string, req Request) (Response, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	return callLine(ctx, socket, b)
}

// helloRequest is the whole hello request: no other field, so that an older server's decoder sees only the op it refuses.
var helloRequest = []byte(`{"op":"hello"}`)

// CallHello sends the handshake. An INVALID_INPUT refusal is a legacy server (protocol 0, no error); a connection error or any
// other answer is an error (unknown). It is sent once and never retried: a legacy server writes one refused audit line per hello.
func CallHello(ctx context.Context, socket string) (Hello, error) {
	resp, err := callLine(ctx, socket, helloRequest)
	if err != nil {
		return Hello{}, err
	}
	switch {
	case resp.Outcome == "ok" && resp.Protocol >= 1:
		return Hello{Protocol: resp.Protocol, Version: resp.Version, Ops: resp.Ops}, nil
	case resp.Outcome == "refused" && resp.Error != nil && resp.Error.Code == "INVALID_INPUT":
		return Hello{Protocol: 0}, nil
	}
	return Hello{}, errors.New("admin hello: unexpected answer")
}

// Probe is the ADR-032 S2 client sequence: hello, then status only when the server lists it (protocol 1) or as the legacy
// request (protocol 0, byte-identical to what older clients send). A refused or absent status is an error, never a zero.
func Probe(ctx context.Context, socket string) (Report, error) {
	h, err := CallHello(ctx, socket)
	if err != nil {
		return Report{}, err
	}
	if h.Protocol >= 1 && !slices.Contains(h.Ops, OpStatus) {
		return Report{}, errors.New("admin status: the server does not list the status operation")
	}
	st, err := CallStatusDetail(ctx, socket)
	if err != nil {
		return Report{}, err
	}
	if h.Protocol == 0 {
		st.Listen = nil // a legacy server has no listener report; a field it sent anyway is not trusted
	}
	return Report{Protocol: h.Protocol, Version: h.Version, Status: st}, nil
}

func callLine(ctx context.Context, socket string, b []byte) (Response, error) {
	var resp Response
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return resp, fmt.Errorf("connect admin socket: %w", err)
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(90 * time.Second)
	}
	_ = conn.SetDeadline(deadline)
	// The server may refuse a peer before reading its request and close the
	// connection; the refusal is still readable after a failed write.
	_, writeErr := conn.Write(append(b, '\n'))
	line, err := bufio.NewReader(io.LimitReader(conn, maxResponseSize)).ReadBytes('\n')
	if err != nil {
		if writeErr != nil {
			return resp, fmt.Errorf("send admin request: %w", writeErr)
		}
		return resp, fmt.Errorf("read admin response: %w", err)
	}
	if err = json.Unmarshal(line, &resp); err != nil {
		return resp, fmt.Errorf("decode admin response: %w", err)
	}
	return resp, nil
}

// CallStatus reads the in-flight execution count through OpStatus. It is the
// read-only source of the ADR-029 S3 restart guard; an unreachable socket or a
// refusal is an unknown answer, never zero.
func CallStatus(ctx context.Context, socket string) (int, error) {
	st, err := CallStatusDetail(ctx, socket)
	return st.InFlight, err
}

// CallStatusDetail is CallStatus with the bounded list of unresolved executions whose child is gone.
func CallStatusDetail(ctx context.Context, socket string) (Status, error) {
	resp, err := Call(ctx, socket, Request{Op: OpStatus})
	if err != nil {
		return Status{}, err
	}
	if resp.Outcome != "ok" || resp.Status == nil {
		if resp.Error != nil {
			return Status{}, fmt.Errorf("admin status: %s: %s", resp.Error.Code, resp.Error.Message)
		}
		return Status{}, fmt.Errorf("admin status: no status in response")
	}
	return *resp.Status, nil
}
