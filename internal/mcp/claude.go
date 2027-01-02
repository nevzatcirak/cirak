package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ClaudeHarness is what the MCP layer needs from the ADR-021 Claude Code adapter. A nil
// Server.Claude means the adapter is off (the default): a claudecode: session ID keeps its
// "not enabled" refusal and nothing below runs. The implementation is internal/claudewire.
type ClaudeHarness interface {
	Sessions() []claudecode.Session
	Session(id string) (claudecode.Session, bool)
	State(id string) string
	Version() string
	Send(ctx context.Context, session, prompt, key, principal, model string) (execution.Execution, bool, error)
	// Model is the configured single harness.claude.model (empty when the mode has no
	// configured model); the MCP layer uses it as the effective value when no allowlist is set.
	Model() string
	Owns(executionID string) bool
	Get(executionID string) (execution.Execution, error)
	Interrupt(executionID string) (execution.Execution, error)
	History(session string) (claudecode.ReadResult, error)
	// FindExecution says which of the sessions (canonical ids) holds an execution the memory does not (RUN-RECORD, FIX-2841): from the store's index, never a read of every session per question.
	FindExecution(exec string, sessions []string) claudecode.FoundExecution
}

// claudeID returns the canonical claudecode:<uuid> ID of raw when the adapter is enabled.
// A malformed or non-canonical ID is not a Claude ID: it falls through to the existing paths
// (and their refusals).
func (s *Server) claudeID(raw string) (string, bool) {
	if s.Claude == nil {
		return "", false
	}
	return claudeCanonical(raw)
}

func claudeCanonical(raw string) (string, bool) {
	uuid, err := claudecode.ParseSessionID(raw)
	if err != nil || raw != claudecode.SessionPrefix+uuid {
		return "", false
	}
	return raw, true
}

// ClaudeRootAdmitter is the optional seam of an adapter in the single-user mode (ADR-021 A1 slice S3): sessions are admitted
// by root, on every call, by the names-only resolution. AdmitByRoot refuses with an error matching
// claudecode.ErrNotAdmitted or fails closed with claudecode.ErrBudget; the returned session's Root is the one resolved
// project directory.
// RightsUnknown is the rights word of a workspace's session whose rights cannot be told (the workspace is stopped and its record or template cannot be read, FIX-2767): never "read" by default.
const RightsUnknown = "unknown"

// ClaudeRightsSource is an adapter that says which rights the workspace of a session directory has (WS-WRITE, D119): "read", "work", RightsUnknown, or "" for a directory that is no workspace's.
type ClaudeRightsSource interface {
	SessionRights(dir string) string
}

// ClaudeLimitsSource is an adapter that says the limits of a run for the rights of a session (RUN-LIMITS, #2773).
type ClaudeLimitsSource interface {
	RunLimits(rights string) (turns, minutes int)
}

// ClaudeDirLimitsSource is the optional seam of an adapter that knows the console's value of how long agents work (LIMITS-IN-CONSOLE, D228): it says the limits of the session of one directory,
// and whether they are the console's (the person's, set in Settings or on the project's page) rather than the operator's file. An adapter without it is asked RunLimits.
type ClaudeDirLimitsSource interface {
	RunLimitsOf(dir, rights string) (turns, minutes int, console bool)
}

// sessionLimits is what a run of a session with these rights may use; nil when the adapter does not say. dir is the session's directory, "" when there is none (the capabilities).
func (s *Server) sessionLimits(dir, rights string) *execution.RunLimits {
	l, _ := s.sessionLimitsFrom(dir, rights)
	return l
}

// sessionLimitsFrom is sessionLimits that also says the limits are the console's.
func (s *Server) sessionLimitsFrom(dir, rights string) (*execution.RunLimits, bool) {
	var t, m int
	console := false
	switch ls := s.Claude.(type) {
	case ClaudeDirLimitsSource:
		if dir != "" {
			t, m, console = ls.RunLimitsOf(dir, rights)
			break
		}
		if ls, ok := s.Claude.(ClaudeLimitsSource); ok {
			t, m = ls.RunLimits(rights)
		}
	case ClaudeLimitsSource:
		t, m = ls.RunLimits(rights)
	default:
		return nil, false
	}
	if t < 1 || m < 1 {
		return nil, false
	}
	return &execution.RunLimits{MaxTurns: t, MaxMinutes: m}, console
}

// jobLimits checks the limits a caller names for one prompt (RUN-LIMITS, #2773): whole numbers of at least 1, never above the session's own limits; above them the refusal says where they
// are set. Nothing named is the zero value: the session's own limits.
func (s *Server) jobLimits(a args, root string) (claudecode.JobLimits, error) {
	if a.MaxTurns == 0 && a.MaxMinutes == 0 {
		return claudecode.JobLimits{}, nil
	}
	rights := s.sessionRights(root)
	own, console := s.sessionLimitsFrom(root, rights)
	if own == nil {
		return claudecode.JobLimits{}, execution.Fail("INVALID_INPUT", "this harness does not take max_turns or max_minutes")
	}
	keyT, keyM := "limits.claude_max_turns", "limits.claude_run_max"
	if rights == "work" {
		keyT, keyM = "limits.claude_worker_max_turns", "limits.claude_worker_run_max"
	}
	if console { // the person's own value (D228): the refusal says where it is set
		keyT, keyM = `Settings, "How long agents work" (or the project's page)`, `Settings, "How long agents work" (or the project's page)`
	}
	switch {
	case a.MaxTurns < 0 || a.MaxMinutes < 0:
		return claudecode.JobLimits{}, execution.Fail("INVALID_INPUT", "max_turns and max_minutes are whole numbers of at least 1")
	case a.MaxTurns > own.MaxTurns:
		return claudecode.JobLimits{}, execution.Fail("INVALID_INPUT", fmt.Sprintf("max_turns %d is above this session's limit of %d turns; the limit is the operator's (%s)", a.MaxTurns, own.MaxTurns, keyT))
	case a.MaxMinutes > own.MaxMinutes:
		return claudecode.JobLimits{}, execution.Fail("INVALID_INPUT", fmt.Sprintf("max_minutes %d is above this session's limit of %d minutes; the limit is the operator's (%s)", a.MaxMinutes, own.MaxMinutes, keyM))
	}
	return claudecode.JobLimits{MaxTurns: a.MaxTurns, MaxMinutes: a.MaxMinutes}, nil
}

// sessionRights is the adapter's word for a session's directory, "" when it has none.
func (s *Server) sessionRights(dir string) string {
	if rs, ok := s.Claude.(ClaudeRightsSource); ok {
		if w := rs.SessionRights(dir); w == "read" || w == "work" || w == RightsUnknown {
			return w
		}
	}
	return ""
}

type ClaudeRootAdmitter interface {
	AdmitByRoot(ctx context.Context, id string) (claudecode.Session, error)
	ListByRoot(ctx context.Context) ([]claudecode.Session, error)
}

// ClaudeRootChecker is the optional seam of an adapter that has its own identity check of a session directory (claudewire.Harness.CheckRoot): the workspace of a Docker workspace first (the
// record's lifecycle root plus the path below its work directory, security.Policy.AllowsWorkspace), then the host's (security.Policy.AllowsContext). It is the check the runner applies to a
// start, so the MCP server must ask the same one: asked of the Policy alone, a workspace's directory (`<state_dir>/<id>/work`, under no ACL root by design) is never allowed (task #1842).
// An adapter without it is checked by the Policy as before.
type ClaudeRootChecker interface {
	CheckRoot(ctx context.Context, session, dir string) (bool, error)
}

// ClaudeDirTranslator is the optional seam that says what a client is told for a session's directory (claudewire.Harness.ClientDir): a workspace's session directory is its lifecycle root plus
// the path below its work directory, never a path of the state directory; "" when it cannot be translated. An adapter without it is shown as it is.
type ClaudeDirTranslator interface {
	ClientDir(ctx context.Context, dir string) string
}

// ClaudePlaceSource is the optional seam that says where a session of a project's workspace is (claudewire.Harness.ClientPlace, SHOW-PROJ, D138); ok false for every other directory.
type ClaudePlaceSource interface {
	ClientPlace(ctx context.Context, dir string) (project, workspace, agent, path string, ok bool)
}

// claudePlace is the project place of a session directory, or nil.
func (s *Server) claudePlace(ctx context.Context, dir string) *ProjectPlace {
	ps, ok := s.Claude.(ClaudePlaceSource)
	if !ok {
		return nil
	}
	project, workspace, agent, path, ok := ps.ClientPlace(ctx, dir)
	if !ok {
		return nil
	}
	return &ProjectPlace{Name: project, Workspace: workspace, Agent: agent, Path: path}
}

// claudeDirAllowed is the one admission of a Claude session's resolved directory, for the get, the send, the listing, the catalog, the dashboard and the archive: the adapter's own check when
// it has one (the workspace's first, then the host's), the Policy's otherwise. Nothing is admitted that the workspace's own lifecycle root does not allow.
func (s *Server) claudeDirAllowed(ctx context.Context, id, dir string) (bool, error) {
	if rc, ok := s.Claude.(ClaudeRootChecker); ok {
		return rc.CheckRoot(ctx, id, dir)
	}
	return s.Policy.AllowsContext(ctx, id, dir)
}

// claudeClientDir is the directory told to a client for a session directory: the adapter's translation when it has one (a workspace's session is shown under its root), else the directory.
// The raw directory stays the one the server itself works with (the instruction files, the holder scan, the repository check); only what a client reads goes through here.
func (s *Server) claudeClientDir(ctx context.Context, dir string) string {
	if t, ok := s.Claude.(ClaudeDirTranslator); ok {
		return t.ClientDir(ctx, dir)
	}
	return dir
}

// claudeSession authorizes a Claude session. A session on the operator allowlist must also be in the per-session ACL
// (NOT_FOUND / FORBIDDEN otherwise, with no spawn; the Executor enforces the same at construction). In the single-user mode
// a session that is not on the list may be admitted by root: the adapter resolves it per call, and the workspace check of
// the Policy decides on the resolved directory exactly as for an OpenCode session. The rule that admitted it is recorded for
// the audit line (admitted_by).
func (s *Server) claudeSession(ctx context.Context, id string) (claudecode.Session, error) {
	if sess, ok := s.Claude.Session(id); ok {
		if s.Policy == nil || !s.Policy.Sessions[id] {
			return claudecode.Session{}, execution.Fail("FORBIDDEN", "session not authorized")
		}
		if rec, ok := ctx.Value(admissionKey{}).(*admission); ok {
			rec.set(s.Policy.Admission(id))
		}
		return sess, nil
	}
	ra, ok := s.Claude.(ClaudeRootAdmitter)
	if !ok || !s.Policy.ClaudeRootAdmission() || !s.Policy.Admits(id) {
		return claudecode.Session{}, execution.Fail("NOT_FOUND", "session not found")
	}
	sess, err := ra.AdmitByRoot(ctx, id)
	switch {
	case err == nil:
	case errors.Is(err, claudecode.ErrNotAdmitted):
		return claudecode.Session{}, execution.Fail("NOT_FOUND", "session not found")
	default:
		return claudecode.Session{}, execution.Fail("UPSTREAM_FAILURE", "the Claude Code session discovery could not complete within its budget")
	}
	allowed, e := s.claudeDirAllowed(ctx, id, sess.Root)
	if e != nil {
		return claudecode.Session{}, workspaceCheckUnavailable()
	}
	if !allowed {
		return claudecode.Session{}, execution.Fail("FORBIDDEN", "workspace not authorized")
	}
	if rec, ok := ctx.Value(admissionKey{}).(*admission); ok {
		rec.set(s.Policy.Admission(id))
	}
	return sess, nil
}

func (s *Server) claudeView(ctx context.Context, sess claudecode.Session) Session {
	v := Session{SessionID: sess.ID, NativeID: sess.UUID(), Harness: "claudecode", Directory: s.claudeClientDir(ctx, sess.Root), Title: sess.Label, State: s.Claude.State(sess.ID),
		Project: s.claudePlace(ctx, sess.Root)}
	// D70: a session that reads idle and whose native transcript ends with an unanswered question is waiting for input. Only "idle" is refined: a run of this Bridge, or
	// an unknown outcome, is already a stronger statement and the transcript is not even read.
	if v.State == "idle" {
		if tl, ok := s.claudeNative(ctx, sess); ok {
			switch {
			case tl.Waiting != nil:
				v.State = waitingForInputWord
				v.WaitingInput = waitingView(*tl.Waiting, s.nativeClock())
			case s.claudeActive(tl, s.nativeClock()):
				v.State = activeWord // task #1237: a terminal-run session that is working
			}
		}
	}
	return v
}

// claudeRootSessions is the root half of the Claude listing, shared by the MCP tools and the dashboard so both admit exactly the
// same sessions: the sessions the names-only resolution admits by root (single-user mode), each admitted by the Policy and
// revalidated against the roots on its resolved directory, as an OpenCode candidate is. It is empty when the adapter has no
// root admission. A discovery that fails or exceeds its budget returns the error and nothing (never a partial set).
func (s *Server) claudeRootSessions(ctx context.Context) ([]claudecode.Session, error) {
	ra, ok := s.Claude.(ClaudeRootAdmitter)
	if !ok || !s.Policy.ClaudeRootAdmission() {
		return nil, nil
	}
	listed, err := ra.ListByRoot(ctx)
	if err != nil {
		return nil, err
	}
	var out []claudecode.Session
	for _, sess := range listed {
		if !s.Policy.Admits(sess.ID) {
			continue
		}
		if allowed, e := s.claudeDirAllowed(ctx, sess.ID, sess.Root); e != nil || !allowed {
			continue
		}
		out = append(out, sess)
	}
	return out, nil
}

// claudeViews lists the allowlisted sessions the ACL authorizes and, in the single-user mode, the sessions the names-only
// resolution admits by root (claudeRootSessions). A discovery that fails or exceeds its budget returns the Claude part as
// unavailable (nothing, never a partial set) and logs it; the explicit list is unaffected.
func (s *Server) claudeViews(ctx context.Context) []Session {
	out, _ := s.claudeViewsPart(ctx)
	return out
}

// claudeViewsPart is claudeViews and, when the root discovery failed, the Unavailable entry that says so (what was listed before it is still returned).
func (s *Server) claudeViewsPart(ctx context.Context) ([]Session, *Unavailable) {
	var out []Session
	seen := map[string]bool{}
	for _, sess := range s.Claude.Sessions() {
		if s.Policy != nil && s.Policy.Sessions[sess.ID] {
			out = append(out, s.claudeView(ctx, sess))
			seen[sess.ID] = true
		}
	}
	listed, err := s.claudeRootSessions(ctx)
	if err != nil {
		slog.Warn("claude code discovery unavailable", "event", "claude_discovery_unavailable", "reason", discoveryReason(err))
		reason := WhyError
		if errors.Is(err, claudecode.ErrBudget) {
			reason = WhyTimeout
		}
		return out, &Unavailable{Part: PartClaudeSessions, Reason: reason}
	}
	for _, sess := range listed {
		if seen[sess.ID] {
			continue
		}
		out = append(out, s.claudeView(ctx, sess))
		seen[sess.ID] = true
	}
	return out, nil
}

func discoveryReason(err error) string {
	if errors.Is(err, claudecode.ErrBudget) {
		return "budget"
	}
	return "error"
}

// mergeClaude appends the Claude sessions to a discovery list and restores the session-ID
// order. It is only called when the adapter is enabled.
func (s *Server) mergeClaude(ctx context.Context, list []Session) []Session {
	list, _ = s.mergeClaudePart(ctx, list)
	return list
}

// mergeClaudePart is mergeClaude and the Unavailable entry of a Claude part that could not be read.
func (s *Server) mergeClaudePart(ctx context.Context, list []Session) ([]Session, *Unavailable) {
	views, u := s.claudeViewsPart(ctx)
	list = append(list, s.keepMineViews(ctx, views)...) // ADR-044 P1
	sort.SliceStable(list, func(i, j int) bool { return list[i].SessionID < list[j].SessionID })
	return list, u
}

// claudeSessionCall serves get_session, read_session_history and send_prompt for a Claude ID.
func (s *Server) claudeSessionCall(ctx context.Context, name, id string, a args, record *auditRecord) (any, error) {
	if a.SettleOrphan { // OC-ORPHAN (#3212): an OpenCode notion
		return nil, execution.Fail("INVALID_INPUT", "settle_orphan is for opencode: sessions only")
	}
	sess, e := s.claudeSession(ctx, id)
	if e != nil {
		return nil, e
	}
	switch name {
	case "get_session":
		out := s.claudeView(ctx, sess)
		out.Rights = s.sessionRights(sess.Root)
		out.Limits = s.sessionLimits(sess.Root, out.Rights)
		s.sessionModels(sess.Root, &out)
		out.Instructions = s.instructionsAt(sess.Root, projects.HarnessClaude)
		out.DeletePreview = s.claudeDeletePreview(sess)
		out.WaitingMessage = s.waitingMessageOf(ctx, id)
		return out, nil
	case "read_session_history":
		return s.claudeHistory(ctx, &sess, id, a, "")
	}
	if a.Agent != "" {
		if config.ValidOpenCodeAgent(a.Agent) != nil {
			// The SDK schema bounds the value already; keep the audit record to a
			// syntax-valid, bounded attempted value (ADR-030 section 6), like the
			// OpenCode path.
			return nil, execution.Fail("AGENT_NOT_ALLOWED", "the Claude harness has no per-prompt agent selection")
		}
		if record != nil {
			record.agent = a.Agent
		}
		return nil, execution.Fail("AGENT_NOT_ALLOWED", "the Claude harness has no per-prompt agent selection")
	}
	jl, e := s.jobLimits(a, sess.Root)
	if e != nil {
		return nil, e
	}
	ctx = claudecode.WithJobLimits(ctx, jl)
	askedModel, modelFrom := s.promptModel(sess.Root, a.Model)
	model, e := s.resolveClaudeModel(askedModel)
	ctx = claudecode.WithModelFrom(ctx, modelFrom)
	if record != nil {
		record.model = model
		record.rights = s.sessionRights(sess.Root)
	}
	if e != nil {
		return nil, e
	}
	// the chain resolved by this call's admission travels with the call: the runner does not resolve a second time
	prompt, release, e := s.firstPrompt(sess.Root, projects.HarnessClaude, a.SessionID, a.Prompt, a.IdempotencyKey, record)
	if e != nil {
		return nil, e
	}
	x, replay, e := s.Claude.Send(claudecode.WithAdmitted(ctx, sess.Admitted), id, prompt, a.IdempotencyKey, s.auditPrincipal(), model)
	release(e)
	if record != nil {
		record.replay = replay
	}
	if e == nil {
		s.keepPromptModel(ctx, sess.Root, a.Model, &x, e, replay) // MODEL-PER-AGENT-2: a model this prompt named becomes the agent's, once the prompt was accepted
	}
	if e == nil && !replay && s.FirstRequests != nil {
		s.FirstRequests.RecordFirstRequest(ctx, sess.Root, a.Prompt) // HOME-WORDS: the prompt as typed (never the preamble), once the session accepted it; the sink writes once
	}
	if e == nil && x.Limits == nil { // the executor names the limits of a run once it has started it; before, they are the session's own with the lower ones this job named (RUN-ANSWERS, #3019)
		x.Limits = lowerLimits(s.sessionLimits(sess.Root, s.sessionRights(sess.Root)), jl)
	}
	return x, e
}

// FirstRequestSink is where the first request of an agent is kept (HOME-WORDS, #2884). It is told after the fact, never decides anything and cannot refuse a prompt: a sink that fails keeps nothing.
type FirstRequestSink interface {
	RecordFirstRequest(ctx context.Context, dir, prompt string)
}

// lowerLimits are the limits of one run: the session's own, each one replaced by the lower value the job named (never a higher one: jobLimits refused that). Nil when the session's are not known.
func lowerLimits(own *execution.RunLimits, jl claudecode.JobLimits) *execution.RunLimits {
	if own == nil {
		return nil
	}
	l := *own
	if jl.MaxTurns > 0 && jl.MaxTurns < l.MaxTurns {
		l.MaxTurns = jl.MaxTurns
	}
	if jl.MaxMinutes > 0 && jl.MaxMinutes < l.MaxMinutes {
		l.MaxMinutes = jl.MaxMinutes
	}
	return &l
}

// resolveClaudeModel applies the ADR-030 section 3.1 allowlist/default to a Claude prompt.
// An explicit model is syntax-checked and must be in harness.claude.models when that list is set (the list stays the rule);
// without a list the closed set of Claude Code's own aliases (claudecode.ModelAliases) may be named (MODEL-PER-AGENT, D225) and
// `default` is what runs when nothing is said. Omitted uses the first list entry, or the configured single model when no list is set.
// A single_user mode with no list and no model keeps the value empty (the CLI default): S3 never invents a model init did not choose.
func (s *Server) resolveClaudeModel(requested string) (string, error) {
	if requested != "" {
		if config.ValidClaudeModel(requested) != nil {
			return "", execution.Fail("MODEL_NOT_ALLOWED", "model does not match the existing --model pattern")
		}
		if s.Routing == nil || len(s.Routing.ClaudeModels) == 0 {
			if !claudecode.IsModelAlias(requested) {
				return requested, execution.Fail("MODEL_NOT_ALLOWED", claudeModelAliasRefusal)
			}
			if requested == "default" {
				return s.claudeNothingSaid(), nil
			}
			return requested, nil
		}
		if !containsString(s.Routing.ClaudeModels, requested) {
			return requested, execution.Fail("MODEL_NOT_ALLOWED", "model is not in harness.claude.models")
		}
		return requested, nil
	}
	return s.claudeNothingSaid(), nil
}

// claudeNothingSaid is the model a prompt runs with when none is named: the configured default, else the harness's own model ("" in the single-user mode: no --model, the CLI's own default).
func (s *Server) claudeNothingSaid() string {
	if s.Routing != nil && s.Routing.ClaudeDefault != "" {
		return s.Routing.ClaudeDefault
	}
	if s.Claude != nil {
		return s.Claude.Model()
	}
	return ""
}

// claudeModelAliasRefusal is the refusal of a model that is neither in a configured list nor one of Claude Code's own aliases.
const claudeModelAliasRefusal = "model is not one of Claude Code's own aliases (default, opus, sonnet, haiku); harness.claude.models names others"

// History additions for the Claude harness (ADR-021 §5, §9): Bridge-normalized messages with
// source "bridge_record". Each record becomes one message whose single part is the record's
// API whitelist projection; prompt text is the operator's own prompt and tool output is
// already redacted by the store.
func (s *Server) claudeHistory(ctx context.Context, sess *claudecode.Session, id string, a args, onlyExecution string) (History, error) {
	if a.Before != "" {
		return History{}, execution.Fail("INVALID_INPUT", "a history cursor is not supported for claudecode sessions")
	}
	res, err := s.Claude.History(id)
	if err != nil {
		return History{}, &execution.Error{Code: "UPSTREAM_FAILURE", Message: "claudecode history unavailable"}
	}
	// ADR-034 S3: a history page (no execution filter) is the newest 5 records by default, text_only by default; the execution
	// result (onlyExecution) keeps every record of the execution in its record form.
	limit, textOnly := a.Limit, false
	if onlyExecution == "" {
		limit, textOnly = historyLimit(a), historyTextOnly(a)
	}
	msgs, threads := []opencode.Message{}, []string{}
	for _, r := range res.Records {
		if onlyExecution != "" && r.ExecutionID != onlyExecution {
			continue
		}
		msgs = append(msgs, claudeMessage(id, r, textOnly))
		threads = append(threads, r.Thread)
	}
	if limit > 0 && len(msgs) > limit {
		msgs, threads = msgs[len(msgs)-limit:], threads[len(threads)-limit:]
	}
	// D70: a session this Bridge never ran has no record of its own. Its native transcript (read-only, bounded, redacted) answers instead, labelled as such and never
	// complete; a read that cannot be done leaves the empty Bridge answer, and the Bridge's own record always wins when it has one.
	if len(res.Records) == 0 && onlyExecution == "" && sess != nil {
		if tl, ok := s.claudeNative(ctx, *sess); ok {
			return nativeHistory(id, tl, limit, textOnly), nil
		}
	}
	complete, truncated := !res.Partial && !res.Corrupt, res.Partial
	h := History{Messages: msgs, Source: "bridge_record", HistoryComplete: &complete, HistoryTruncated: &truncated, threads: threads}
	if len(res.Records) > 0 {
		t := res.Records[0].At.UTC()
		h.FirstRecordedAt = &t
	}
	return h, nil
}

func claudeMessage(session string, r claudecode.Record, textOnly bool) opencode.Message {
	api := r.API()
	if textOnly {
		api = textOnlyRecord(api)
	}
	role := "system"
	switch r.Kind {
	case claudecode.KindTurnStart:
		role = "user"
	case claudecode.KindAssistantBlock:
		role = "assistant"
	case claudecode.KindToolResult:
		role = "tool"
	}
	raw, _ := json.Marshal(api)
	m := opencode.Message{Parts: []json.RawMessage{raw}}
	m.Info.ID = "rec_" + strconv.FormatInt(api.Seq, 10)
	m.Info.Role = role
	m.Info.SessionID = session
	m.Info.Time.Created = api.At.UnixMilli()
	return m
}

// claudeExecutionCall serves the execution tools for an execution the adapter owns.
func (s *Server) claudeExecutionCall(ctx context.Context, name string, a args) (any, error) {
	// Like the session tools (and like the OpenCode path, which authorizes the execution's
	// session before every execution tool): the execution's session must still be in the
	// operator allowlist and in the ACL (#266 P3-1, #267 P3-1).
	x, e := s.Claude.Get(a.ExecutionID)
	if e != nil {
		return nil, e
	}
	if _, e = s.claudeSession(ctx, x.SessionID); e != nil {
		return nil, e
	}
	if name == "interrupt_execution" {
		return s.Claude.Interrupt(a.ExecutionID)
	}
	return s.claudeExecutionServe(ctx, name, a, x)
}

// claudeExecutionServe answers get_execution_status and get_execution_result of one execution (live or read from the record). The run's own cost (RUN-COST) is added from the session's records.
func (s *Server) claudeExecutionServe(ctx context.Context, name string, a args, x execution.Execution) (any, error) {
	if x.CostUSDRun == nil && x.CostUSDReported > 0 && x.Record == nil { // a recorded run has its run cost from the records it was built from: no second read
		if res, err := s.Claude.History(x.SessionID); err == nil {
			x = withRunCost(x, res.Records)
		}
	}
	if name == "get_execution_status" {
		return x, nil
	}
	h, e := s.claudeHistory(ctx, nil, x.SessionID, args{}, x.ID)
	if e != nil {
		return nil, e
	}
	threads := h.threads
	return s.resultViewWith(a, x, h.Messages, func(msgs []opencode.Message, limit int) (*ResultText, string) {
		return claudeFinalText(msgs, threads, limit)
	})
}

// The closed reasons of a Claude Code result without a final text.
const (
	// FinalTextNoAssistantText: the run's records hold no assistant text of the main agent.
	FinalTextNoAssistantText = "no_assistant_text"
	// FinalTextAssistantTextTruncated (review #1522 P2-2): the last assistant output of the run is a block the store had to replace by a truncated marker (over its
	// record cap), so the answer is not kept; an earlier block is never presented in its place.
	FinalTextAssistantTextTruncated = "assistant_text_truncated"
)

// claudeCutAssistantBlock reports a truncated marker that stands for an assistant block. The marker keeps no thread, so a cut block is taken to be the main agent's.
func claudeCutAssistantBlock(m opencode.Message) bool {
	if len(m.Parts) != 1 {
		return false
	}
	var r struct {
		Kind         string `json:"kind"`
		OriginalKind string `json:"original_kind"`
	}
	return json.Unmarshal(m.Parts[0], &r) == nil && r.Kind == claudecode.KindTruncated && r.OriginalKind == claudecode.KindAssistantBlock
}

// claudeAssistantText is the text of one Claude record message when it is an assistant text block with some text.
func claudeAssistantText(m opencode.Message) (string, bool) {
	if m.Info.Role != "assistant" || len(m.Parts) != 1 {
		return "", false
	}
	var r struct {
		Kind  string `json:"kind"`
		Block *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"block"`
	}
	if json.Unmarshal(m.Parts[0], &r) != nil || r.Kind != claudecode.KindAssistantBlock || r.Block == nil || r.Block.Type != "text" || r.Block.Text == "" {
		return "", false
	}
	return r.Block.Text, true
}

// claudeFinalText is the final text of a Claude Code run (task #1512): the last assistant text block of the main agent in the run's records, with the main
// agent's text blocks that directly precede it (one answer the CLI wrote as several blocks), whatever followed it (a tool call, a tool result, a sub-agent's
// records, an interrupt or the turn's end). threads is the thread of each message (nil or of another length: every record is taken as the main agent's, as a
// record written before ADR-041 T1 is). A sub-agent's text (thread sub:<id>) is never the answer (review #1522 P2-1). A cut assistant block after the last text
// means the answer was not kept: assistant_text_truncated, never the earlier block (P2-2). Any other record between two text blocks (a thinking block, a tool
// call) ends the answer: the CLI writes one answer as consecutive text blocks, and text before a tool call is a step, not part of the reply (P3-1).
// The records are the store's, already redacted; the caps are the OpenCode view's. A run with no assistant text says so.
func claudeFinalText(msgs []opencode.Message, threads []string, limit int) (*ResultText, string) {
	answer := func(i int) (string, bool) {
		if len(threads) == len(msgs) && threads[i] != "" && threads[i] != claudecode.ThreadMain {
			return "", false
		}
		return claudeAssistantText(msgs[i])
	}
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if _, ok := answer(i); ok {
			last = i
			break
		}
		if claudeCutAssistantBlock(msgs[i]) {
			return nil, FinalTextAssistantTextTruncated
		}
	}
	if last < 0 {
		return nil, FinalTextNoAssistantText
	}
	first := last
	for first > 0 {
		if _, ok := answer(first - 1); !ok {
			break
		}
		first--
	}
	var texts []string
	for i := first; i <= last; i++ {
		t, _ := answer(i)
		texts = append(texts, t)
	}
	return cappedText(msgs[last].Info.ID, texts, limit), ""
}

// ClaudeCapabilities is the per-harness block of ADR-021 §9. Every fact is declared by the
// Bridge, none is probed from the CLI.
type ClaudeCapabilities struct {
	Harness               string   `json:"harness"`
	Version               string   `json:"version,omitempty"`
	Capabilities          []string `json:"capabilities"`
	ResumeExactID         bool     `json:"resume_exact_id"`
	NativeLock            bool     `json:"native_lock"`
	HistorySource         string   `json:"history_source"`
	PermissionRelay       bool     `json:"permission_relay"`
	Interrupt             string   `json:"interrupt"`
	ActiveTerminalControl bool     `json:"active_terminal_control"`
	SessionCreation       bool     `json:"session_creation"`
	// SessionCreationReason states the dependency when SessionCreation is false (ADR-030 S4;
	// ADR-021 A1/D41).
	SessionCreationReason string `json:"session_creation_reason,omitempty"`
	// ReadOnlyTools is true when THIS session's tools are known to be the read-only three (CHAT-TRUTH #2750): false for a session of a workspace with rights work, which writes
	// files and runs commands, and false with rights "unknown" (FIX-2767: a stopped workspace whose rights cannot be told; capabilities is then only what every session has).
	// ByCondition says every case by its condition.
	ReadOnlyTools bool `json:"read_only_tools"`
	// Rights is the rights word of this session's workspace ("read" or "work"), absent for a session that is not a workspace's.
	Rights string `json:"rights,omitempty"`
	// Limits is what a run of THIS session may use (RUN-LIMITS, #2773): turns and minutes, by the session's rights.
	Limits       *execution.RunLimits        `json:"limits,omitempty"`
	ByCondition  []ClaudeCapabilityCondition `json:"by_condition"`
	Models       []string                    `json:"models,omitempty"`
	DefaultModel string                      `json:"default_model,omitempty"`
	// ModelsReason says what the models are when harness.claude.models is not set (MODEL-PER-AGENT, D225): Claude Code's own aliases, `default` first, and what each costs. Absent when
	// an operator's list is set: then Models is that list and nothing else may be named.
	ModelsReason string `json:"models_reason,omitempty"`
}

// ClaudeCapabilityCondition is what a Claude Code session may do when a condition holds (CHAT-TRUTH #2750).
type ClaudeCapabilityCondition struct {
	When         string   `json:"when"`
	Capabilities []string `json:"capabilities"`
}

var (
	claudeReadTools = []string{"Read", "Glob", "Grep"}
	claudeWorkTools = []string{"Read", "Glob", "Grep", "Edit", "Write", "Bash"}
)

// claudeToolsOf is the tools of a session by its workspace rights: the read-only three, or, with rights work, the files it writes and the commands it runs (the
// container is the only boundary, WS-WRITE D119).
func claudeToolsOf(rights string) []string {
	if rights == "work" {
		return append([]string{}, claudeWorkTools...)
	}
	return append([]string{}, claudeReadTools...)
}

// claudeConditions says every case by its condition, whatever the session asked.
func claudeConditions() []ClaudeCapabilityCondition {
	return []ClaudeCapabilityCondition{
		{When: "in a workspace with rights read, or in a directory that is no workspace's", Capabilities: append([]string{}, claudeReadTools...)},
		{When: "in a workspace with rights work (and under a worker root)", Capabilities: append([]string{}, claudeWorkTools...)},
		{When: "in a stopped workspace whose rights cannot be told (rights unknown until it runs; read_only_tools is false)", Capabilities: append([]string{}, claudeReadTools...)},
	}
}

// claudeModelsReasonAliases is the ModelsReason when harness.claude.models is not set (MODEL-PER-AGENT, D225): what may be named and what it costs.
const claudeModelsReasonAliases = "harness.claude.models is not set, so only Claude Code's own aliases may be named: default (what runs when none is said), opus, sonnet, haiku; an operator's harness.claude.models names others (full model names, best, opusplan, the [1m] long-context forms)"

func (s *Server) claudeModels() []string {
	if s.Routing == nil {
		return nil
	}
	return append([]string{}, s.Routing.ClaudeModels...)
}

func (s *Server) claudeDefaultModel() string {
	if s.Routing == nil {
		return ""
	}
	return s.Routing.ClaudeDefault
}

func (s *Server) claudeCapabilities(ctx context.Context, id string) (any, error) {
	sess, e := s.claudeSession(ctx, id)
	if e != nil {
		return nil, e
	}
	rights := s.sessionRights(sess.Root)
	models, defaultModel, reason := s.claudeModels(), s.claudeDefaultModel(), ""
	if len(models) == 0 { // no list: the closed set of the CLI's own aliases, `default` when none is said
		models, defaultModel, reason = claudecode.ModelAliases(), "default", claudeModelsReasonAliases
	}
	creation, creationReason := s.claudeCreationCapability()
	return Capabilities{
		HarnessInstanceID: "claudecode", PrimaryAgents: []string{}, Subagents: []string{}, NativeDelegation: "unknown",
		Evidence: "Declared by the Bridge (ADR-021 section 9); nothing was probed from the Claude Code CLI",
		Guidance: "A Claude Code session is continued by exact ID with the tools its place allows: Read, Glob and Grep, and in a workspace with rights work also Edit, Write and Bash (see by_condition; capabilities and read_only_tools are this session's own). The Bridge has no approval path, so a denied tool is reported in permission_denials. Do not resume the same session in a terminal at the same time.",
		ClaudeCode: &ClaudeCapabilities{Harness: "claudecode", Version: s.Claude.Version(), Capabilities: claudeToolsOf(rights), ResumeExactID: true, NativeLock: false,
			HistorySource: "bridge_record", PermissionRelay: false, Interrupt: "sigint_then_sigterm", ActiveTerminalControl: false, SessionCreation: creation,
			SessionCreationReason: creationReason,
			ReadOnlyTools:         rights == "read" || rights == "", // true only where read is known; "unknown" is not read-only (FIX-2767)
			Rights:                rights, Limits: s.sessionLimits("", rights), ByCondition: claudeConditions(), Models: models, DefaultModel: defaultModel, ModelsReason: reason},
	}, nil
}
