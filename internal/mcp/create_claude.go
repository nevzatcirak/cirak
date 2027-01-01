package mcp

// ADR-035 slice S1 (D61): create_session for claudecode. The path, idempotency, the hourly cap and the audit line are the
// OpenCode tool's; the native write is the adapter's fixed no-tool one-turn bootstrap child, and the session exists only as
// root admission finds it afterwards. A bootstrap that may have run is never retried.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/reasontext"
)

// ClaudeCreator is the part of the Claude adapter that creates a session (internal/claudewire). CanCreate is true only in the
// single-user mode with root admission.
type ClaudeCreator interface {
	CanCreate() bool
	CreateSession(ctx context.Context, p claudecode.CreateParams) (claudecode.CreateResult, error)
}

// The create_session harness values (ADR-035 2.1).
const (
	harnessOpenCode   = "opencode"
	harnessClaudeCode = "claudecode"
	profileReadOnly   = "read_only"
	profileWorker     = "worker"
)

// claudeCreator returns the configured creator, or the closed reason it is not available: claude_off (no Claude adapter) or
// claude_two_user (the adapter is not in the single-user mode with root admission).
func (s *Server) claudeCreator() (ClaudeCreator, string) {
	if s.Claude == nil {
		return nil, "claude_off"
	}
	cr, ok := s.Claude.(ClaudeCreator)
	if !ok || !cr.CanCreate() {
		return nil, "claude_two_user"
	}
	if _, ok := s.Claude.(ClaudeRootAdmitter); !ok {
		return nil, "claude_two_user"
	}
	return cr, ""
}

// claudeCreateRefusal is the FORBIDDEN of a create_session for claudecode the configuration does not allow. Nothing is
// started.
func claudeCreateRefusal(reason string) error {
	if reason == "claude_off" {
		return execution.Fail("FORBIDDEN", "claude_off: the Claude Code adapter is not enabled on this bridge")
	}
	return execution.Fail("FORBIDDEN", "claude_two_user: create_session for claudecode needs harness.claude.mode single_user")
}

// runClaude is steps 3 to 5 of createCall for claudecode.
func (c *CreateConfig) runClaude(ctx context.Context, s *Server, root *lifecycle.Root, a args, keyHash string, rec *createRecord) (any, error) {
	refuse := func(err error) (any, error) {
		c.reg.abandon(keyHash, rec, err)
		return nil, err
	}
	ev := createEv(ctx)
	cr, reason := s.claudeCreator()
	if cr == nil {
		return refuse(claudeCreateRefusal(reason))
	}
	dir := root.Path
	if a.Subdirectory != "" {
		dir = root.Path + "/" + a.Subdirectory
	}
	display := dir
	var grant *lifecycle.Grant
	var err error
	var wsID string
	var view WorkspaceView
	if a.Project != "" {
		display = a.Subdirectory // the clone root is never told to a client
	}
	if root.Template != "" {
		// a workspace root (WIRE-1e): the root itself must still be the configured directory and allow create; the session lives in the workspace, not in the root's host directory
		if !root.Allows(lifecycle.ModeCreate) {
			return refuse(execution.Fail("FORBIDDEN", "the root does not allow create_session"))
		}
		// a root bound to a cloned project was admitted by the binding layer at the top of this call (its record, the registry, the directory identity); CheckRoot is the configured roots'
		if !root.Bound {
			if err := c.auth.CheckRoot(ctx, root.Path); err != nil {
				return refuse(authRefusal(err))
			}
		}
	} else if grant, err = c.auth.Authorize(ctx, dir, lifecycle.ModeCreate); err != nil {
		return refuse(authRefusal(err))
	}
	createDir := ""
	if grant == nil {
		// a workspace root (WIRE-1e-2, #1614 P3-5): the workspace is made before the one create slot is taken, so a workspace that is slow to make (up to the ensurer's own
		// timeout) does not hold the create of every other root. The limits are checked first, so a create over them makes no workspace, and again under the slot below.
		if err := c.createLimits(ctx, s, root, ev); err != nil {
			return refuse(err)
		}
		var wdir string
		var werr error
		if a.Project != "" {
			if a.ShortJob != "" {
				ctx = WithShortJob(ctx, a.ShortJob) // LIVE-1: kept with the agent by the workspace source
			}
			if a.Agent == "" { // D169: a new agent with no name is a craft of the list chosen by the title's plain words (the source knows which names are free)
				ctx = WithAgentTitle(ctx, a.Title)
			}
			if a.Resources != nil { // RESOURCES-BY-JOB: the source applies the choice to a workspace it makes now, under the project's ceiling
				ctx = WithResources(ctx, *a.Resources)
			}
			if pn, ok := c.ws.(ProjectNamedWorkspaces); ok {
				wdir, wsID, view, werr = pn.ProjectNamedWorkDir(ctx, root.Path, a.Workspace, a.Agent, a.Subdirectory)
			} else if pa, ok := c.ws.(ProjectAgentWorkspaces); ok && (a.Workspace == "" || a.Workspace == "main") {
				wdir, wsID, view, werr = pa.ProjectAgentWorkDir(ctx, root.Path, a.Agent, a.Subdirectory)
			} else if a.Workspace != "" && a.Workspace != "main" {
				return refuse(execution.Fail("FORBIDDEN", "workspace_not_bound: this bridge serves only the workspace main of a project"))
			} else {
				pw, ok := c.ws.(ProjectWorkspaces)
				if !ok || a.Agent != "" {
					return refuse(execution.Fail("FORBIDDEN", "workspace_not_bound: projects cannot be opened in a workspace on this bridge"))
				}
				wdir, wsID, view, werr = pw.ProjectWorkDir(ctx, root.Path, a.Subdirectory)
			}
		} else {
			wdir, _, werr = c.ws.WorkDir(ctx, root.Path, a.Subdirectory)
		}
		if werr != nil {
			return refuse(s.workspaceRefusal(ctx, werr))
		}
		createDir = wdir // display stays the root-relative directory: the state directory is never told to a client
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return refuse(&execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "another create_session is in progress; retry", Retryable: true})
	}
	if err := c.createLimits(ctx, s, root, ev); err != nil { // under the slot: the caps hold under concurrency
		return refuse(err)
	}
	if grant != nil {
		if err := grant.Recheck(ctx); err != nil {
			return refuse(authRefusal(err))
		}
		createDir, display = grant.Directory, grant.Directory
	}
	// The bootstrap may start inside the call: from here on a panic records an unknown outcome and the key is never used
	// for a second bootstrap (A P2-1, ADR-035 2.2 item 5). The hourly unit is charged now and given back on a definite refusal.
	posted := c.now()
	c.reg.notePost(posted)
	ev.hour++
	ev.posted = true
	res, cerr := cr.CreateSession(ctx, claudecode.CreateParams{Dir: createDir, Principal: s.auditPrincipal(), KeyHash: keyHash[:16]})
	ev.uuidRedraw = res.Redraw
	ev.rights = res.Rights
	ev.refusal = res.Refusal
	if id, ok := claudeCanonical(res.SessionID); ok {
		ev.sessionID = id
	}
	if !res.Started {
		if cerr == nil {
			cerr = execution.Fail("UPSTREAM_FAILURE", "the bootstrap child was not started")
		}
		ev.sessionID = "" // no session can exist: the drawn id is not logged as one
		// A definite refusal (nothing started): the key is free again and the hourly unit is given back (A P3-3).
		ev.posted = false
		c.reg.unnotePost(posted)
		ev.hour--
		return refuse(cerr)
	}
	ev.counted = false
	ev.bootstrapOutcome, ev.identityMismatch = res.Outcome, res.IdentityMismatch
	ev.profile = res.Profile
	hint := "find it through the catalog"
	if ev.sessionID != "" {
		hint = "look for " + ev.sessionID + " through the catalog"
	}
	if res.ExtensionsUnapproved {
		// D81: not a wrong session: the worker's bootstrap loaded plugins or connectors the maintainer has not approved. The session is not used and not retried.
		if res.Worker == "" { // a create in a workspace's container: no worker, so no approve command; the names and the failed check say what was refused
			e := unknownOutcome("EXTENSIONS_UNAPPROVED ("+strings.Join(res.ExtensionNames, ", ")+"): the bootstrap child in the workspace's container loaded plugins or MCP servers that are not in the baseline of the pinned version ("+res.InitDetail+"); the session is not used and nothing is approved for a container: "+hint+"; it is not retried", false)
			c.reg.finish(keyHash, rec, nil, e)
			return nil, e
		}
		e := unknownOutcome("EXTENSIONS_UNAPPROVED ("+strings.Join(res.ExtensionNames, ", ")+"): the bootstrap child loaded plugins or connectors that are not approved for this worker; the session is not used: "+hint+"; run `cirak claude extensions approve "+res.Worker+"` on the host, then create again; it is not retried", false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	if res.IdentityMismatch {
		failed := ""
		if res.InitDetail != "" {
			failed = " (failed check: " + res.InitDetail + ")" // the closed InitDetail, never a value the CLI reported
		}
		e := &createError{E: &execution.Error{Code: "UNKNOWN_OUTCOME", Message: "identity_mismatch=true: the bootstrap child reported another session or directory" + failed + "; the session is not used: " + hint + "; it is not retried"}, IdentityMismatch: true}
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	if res.Outcome != "completed" || !res.Admitted || grant != nil && grant.Recheck(ctx) != nil {
		e := unknownOutcome(fmt.Sprintf("the bootstrap child ended %s or its session was not admitted in the requested directory; a session may exist: %s; it is not retried", outcomeWord(res.Outcome), hint), false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	profile := profileReadOnly
	if res.Profile == profileWorker { // ADR-035 3.1: the adapter selected the worker profile from the directory
		profile = profileWorker
	}
	if rightsWord(res.Rights) == "work" {
		profile = profileWorker // CHAT-TRUTH #2750: a session that writes and runs commands is no "read_only" one, whatever its rights word says beside it
	}
	out := &CreateOutput{SessionID: ev.sessionID, Root: root.Path, Directory: display, Title: "", ShortJob: a.ShortJob, Created: true, Profile: profile, Rights: rightsWord(res.Rights)}
	if profile == profileWorker {
		out.Tools = strings.Join(claudeToolsOf("work"), ",")
	} else {
		out.Tools = strings.Join(claudeToolsOf(""), ",")
	}
	out.Limits = s.sessionLimits(root.Path, out.Rights)
	if a.Project != "" {
		out.Root = ""
		out.Workspace = workspaceInfoOf(wsID, view)
		if a.Agent == "" && crafts.Gloss(out.Workspace.Agent) != "" {
			out.Workspace.NameNote = nameNote(out.Workspace.Agent) // D169: never a failure, only what the Bridge chose and that Chat may choose
		}
	}
	out.TitleNote = titleNote(a, out)
	if a.Model != "" { // MODEL-PER-AGENT-2: the model the agent was asked to keep, written by the Bridge once the session exists
		kept := s.AgentModels != nil && s.AgentModels.KeepAgentModel(ctx, createDir, a.Model)
		if kept {
			out.Model = a.Model // the agent's model: it holds for every later prompt
		} else {
			// not kept (a session opened by root, a layout 1 workspace, a record that could not be written): say so, and let the first prompt use it once
			out.ModelNote = "the model holds for the first prompt of this session only: this session has no agent record to keep it in; name model in a prompt to change it"
			if s.AgentModels != nil {
				s.holdModelOnce(createDir, a.Model)
			}
		}
	}
	ev.created = true
	c.reg.finish(keyHash, rec, out, nil)
	return *out, nil
}

// rightsWord is the rights word of a create or a session as it is told to a client and written to the audit line: "read", "work", "unknown" (a stopped workspace whose rights cannot be told) or "" (not a workspace's).
func rightsWord(w string) string {
	if w == "read" || w == "work" || w == RightsUnknown {
		return w
	}
	return ""
}

func outcomeWord(o string) string {
	switch o {
	case "completed", "failed", "interrupted", "unknown":
		return o
	}
	return "unknown"
}

// checkClaudeCaps counts the root-admitted Claude sessions (ADR-035 2.3: caps per harness): those under this root against
// max_sessions, those under any lifecycle root against max_total_sessions. A listing that fails (the discovery budget, an
// unreadable store) is a count that cannot be established: SESSION_LIMIT, nothing started.
func (c *CreateConfig) checkClaudeCaps(ctx context.Context, s *Server, target *lifecycle.Root) error {
	ra, ok := s.Claude.(ClaudeRootAdmitter)
	if !ok {
		return sessionLimit("the number of existing Claude sessions could not be established (cap state unknown); no session was created")
	}
	list, err := ra.ListByRoot(ctx)
	if err != nil {
		return sessionLimit("the number of existing Claude sessions could not be established (cap state unknown); no session was created")
	}
	perRoot, total := 0, 0
	var rootOf func(string) (string, bool)
	if c.ws != nil {
		rootOf = c.ws.RootOf
		if rr, ok := c.ws.(RootResolvers); ok {
			var err error
			if rootOf, err = rr.RootResolver(ctx); err != nil { // the bound workspaces are read once, not once per session
				return sessionLimit("the sessions of the bound workspaces could not be counted (cap state unknown); no session was created")
			}
		}
	}
	for _, sess := range list {
		dir := sess.Root
		in := false
		if rootOf != nil { // a session in a workspace counts under the root whose workspace it is (WIRE-1e), a bound project's root (ADR-022 A1) included
			if r, ok := rootOf(dir); ok {
				dir = r
				in = true // RootOf answers only for the workspace of a configured templated root or of a bound project
			}
		}
		for _, r := range c.cfg.Roots {
			if within(r.Path, dir) {
				in = true
			}
		}
		if in {
			total++
		}
		if within(target.Path, dir) {
			perRoot++
		}
	}
	if ev := createEv(ctx); ev != nil {
		ev.rootN, ev.totalN, ev.counted = perRoot, total, true
	}
	if perRoot >= target.MaxSessions {
		return sessionLimit(fmt.Sprintf("max_sessions %d of the root reached", target.MaxSessions))
	}
	if total >= c.cfg.MaxTotalSessions {
		return sessionLimit(fmt.Sprintf("max_total_sessions %d reached", c.cfg.MaxTotalSessions))
	}
	return nil
}

// claudeCreationCapability is get_harness_capabilities' session_creation for claudecode (ADR-035 S1): true only when
// create_session is registered (a lifecycle configuration in a writer process) and the adapter can create (single_user mode
// with root admission). Otherwise the reason names what is missing.
func (s *Server) claudeCreationCapability() (bool, string) {
	if s.Create == nil || s.ReadOnly {
		return false, "Claude Code session creation needs create_session: a lifecycle configuration with a create root, in a writer (not CIRAK_READ_ONLY) process."
	}
	if _, reason := s.claudeCreator(); reason != "" {
		return false, "Claude Code session creation needs harness.claude.mode single_user (ADR-021 A1); use an existing claudecode: session."
	}
	return true, ""
}

// WorkspaceError is a closed refusal of the workspace source (a quota, a template or root that is not admitted, an apps volume that is not the pin, a conflict): Reason is one of the
// provider's closed words and is told to the client; the wrapped error is never (it may carry text of the daemon).
type WorkspaceError struct {
	Reason string
	// Limit is the number of workspaces a project may have, for the refusal workspace_names_full only (D136): the answer names it and where it is set, in a closed sentence.
	Limit int
	// Names are the names of the project's live workspaces, for workspace_names_full and workspace_main_first (FIX-2054): each is checked against the name's pattern before it is told.
	Names []string
	// Detail is the numbers of a workspace_host_full, workspace_disk_full or workspace_quota refusal (LIVE-1, task #2120): how much is in use, the bound, the workspaces by label.
	Detail *reasontext.Detail
	// Over is the field, the value and the ceiling of a workspace_over_ceiling refusal (RESOURCES-BY-JOB).
	Over *Over
	Err  error
}

// ReasonMainFirst is the closed word of a further workspace name asked for while the project has no live `main` (FIX-2054): the default must keep its place.
const ReasonMainFirst = "workspace_main_first"

// namesText is the names a refusal may tell: only names of the workspace pattern, at most 16, in the order given; "none" when there is none.
func namesText(names []string) string {
	var ok []string
	for _, n := range names {
		if agentName.MatchString(n) && len(ok) < 16 {
			ok = append(ok, n)
		}
	}
	if len(ok) == 0 {
		return "none"
	}
	return strings.Join(ok, ", ")
}

// ReasonWorkspacesFull is the closed word of a new workspace name of a project that has as many workspaces as the console allows it (D136, SPLIT-1).
const ReasonWorkspacesFull = "workspace_names_full"

// workspacesFullSentence is the closed sentence of that refusal: the number (a count, never text from a source) and where the person changes it.
func workspacesFullSentence(n int, names []string) string {
	ws := "workspaces"
	if n == 1 {
		ws = "workspace"
	}
	return fmt.Sprintf("%s: the project already has %d %s, the most it may have (it has: %s); the number is set in the Cirak console only, on the project's page (Workspaces, next to its limits)", ReasonWorkspacesFull, n, ws, namesText(names))
}

// mainFirstSentence is the closed sentence of workspace_main_first: what to do, and the names that exist.
func mainFirstSentence(names []string) string {
	return fmt.Sprintf("%s: a further workspace is made only after the project's workspace main; open the project without workspace (or with workspace main) first (it has: %s)", ReasonMainFirst, namesText(names))
}

// ReasonAgentLayout is the closed word of another agent asked for in a workspace made before agents could share one (layout 1: its one agent is main): WALK-23 found it told only as "could not
// be made or started", which says neither why nor what to do.
const ReasonAgentLayout = "workspace_agent_layout"

// agentLayoutSentence is the closed sentence of workspace_agent_layout: why, and the two ways on (nothing from a source is in it).
func agentLayoutSentence() string {
	return ReasonAgentLayout + ": this project's workspace was made before several agents could share one, so it has the one agent main and no other agent can be added to it; open the project without an agent name to use it, or have a second workspace made for the project (the number of workspaces is set in the Cirak console, on the project's page)"
}

func (e *WorkspaceError) Error() string { return "workspace: " + e.Reason }
func (e *WorkspaceError) Unwrap() error { return e.Err }

// createLimits checks the hourly window and the session caps of a create (ADR-035 2.4) and records what it saw for the audit event.
func (c *CreateConfig) createLimits(ctx context.Context, s *Server, root *lifecycle.Root, ev *createEvidence) error {
	ev.rootMax, ev.totalMax, ev.hourMax = root.MaxSessions, c.cfg.MaxTotalSessions, c.cfg.CreatePerHour
	ev.hour, ev.hourKnown = c.reg.postsInWindow(c.now()), true
	if ev.hour >= c.cfg.CreatePerHour {
		return sessionLimit("create_per_hour reached; retry after the window")
	}
	return c.checkClaudeCaps(ctx, s, root)
}

// workspaceRefusal is the package's workspaceRefusal with, for a refusal of the server's room (its number of workspaces, its free disk, its disk sum), the workspaces that sleep
// longest first (ROOM, D222): what takes the room, and where a person removes it.
func (s *Server) workspaceRefusal(ctx context.Context, err error) error {
	out := workspaceRefusal(err)
	var we *WorkspaceError
	var ee *execution.Error
	if errors.As(err, &we) && (we.Reason == "workspace_quota" || we.Reason == "workspace_disk_full") && errors.As(out, &ee) && (we.Detail == nil || we.Detail.Quota != reasontext.QuotaStarts) {
		ee.Message = s.withAsleep(ctx, ee.Message)
	}
	return out
}

// workspaceRefusal turns a refusal of the workspace source into the tool's error: a closed reason is told as it is; a context that ended is a retryable timeout; anything else is a
// plain upstream failure that carries no text of the daemon.
func workspaceRefusal(err error) error {
	var we *WorkspaceError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return &execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "the workspace is not ready yet; retry", Retryable: true}
	case errors.As(err, &we) && we.Reason == ReasonWorkspacesFull && we.Limit >= 1 && we.Limit <= 16:
		return execution.Fail("FORBIDDEN", workspacesFullSentence(we.Limit, we.Names))
	case errors.As(err, &we) && we.Reason == ReasonMainFirst:
		return execution.Fail("FORBIDDEN", mainFirstSentence(we.Names))
	case errors.As(err, &we) && we.Reason == ReasonOverCeiling && overCeilingSentence(we.Over) != "":
		return execution.Fail("FORBIDDEN", overCeilingSentence(we.Over))
	case errors.As(err, &we) && we.Reason == ReasonAgentLayout:
		return execution.Fail("FORBIDDEN", agentLayoutSentence())
	case errors.As(err, &we) && reasontext.Has(we.Reason):
		return execution.Fail("FORBIDDEN", reasontext.Sentence(we.Reason, we.Detail)) // LIVE-1 (task #2120): what happened and what to do, in plain words
	case errors.As(err, &we) && we.Reason != "":
		return execution.Fail("FORBIDDEN", we.Reason+": the workspace could not be made or started")
	}
	return execution.Fail("UPSTREAM_FAILURE", "the workspace could not be made or started")
}

// titleNote says what became of the title the caller gave (RUN-ANSWERS, #3019): it chose the name of a new agent, or it was lost; kept nowhere either way, as no record of an agent holds a title yet. "" when no
// title was given. It never repeats the title's text.
func titleNote(a args, out *CreateOutput) string {
	switch {
	case a.Title == "":
		return ""
	case a.Project != "" && a.Agent == "" && out.Workspace != nil && out.Workspace.Agent != "":
		return "the title chose the name of the new agent (" + out.Workspace.Agent + "); it is not kept anywhere"
	case a.Project != "" && a.Agent != "":
		return "the title is not kept: it only chooses the name of a new agent, and the agent was named"
	default:
		return "the title is not kept: a Claude Code session has no title of its own here"
	}
}
