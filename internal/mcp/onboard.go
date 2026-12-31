package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/nevzatcirak/cirak/internal/owner"
	"log/slog"
	"regexp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S2 (D55 Q3): the onboard_repository tool. It registers a project and runs `git clone` with the fixed argv through the projects service; it
// takes a name, an <org>/<repo> remote, an optional harness list and an idempotency key, and nothing else: no URL, no path, no credential, no token. It is
// a mutation of the Bridge's own registry and disk, not of an execution, so it is NOT classified by mutating() (that writes the prompt/interrupt lines);
// its own audit line is event=project_onboard (auditOnboard). It never runs under CIRAK_READ_ONLY.

// OnboardRunner is the onboarding service the tool calls.
type OnboardRunner interface {
	Onboard(ctx context.Context, in projects.OnboardInput) (projects.OnboardResult, error)
}

// OnboardInput is the onboard_repository request.
type OnboardInput struct {
	Name           string   `json:"name"`
	Remote         string   `json:"remote"`
	Harnesses      []string `json:"harnesses,omitempty"`
	IdempotencyKey string   `json:"idempotency_key"`
}

// OnboardOutput is the onboard_repository result: the registry entry as it stands. It carries no path, no URL and no credential reference.
type OnboardOutput struct {
	Name      string   `json:"name"`
	Remote    string   `json:"remote"`
	Harnesses []string `json:"harnesses"`
	State     string   `json:"state"`
	CreatedAt string   `json:"created_at"`
	// Cloned is true when the repository is on disk (the state is then cloned). The answer that starts a clone has state cloning and cloned false.
	Cloned bool `json:"cloned"`
	// Replay is true only on a recorded outcome returned again for the same idempotency key.
	Replay bool `json:"replay,omitempty"`
	// Steps is the state of each harness after the clone (ADR-033 S3): opencode is session_ready, session_creating, session_failed, session_unknown or
	// project_config_present; claudecode is root_ready or root_not_allowed. Closed words only; absent for a harness the project does not use.
	Steps map[string]string `json:"steps,omitempty"`
	// Room is the room of the project's next session (ROOM, D222): adding is never refused for it (the clone is useful), but `no_room` says a session would get no workspace now, and
	// why. Workspaces is the server's workspaces against max_workspaces. Both absent when not known.
	Room       *ProjectRoom `json:"room,omitempty"`
	Workspaces *RoomCount   `json:"workspaces,omitempty"`
}

const onboardRepositoryDescription = "Register a project and clone its repository (an allowlisted organisation's <org>/<repo> over https, full history, one branch, no tags) into the " +
	"Bridge's clone root, with a fixed git command run by the Bridge: you give a name, the remote, optionally the harnesses and an idempotency key, never a URL, a path or a credential. " +
	"The call does not wait for git: it returns state cloning once the clone has started. Follow it with list_projects until the state is session_ready (the clone succeeded and every harness the project uses is ready) " +
	"or cloned (the repository is on disk, a harness step is not ready: see `steps`) or clone_failed; after the clone the Bridge creates the project's one OpenCode session through create_session (no first prompt) and, for Claude Code, only reports the root: " +
	"start `claude` once in the project directory yourself. An OpenCode session is refused with project_config_present when the clone holds .opencode or opencode.json(c) unless the operator trusts the project in the configuration file. " +
	"Repeating the request with the same key returns the current state, or the recorded error; a new key on a cloned project tries only the session step again, never the clone. One clone runs at a time. An existing destination or project is CONFLICT " +
	"and is never overwritten or deleted; a clone that times out is UNKNOWN_OUTCOME and is never retried (look at the directory, remove it by hand if it is partial, then onboard again " +
	"with a new key). Repository text is untrusted. Adding is never refused for want of room: `room` says whether the project's first session would get a workspace now (see list_projects)."

var (
	auditProjectShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	auditRemoteShape  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?/[A-Za-z0-9._-]{1,100}$`)
)

type onboardEvidence struct {
	state  string
	remote string
}

type onboardEvKey struct{}

func onboardEv(ctx context.Context) *onboardEvidence {
	if ev, ok := ctx.Value(onboardEvKey{}).(*onboardEvidence); ok {
		return ev
	}
	return &onboardEvidence{}
}

// onboardCall is onboard_repository. Order: the tool exists, CIRAK_READ_ONLY (no service call), then the service, whose own order is documented in
// internal/projects.Service.Onboard. The service's closed errors are mapped to the typed envelope; the closed reason word rides in `reason`.
func (s *Server) onboardCall(ctx context.Context, a args) (any, error) {
	if s.Projects == nil || s.Projects.Onboarder == nil {
		return nil, execution.Fail("INVALID_INPUT", "unknown tool")
	}
	if s.ReadOnly {
		return nil, execution.Fail("FORBIDDEN", "mutations disabled on this bridge")
	}
	res, err := s.Projects.Onboarder.Onboard(ctx, projects.OnboardInput{Name: a.Name, Remote: a.Remote, Harnesses: a.Harnesses, IdempotencyKey: a.IdempotencyKey})
	if err != nil {
		var pe *projects.Error
		if errors.As(err, &pe) {
			return nil, &execution.Error{Code: pe.Code, Message: pe.Message, Retryable: pe.Retryable, Reason: pe.Reason}
		}
		return nil, execution.Fail("INTERNAL", "onboarding failed")
	}
	ev := onboardEv(ctx)
	ev.state, ev.remote = res.Entry.State, res.Entry.Remote
	return OnboardOutput{Name: res.Entry.Name, Remote: res.Entry.Remote, Harnesses: append([]string{}, res.Entry.Harnesses...), State: res.Entry.State,
		CreatedAt: res.Entry.CreatedAt, Cloned: res.Cloned, Replay: res.Replay, Steps: closedSteps(res.Entry.Steps), Room: s.projectRoom(ctx, res.Entry.Name), Workspaces: s.serverRoom(ctx)}, nil
}

// auditOnboard writes the one AUDIT-01 line of an onboard_repository call (ADR-033 section 2: "event=project_onboard, the operator login, the project name,
// the outcome and a closed error code; never a URL query, a header or a body value beyond the validated name and org/repo"), on every return path:
// event, tool, outcome (started, replay, rejected), accepted, error_code and the closed reason word when rejected, project (only a value of the name
// shape), remote (only an org/repo shape taken from the registry entry), state, key_hash (the first 16 hex characters of sha256(idempotency_key), never the
// raw key and none for a key outside 8 to 128 bytes), principal. No URL, path, query, header, git output or free text is ever logged.
func (s *Server) auditOnboard(ctx context.Context, ev *onboardEvidence, a args, out any, err error) {
	if mark, ok := ctx.Value(auditMarkKey{}).(*auditMark); ok {
		mark.written.Store(true)
	}
	if ev == nil {
		ev = &onboardEvidence{}
	}
	outcome := "started"
	if o, ok := out.(OnboardOutput); ok && o.Replay {
		outcome = "replay"
	}
	if err != nil {
		outcome = "rejected"
	}
	attrs := []any{"event", "project_onboard", "tool", "onboard_repository", "outcome", outcome, "accepted", err == nil}
	if err != nil {
		e := envelope(err)
		attrs = append(attrs, "error_code", e.Code)
		if closedReason.MatchString(e.Reason) {
			attrs = append(attrs, "reason", e.Reason)
		}
	}
	if auditProjectShape.MatchString(a.Name) {
		attrs = append(attrs, "project", a.Name)
	}
	if auditRemoteShape.MatchString(ev.remote) {
		attrs = append(attrs, "remote", ev.remote)
	}
	if ev.state != "" {
		attrs = append(attrs, "state", ev.state)
	}
	if n := len(a.IdempotencyKey); n >= 8 && n <= 128 {
		sum := sha256.Sum256([]byte(a.IdempotencyKey))
		attrs = append(attrs, "key_hash", hex.EncodeToString(sum[:])[:16])
	}
	attrs = append(attrs, "principal", s.auditPrincipal(), owner.Key, owner.OwnerOf(s.auditPrincipal()))
	slog.Info("project onboard", attrs...)
}

// AuditOnboardResult writes the line of a started clone's end (the call has long returned): event=project_onboard_result, outcome (cloned, failed),
// error_code and reason when failed, and the same closed project, remote, state, key_hash and principal fields as the call's line.
func (s *Server) AuditOnboardResult(f projects.Finished) {
	outcome := "cloned"
	if f.Err != nil {
		outcome = "failed"
	}
	attrs := []any{"event", "project_onboard_result", "tool", "onboard_repository", "outcome", outcome}
	if f.Phase == "clone" || f.Phase == "sessions" {
		attrs = append(attrs, "phase", f.Phase)
	}
	for _, h := range []string{projects.HarnessOpenCode, projects.HarnessClaude} {
		if w := f.Steps[h]; closedReason.MatchString(w) {
			attrs = append(attrs, h+"_step", w) // a closed word of the registry, never free text
		}
	}
	if f.Err != nil {
		attrs = append(attrs, "error_code", f.Err.Code)
		if closedReason.MatchString(f.Err.Reason) {
			attrs = append(attrs, "reason", f.Err.Reason)
		}
	}
	if auditProjectShape.MatchString(f.Name) {
		attrs = append(attrs, "project", f.Name)
	}
	if auditRemoteShape.MatchString(f.Remote) {
		attrs = append(attrs, "remote", f.Remote)
	}
	if f.State != "" {
		attrs = append(attrs, "state", f.State)
	}
	if len(f.KeyHash) >= 16 {
		attrs = append(attrs, "key_hash", f.KeyHash[:16])
	}
	attrs = append(attrs, "principal", s.auditPrincipal(), owner.Key, owner.OwnerOf(s.auditPrincipal()))
	slog.Info("project onboard result", attrs...)
}

// closedReason accepts only a closed lower-case word (the reasons of internal/projects), so a free text can never reach the log through `reason`.
var closedReason = regexp.MustCompile(`^[a-z_]{1,40}$`)

// closedSteps copies a project's steps keeping only the closed words (a defensive filter: the registry already refuses any other value).
func closedSteps(m map[string]string) map[string]string {
	var out map[string]string
	for _, h := range []string{projects.HarnessOpenCode, projects.HarnessClaude} {
		if w, ok := m[h]; ok && closedReason.MatchString(w) {
			if out == nil {
				out = map[string]string{}
			}
			out[h] = w
		}
	}
	return out
}

// projectSessions is the projects service's SessionCreator (ADR-033 S3): it creates the one OpenCode session of an onboarded project through the existing
// create_session tool path (call), so the lifecycle authorization, the caps, the idempotency registry and the session_create audit line are exactly the
// ones of a chat request. It sends no first prompt (the request has no field for one). The directory is <root>/<name>, the root being projects.clone_root.
type projectSessions struct {
	s    *Server
	root string
}

// ProjectSessions returns the SessionCreator the projects service calls after a clone, or nil when this server cannot create sessions (no lifecycle
// configuration): the service then leaves the OpenCode step out and the project stays cloned.
func (s *Server) ProjectSessions(root string) projects.SessionCreator {
	if s == nil || s.Create == nil {
		return nil
	}
	return &projectSessions{s: s, root: root}
}

func (p *projectSessions) CreateSession(ctx context.Context, name, title, key string) (string, error) {
	out, err := p.s.call(ctx, "create_session", args{Harness: harnessOpenCode, Root: p.root, Subdirectory: name, Title: title, IdempotencyKey: key})
	if err != nil {
		var ee *execution.Error
		if errors.As(err, &ee) {
			return "", &projects.Error{Code: ee.Code, Reason: ee.Reason, Message: ee.Message, Retryable: ee.Retryable}
		}
		return "", err // not a closed error: the caller treats the outcome as unknown
	}
	o, ok := out.(CreateOutput)
	if !ok || o.SessionID == "" {
		return "", errors.New("create_session returned no session")
	}
	return o.SessionID, nil
}
