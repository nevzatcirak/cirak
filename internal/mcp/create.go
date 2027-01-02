package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-022 slice S4: the create_session tool (sections 3.3, 4.1, 4.2, 5.1), against a fake
// native in this slice.
//
// It is a mutation of the native server, not of an execution: it takes no session guard (a new
// session has none) and no manager reservation, runs only in a writer-role process
// (CIRAK_READ_ONLY returns FORBIDDEN), keeps a memory-only registry for idempotency and the
// hourly counter, and sends exactly one POST per accepted request, never retried. It is NOT
// classified by mutating(): that classification writes the AUDIT-01 prompt/interrupt lines. Its
// own audit line (event=session_create, ADR-022 4.3) is slice S5 and MUST land before any
// production wiring; there is none here. The first prompt (4.1 step 6) is not accepted in this
// slice: it needs the O2 flag and slice S9 (D16 Q7).

const (
	// createCountWindow is the size of the native list a cap count may rest on: a read that
	// returns this many entries or more may have been truncated and its count is only a lower
	// bound (the cap state is then unknown).
	createCountWindow = 1000
	// createRegistryMax bounds the memory-only idempotency registry. When it is full the
	// oldest finished record is forgotten: a retry of THAT key becomes a new request (the
	// documented duplicate risk of a memory-only registry; the hourly cap bounds it).
	createRegistryMax = 10000
	maxCreateTitle    = 200
	maxCreateSubdir   = 1024
)

// createAfterPostHook is a test seam called right after the native POST returned. Nil in production.
var createAfterPostHook func()

// createEvidence is what one create_session call learned, for its audit line (ADR-022 4.3). It
// is written only by the call's own goroutine and read by the audit after the call returns.
type createEvidence struct {
	rootIdx           int    // index of the configured root, -1 until it is resolved
	project           string // the project name of a bound root (ADR-022 A1), "" for a configured one
	rootMax, totalMax int
	hour, hourMax     int
	hourKnown         bool
	rootN, totalN     int
	counted           bool // the native catalog count was established
	posted            bool // the native POST was sent
	replay            bool // the outcome returned is a recorded one
	created           bool
	sessionID         string // "opencode:ses_..." or "claudecode:<uuid>" only when well formed
	// ADR-035 2.3 (claudecode only): the harness, the bootstrap verdict, identity mismatch and the uuid redraw.
	harness          string
	bootstrapOutcome string
	identityMismatch bool
	profile          string // the profile the adapter selected (ADR-035 3.1); "" before the adapter answered
	uuidRedraw       bool
	rights           string // the rights of the workspace the session was made in (WS-WRITE); "" for a host session
	refusal          string // the closed word of a workspace refusal before any exec (SANDBOX-CREATE); "" otherwise
}

type createEvKey struct{}

// createEv returns the call's evidence; a call made without call() gets a throwaway one.
func createEv(ctx context.Context) *createEvidence {
	if ev, ok := ctx.Value(createEvKey{}).(*createEvidence); ok {
		return ev
	}
	return &createEvidence{rootIdx: -1}
}

// createBound is the bound of each native step (ADR-022 4.1) in nanoseconds. Atomic and
// settable only so a test can shorten it.
var createBound atomic.Int64

func init() { createBound.Store(int64(5 * time.Second)) }

func createNativeBound() time.Duration { return time.Duration(createBound.Load()) }

// CreateConfig enables create_session. A Server whose Create is nil does not register the tool
// (ADR-022 3.1: no lifecycle configuration, no lifecycle tools), so a deployed Bridge keeps its
// tool set; nothing wires it from CIRAK_LIFECYCLE_CONFIG yet.
type CreateConfig struct {
	// ocHeld is, per idempotency key (its hash), the agent whose workspace an OpenCode create made and then stopped because it failed before the native create (FIX-3248): the same key takes that
	// workspace again. In memory: a restart forgets it (the next try makes a new one and the stopped one stays for the person to remove).
	ocMu   sync.Mutex
	ocHeld map[string]string

	cfg  *lifecycle.Config
	auth *lifecycle.Authorizer
	reg  *createRegistry
	sem  chan struct{} // one create at a time: the caps hold under concurrency
	now  func() time.Time
	ws   WorkspaceSessions // WIRE-1e: the workspaces of the templated roots; nil keeps a templated root refused
	// ocInWS is workspace.opencode_in_workspaces (OC-C1, ADR-038 A19 part 3): OpenCode runs in a workspace's container. An OpenCode create on a templated root is then refused in other words: one OpenCode agent
	// has a container of its own (D266 point 1), and opening that container by itself is part 4.
	ocInWS bool
	bind   Bindings // ADR-022 A1 WP1: the roots of workspaces bound to a cloned project, next to the configured ones; nil: none
}

// WorkspaceSessions is what create_session needs of the Docker workspaces (ADR-038, D95 item 1): WorkDir makes the one workspace of a templated root when it is not there, and
// names the session directory in it (`<state_dir>/<id>/work[/<subdir>]`, made); RootOf maps such a directory back to its root, for the caps. Implemented by cmd/cirak.
type WorkspaceSessions interface {
	WorkDir(ctx context.Context, root, subdir string) (dir, workspaceID string, err error)
	RootOf(dir string) (root string, ok bool)
}

// RootResolvers is the optional part of WorkspaceSessions that reads the bound workspaces once per call: the caps then ask it for every session of the listing instead of RootOf
// reading the records for each one.
type RootResolvers interface {
	RootResolver(ctx context.Context) (func(dir string) (root string, ok bool), error)
}

// Bindings is what create_session needs of the project bindings (ADR-022 A1 WP1, D114): a root that is not a configured lifecycle root may be the root of a workspace bound to a cloned
// project. Bound says, at call time and never from a cache: found is false when no workspace is bound at that path (another rule decides it); found with a reason (a closed word of
// internal/wsbind) means a binding exists but is not admitted now (inert), and the call is refused with that word; found without a reason is the root to use, a lifecycle.Root made by
// the binding layer (Bound true, mode create, the default caps, the binding's template).
type Bindings interface {
	Bound(ctx context.Context, root string) (r lifecycle.Root, found bool, reason string)
	// ProjectRoot is the root of the workspace of a project name: <projects.clone_root>/<name>, built, never taken from a request. false: the name is not a valid project name.
	ProjectRoot(name string) (root string, ok bool)
}

// WorkspaceView is what the workspace source says of the workspace a project's session runs in (ADR-022 A1 section 6). Every field is a closed word or a flag; Branch is
// the one the seed recorded and is checked by SafeBranch before it is told.
type WorkspaceView struct {
	State   string // the workspace's status word
	Created bool   // this call made the workspace
	Seeded  bool   // the project's files are in work/ (WP2); false until the seed exists
	Reason  string // why the workspace lacks something: one of workspaceReasons, "" when it lacks nothing
	Branch  string // the seed's recorded branch; "" when none
	Agent   string // SHARE-1: the agent the session runs in; "" for a workspace that is not shared (layout 1 has the one agent main)
	Name    string // SPLIT-1: the workspace's name in its project; "" or anything that is not a name is told as `main`
	Dir     string // SHARE-1: the session's directory in the container's own terms, /work[/<agent>][/<subdirectory>]
	CanPush bool   // seeded, a GitHub login in the profile and a template that is not untrusted
	// CanPublish (PUB-3, ADR-022 A3): the Bridge would not refuse a publication of this project for a reason that is the person's (the key, the two switches, the guard, the public yes) or the
	// credential's. It says nothing of commits or of GitHub.
	CanPublish bool
	// PublishWhys (PUBLISH-WHY-EARLY, #2775) are the reasons that stop publishing now, as EncodePublishReasons writes them; "" when none or not known.
	PublishWhys string
	// WP5 (ADR-033 A1): this call seeded the workspace from the Bridge's clone and the refresh of that clone did not happen, so the files are the Bridge's copy as of RepoAgeSeconds ago.
	// Only a number and a flag: the sentence is built here, from closed words, never from a git message.
	RefreshFailed  bool
	RepoAgeSeconds int64
	// TOOLCHAIN-3 (ADR-038 A11 slice 2): one sentence per toolchain the repository asks for that could not be installed at this open; each is checked again here (toolSentenceOK).
	ToolProblems string // the sentences joined by "\n" (a view stays comparable)
	// RESOURCES-BY-JOB: what the workspace has (memory, CPUs, agents at once, disk), where it comes from (chosen, project, template), and whether a choice was given for a workspace that
	// exists (it keeps its own). The zero value tells nothing.
	Resources     Resources
	ResourcesFrom string
	ResourcesKept bool
}

// ProjectWorkspaces is the workspace source for a project: WorkDir and the view of the workspace. A WorkspaceSessions that does not implement it cannot open a project.
type ProjectWorkspaces interface {
	ProjectWorkDir(ctx context.Context, root, subdir string) (dir, workspaceID string, v WorkspaceView, err error)
}

// ProjectAgentWorkspaces is the workspace source of a project that shares a workspace between agents (SHARE-1, ADR-022 A2 slice 3): ProjectWorkDir for the session of one agent, a new one
// when agent is empty. A source without it serves no agent (a create with `agent` is refused).
type ProjectAgentWorkspaces interface {
	ProjectAgentWorkDir(ctx context.Context, root, agent, subdir string) (dir, workspaceID string, v WorkspaceView, err error)
}

// OpenCodeAgentWorkspaces is the workspace source of OpenCode agents of a project (OC-C2, ADR-038 A19 part 4, D266 (c)): one OpenCode agent for each container. ProjectOpenCodeAgent makes a NEW
// workspace of the project for a NEW agent (the name is a craft of the list, free among the project's workspaces and agents), with its own copy of the repository, and starts it; it returns the
// agent's name, the workspace's id and the view (Dir is the agent's directory in the container, /work/<agent>[/<subdir>]). OpenCodeClient is the client of that workspace's OpenCode server (the
// provider's endpoint: a Unix socket and a credential), ready to answer. A source without it serves no OpenCode agent: the refusal stays workspace_opencode_not_wired.
type OpenCodeAgentWorkspaces interface {
	// resume is "" for a new agent; the name of an agent whose create failed half way takes the SAME workspace again (started if it was stopped): a retry never makes another (FIX-3248).
	ProjectOpenCodeAgent(ctx context.Context, root, subdir, resume string) (agent, workspaceID string, v WorkspaceView, err error)
	OpenCodeClient(ctx context.Context, workspaceID string) (*opencode.Client, error)
	// StopOpenCodeAgent stops the workspace of an agent whose create failed before the native create: a failed try leaves nothing running.
	StopOpenCodeAgent(ctx context.Context, workspaceID string) error
}

// ProjectNamedWorkspaces is the workspace source of a project with several named workspaces (SPLIT-1, ADR-022 A2 slice 2): ProjectAgentWorkDir in the workspace of the name `name`,
// `main` when it is empty, made when it does not exist up to the project's number (D136). A source without it serves only `main` (a create naming another workspace is refused).
type ProjectNamedWorkspaces interface {
	ProjectNamedWorkDir(ctx context.Context, root, name, agent, subdir string) (dir, workspaceID string, v WorkspaceView, err error)
}

// agentName is an agent's name (ADR-022 A2 2.1): a directory name of the workspace's work/, never a path.
var agentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// WorkspaceInfo is the `workspace` object of the answer of create_session{project}: no path, no URL, no template, no profile, no secret.
type WorkspaceInfo struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Name is the workspace's name in its project (`main`: the only one until named workspaces, A2 slice 2); Agent the agent the session runs in and Directory its directory in the container's own
	// terms (/work/<agent>), never a host path.
	Name          string `json:"name"`
	Agent         string `json:"agent,omitempty"`
	Directory     string `json:"directory,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Created       bool   `json:"created"`
	Seeded        bool   `json:"seeded"`
	Branch        string `json:"branch,omitempty"`
	BranchUnknown bool   `json:"branch_unknown,omitempty"`
	CanPush       bool   `json:"can_push"`
	// CanPublish: publish_branch would not be refused for a reason of the person's (publishing is switched on for this project and a credential is set) while the workspace is seeded. It says nothing of
	// whether the agent has commits or whether GitHub will accept them.
	CanPublish bool `json:"can_publish"`
	// PublishWhy (PUBLISH-WHY-EARLY, #2775) is every word that stops publishing now, in the order a person can settle them, each with its fixed sentence and the console's page; absent when none
	// holds or the Bridge cannot say. They come from the gate that publish_branch refuses with.
	PublishWhy []PublishReason `json:"publish_why,omitempty"`
	// Note is one sentence, only when the repository could not be refreshed before this workspace was first filled: it says how old the copy is. Built from a closed template and a
	// rounded age (RepoStaleNote); never git's words, a URL or a path.
	Note string `json:"note,omitempty"`
	// NameNote (D169): one sentence, set only when no name was given for a new agent and the Bridge picked a scientist's name from the list: it says which, and asks Chat to choose one by the kind of work or give its own.
	NameNote string `json:"name_note,omitempty"`
	// ToolProblems: one sentence for each toolchain the repository asks for (a version file) that was not installed when the workspace opened; the workspace opened anyway and works with what the
	// image has. Never more than 8, each built from closed words (the tool, the version, the reason) and checked again here.
	ToolProblems []string `json:"tool_problems,omitempty"`
	// Resources (RESOURCES-BY-JOB): what the workspace has; ResourcesNote one closed sentence when a choice was given for a workspace that exists.
	Resources     *ResourcesInfo `json:"resources,omitempty"`
	ResourcesNote string         `json:"resources_note,omitempty"`
}

// workspaceReasons are the only words `reason` can carry: not_seeded (the project's files are not in the workspace: nothing seeds it yet), no_github_login (the profile has no
// GitHub login), untrusted_template (the template is untrusted and holds no secret).
var workspaceReasons = map[string]bool{"not_seeded": true, "untrusted_template": true}

var workspaceStates = map[string]bool{"creating": true, "running": true, "stopped": true, "dormant": true, "unknown": true}

var branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)

// SafeBranch is the branch name as Chat may be told it (ADR-022 A1 section 6): the name comes from a remote the operator allowed but did not write, so it is returned only when it is
// 1 to 100 characters of letters, digits, `.`, `_`, `/` and `-`, starts with a letter or a digit, has no `..`, `//` or `@{`, does not end in `/`, `.` or `.lock`. Otherwise ok is false
// and the answer says branch_unknown. An empty name is not unknown: there is none.
func SafeBranch(b string) (name string, unknown bool) {
	if b == "" {
		return "", false
	}
	if !branchPattern.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.Contains(b, "@{") ||
		strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".") || strings.HasSuffix(b, ".lock") {
		return "", true
	}
	return b, false
}

// workspaceInfoOf builds the answer's object from the source's view: every word is checked against its closed set, so a source can never put free text in front of Chat.
func workspaceInfoOf(id string, v WorkspaceView) *WorkspaceInfo {
	w := &WorkspaceInfo{ID: id, State: v.State, Name: "main", Created: v.Created, Seeded: v.Seeded, CanPush: v.Seeded && v.CanPush, CanPublish: v.Seeded && v.CanPublish}
	if agentName.MatchString(v.Name) { // a workspace's name has an agent's shape (A2 3.1)
		w.Name = v.Name
	}
	if agentName.MatchString(v.Agent) {
		w.Agent = v.Agent
	}
	if d := v.Dir; d == "/work" || strings.HasPrefix(d, "/work/") && len(d) <= 300 && !strings.ContainsAny(d, "\x00\n\r") && !strings.Contains(d, "..") && !strings.Contains(d, "//") {
		w.Directory = d
	}
	if !workspaceStates[w.State] {
		w.State = "unknown"
	}
	if workspaceReasons[v.Reason] {
		w.Reason = v.Reason
	}
	if !w.Seeded {
		w.Reason = "not_seeded" // the truth, whatever the source said: a session is never reported as having the repository when it does not
	}
	for _, s := range strings.Split(v.ToolProblems, "\n") {
		if len(w.ToolProblems) < 8 && toolSentenceOK(s) {
			w.ToolProblems = append(w.ToolProblems, s)
		}
	}
	w.Resources = resourcesInfoOf(v.Resources, v.ResourcesFrom)
	if v.ResourcesKept {
		w.ResourcesNote = resourcesKeptNote
	}
	w.PublishWhy = decodePublishReasons(v.PublishWhys)
	if w.Seeded {
		w.Branch, w.BranchUnknown = SafeBranch(v.Branch)
		if v.RefreshFailed {
			w.Note = RepoStaleNote(v.RepoAgeSeconds)
		}
	}
	return w
}

// toolSentencePattern is the shape of a tool problem's sentence: "<Tool> <version> was not installed: <words>." with the closed tools and a version of the installer's own pattern.
var toolSentencePattern = regexp.MustCompile(`^(Java|Node|Python|Go) [0-9A-Za-z._+-]{1,40} was not installed: [a-z][a-z ()'.,-]{3,120}\.$`)

func toolSentenceOK(s string) bool { return len(s) <= 220 && toolSentencePattern.MatchString(s) }

// RepoStaleNote is the one sentence of a project's workspace that was filled from a clone the Bridge could not refresh (ADR-033 A1, WP5). The age is rounded down to one unit (minutes, hours or
// days; "less than a minute" below one; capped at 3650 days; an age that is not known says so), so the sentence has a closed shape.
func RepoStaleNote(ageSeconds int64) string {
	const head = "The repository could not be refreshed from its origin just now: the files in this workspace are the Bridge's copy "
	const tail = ", so they may be behind the repository."
	if ageSeconds <= 0 { // the Bridge could not read when its copy was made: it is never reported as new
		return head + "from an earlier time (its age is not known)" + tail
	}
	var age string
	switch m := ageSeconds / 60; {
	case m < 1:
		age = "less than a minute"
	case m < 120:
		age = plural(m, "minute")
	case m < 48*60:
		age = plural(m/60, "hour")
	default:
		age = plural(min(m/(24*60), 3650), "day")
	}
	return head + "as it was " + age + " ago" + tail
}

func plural(n int64, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.FormatInt(n, 10) + " " + unit + "s"
}

// SetBindings installs the project bindings, before the tool is served. nil (never set) keeps every root that is not configured refused.
func (c *CreateConfig) SetBindings(b Bindings) {
	if c != nil {
		c.bind = b
	}
}

// SetOpenCodeInWorkspaces records workspace.opencode_in_workspaces (OC-C1): false is the default and changes nothing.
func (c *CreateConfig) SetOpenCodeInWorkspaces(on bool) {
	if c != nil {
		c.ocInWS = on
	}
}

// SetWorkspaces installs the workspace source, before the tool is served. nil (never set) keeps every templated root refused.
func (c *CreateConfig) SetWorkspaces(w WorkspaceSessions) {
	if c != nil {
		c.ws = w
	}
}

// HasWorkspaces reports whether a workspace source is set (a templated root is then created in its workspace).
func (c *CreateConfig) HasWorkspaces() bool { return c != nil && c.ws != nil }

// NewCreateConfig builds the create tool's state from a validated lifecycle configuration.
func NewCreateConfig(cfg *lifecycle.Config) (*CreateConfig, error) {
	a, err := lifecycle.NewAuthorizer(cfg)
	if err != nil {
		return nil, err
	}
	return &CreateConfig{cfg: cfg, auth: a, reg: newCreateRegistry(), sem: make(chan struct{}, 1), now: time.Now}, nil
}

// CreateInput is the create_session request. There is no field for a prompt, permission,
// model, parentID or workspaceID: the generated input schema rejects any other property. Harness
// is opencode (the default) or claudecode (ADR-035 S1).
type CreateInput struct {
	Harness string `json:"harness,omitempty"`
	Root    string `json:"root,omitempty"`
	// Project is a project name from list_catalog's projects (ADR-022 A1 WP3), instead of root; never a path or a URL. Giving both is INVALID_INPUT.
	Project string `json:"project,omitempty"`
	// Agent (SHARE-1, ADR-022 A2 3.2) names the agent of the project's workspace the session runs in: a name that is an agent is that agent's directory (a second session of it), a new name
	// is a new agent (its own copy and branch), none is a new agent (the first one, `main`, for a workspace made now). Only with project.
	Agent string `json:"agent,omitempty" jsonschema:"with project: a scientist's name by the kind of work, chosen from this list: nightingale (pages and charts), cezeri (infrastructure), kindi (security), popper (tests), katipcelebi (documents), hopper (fixes), sinan (architecture), curie (research), harezmi (algorithms), amdahl (performance), shannon (data and networks), turing (new features), lovelace (interfaces), arf (mathematics), biruni (measurement), noether (refactoring), euler (graphs), gauss (statistics); or your own good name, never a letter or a number; an existing name goes on with that agent, a new name adds one, none adds one the Bridge picks"`
	// Workspace (SPLIT-1, ADR-022 A2 3.2) names the project's workspace the session runs in: `main` (the default) or a further name, made when it does not exist, up to the number of
	// workspaces the person set for the project in the console (D136). Only with project.
	Workspace    string `json:"workspace,omitempty" jsonschema:"with project: the task's name, a few words such as login-keycloak or docs-traefik, never a letter or a number; default main"`
	Subdirectory string `json:"subdirectory,omitempty"`
	// Resources (RESOURCES-BY-JOB, D227) is what a workspace made now gets, chosen by the job inside the project's ceiling. Only with project.
	Resources *Resources `json:"resources,omitempty" jsonschema:"with project, for a workspace made now: what it gets, each field optional (the project's value when left out), at most the project's ceiling"`
	// Model (MODEL-PER-AGENT-2, D225) is the model the new agent is asked to use for its prompts until a prompt names another (which then becomes its model): Claude Code sessions only, from the same closed
	// list as a prompt's model. Nothing runs at create, so nothing is asked of the model now; it is kept with the agent.
	Model string `json:"model,omitempty" jsonschema:"claudecode only: the model this agent uses for its prompts until a prompt names another; the same list as send_prompt's model (see get_harness_capabilities claudecode.models)"`
	Title string `json:"title,omitempty" jsonschema:"a few words that say the task; with project and no agent its plain words (test, docs, fix, ui, security) choose the new agent's scientist name"`
	// ShortJob (LIVE-1, #3001, D245 item 8) is the agent's job in one or two words, shown under its name on the console's live map. Only with project; kept with the agent.
	ShortJob       string `json:"short_job,omitempty" jsonschema:"with project: the agent's job in one or two words (18 characters at most, one line, refused when longer), written in the language of the person; the console shows it under the agent's name. Without it the workspace's name is shown"`
	IdempotencyKey string `json:"idempotency_key"`
}

// CreateOutput is the create_session result.
type CreateOutput struct {
	// Rights is the rights of the workspace the session was made in ("read" or "work", WS-WRITE); empty for a session that is not a workspace's.
	Rights string `json:"rights,omitempty"`
	// Limits is what a run of the new session may use: turns and minutes (RUN-LIMITS, #2773); claudecode sessions only.
	Limits *execution.RunLimits `json:"limits,omitempty"`
	// Model is the model the new agent was asked to keep (MODEL-PER-AGENT-2), as given; omitted when none was given.
	Model string `json:"model,omitempty"`
	// ModelNote says, in plain words, that a model that was asked for is NOT the agent's (it could not be kept): it is kept nowhere, and a prompt must name `model` itself. Absent when the model was kept or none was given.
	ModelNote string `json:"model_note,omitempty"`
	SessionID string `json:"session_id"`
	// Root and Directory are omitted for a session opened by project: the clone root is operator configuration and is never shown (ADR-033 list_projects), and the
	// session's directory is in its workspace.
	Root      string `json:"root,omitempty"`
	Directory string `json:"directory,omitempty"`
	// Note is one plain sentence about what this answer does not do yet (OC-C2 part 1: prompts to this session come with the next part); absent when there is nothing to say.
	Note string `json:"note,omitempty"`
	// Title is the title the session or its agent KEPT: "" until something keeps one (no record of an agent holds a title yet, HOME-WORDS #2884). TitleNote says what became of a title that was given
	// (RUN-ANSWERS, #3019); absent when none was.
	Title     string `json:"title"`
	TitleNote string `json:"title_note,omitempty"`
	// ShortJob is the short job that was kept with the agent (LIVE-1, #3001); absent when none was given.
	ShortJob string `json:"short_job,omitempty"`
	Created  bool   `json:"created"`
	// Replay is true only on an answer that is a recorded outcome returned again for the same
	// idempotency key (H5 live finding). Every other field is returned verbatim, so created stays
	// true on a replay: this field is how a client tells a replay from the first answer.
	Replay bool `json:"replay,omitempty"`
	// Profile is the tool profile a claudecode session runs with (ADR-035 3.1): worker under a worker root or in a workspace with rights work (CHAT-TRUTH #2750), otherwise read_only.
	// Omitted for opencode.
	Profile string `json:"profile,omitempty"`
	// Tools is what THIS session may do (CHAT-TRUTH #2750), as one comma-separated word list (the struct is compared by value): Read, Glob and Grep, and with rights work (or the worker profile) also Edit, Write and Bash. Profile
	// keeps its old words; read it with rights and tools, not alone. Omitted for opencode.
	Tools string `json:"tools,omitempty"`
	// Workspace says where a session opened by project runs (ADR-022 A1 section 6). Omitted for every other create.
	Workspace *WorkspaceInfo `json:"workspace,omitempty"`
}

// createError is an *execution.Error that also carries the evidence the audit line of slice S5
// will need.
type createError struct {
	E *execution.Error
	// BootstrapMayBeOutsideRoot is set when the native answer put the session somewhere other
	// than the requested path: the POST may already have bootstrapped an instance (and loaded
	// plugins) at a path the Bridge did not check (ADR-022 4.1 step 5).
	BootstrapMayBeOutsideRoot bool
	// IdentityMismatch is set when the claudecode bootstrap's init event named another session or
	// directory (ADR-035 2.2 item 4).
	IdentityMismatch bool
}

func (e *createError) Error() string { return e.E.Error() }
func (e *createError) Unwrap() error { return e.E }

func unknownOutcome(msg string, outside bool) error {
	return &createError{E: &execution.Error{Code: "UNKNOWN_OUTCOME", Message: msg}, BootstrapMayBeOutsideRoot: outside}
}

func sessionLimit(msg string) error {
	return &execution.Error{Code: "SESSION_LIMIT", Message: msg, Retryable: true}
}

// ---- registry -------------------------------------------------------------------------

type createRecord struct {
	fp   [32]byte
	done chan struct{}
	out  *CreateOutput
	err  error
}

type createRegistry struct {
	mu    sync.Mutex
	recs  map[string]*createRecord
	order []string    // finished records, oldest first
	posts []time.Time // POSTs sent in the last hour
}

func newCreateRegistry() *createRegistry { return &createRegistry{recs: map[string]*createRecord{}} }

// reserve returns the record of key and whether the caller owns it (and must finish or abandon
// it). A record of the same key and a different input is IDEMPOTENCY_CONFLICT.
func (r *createRegistry) reserve(key string, fp [32]byte) (*createRecord, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec, ok := r.recs[key]; ok {
		if rec.fp != fp {
			return nil, false, execution.Fail("IDEMPOTENCY_CONFLICT", "the idempotency key was used with a different input")
		}
		return rec, false, nil
	}
	rec := &createRecord{fp: fp, done: make(chan struct{})}
	r.recs[key] = rec
	return rec, true, nil
}

// finish records the outcome of a POST that was sent (a created session, or an unknown
// outcome): the same key and input return it again and never POST again.
func (r *createRegistry) finish(key string, rec *createRecord, out *CreateOutput, err error) {
	r.mu.Lock()
	rec.out, rec.err = out, err
	close(rec.done)
	r.order = append(r.order, key)
	for len(r.recs) > createRegistryMax && len(r.order) > 0 {
		delete(r.recs, r.order[0])
		r.order = r.order[1:]
	}
	r.mu.Unlock()
}

// abandon drops a record whose request was refused before or without a certain write (a
// definite refusal): concurrent waiters get the same error, and a retry is a fresh request.
func (r *createRegistry) abandon(key string, rec *createRecord, err error) {
	r.mu.Lock()
	rec.err = err
	close(rec.done)
	if r.recs[key] == rec {
		delete(r.recs, key)
	}
	r.mu.Unlock()
}

// postsInWindow prunes and counts the POSTs of the last hour.
func (r *createRegistry) postsInWindow(now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	cut := now.Add(-time.Hour)
	i := 0
	for i < len(r.posts) && !r.posts[i].After(cut) {
		i++
	}
	r.posts = r.posts[i:]
	return len(r.posts)
}

func (r *createRegistry) notePost(now time.Time) {
	r.mu.Lock()
	r.posts = append(r.posts, now)
	r.mu.Unlock()
}

// unnotePost gives back one unit noted at t (the newest with that time): a claudecode create the adapter refused before
// anything started (R998-FIX-1, A P3-3).
func (r *createRegistry) unnotePost(t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.posts) - 1; i >= 0; i-- {
		if r.posts[i].Equal(t) {
			r.posts = append(r.posts[:i], r.posts[i+1:]...)
			return
		}
	}
}

// ---- the tool -------------------------------------------------------------------------

func validCreateTitle(t string) bool {
	if t == "" {
		return true
	}
	if !utf8.ValidString(t) || utf8.RuneCountInString(t) > maxCreateTitle {
		return false
	}
	for _, r := range t {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// subdirDepth validates a relative subdirectory and returns its depth: clean, no "..", no empty
// or control-character component, not absolute.
func subdirDepth(sub string) (int, bool) {
	if sub == "" {
		return 0, true
	}
	if len(sub) > maxCreateSubdir || !utf8.ValidString(sub) || strings.HasPrefix(sub, "/") || strings.ContainsAny(sub, "\\\x00") {
		return 0, false
	}
	for _, r := range sub {
		if unicode.IsControl(r) {
			return 0, false
		}
	}
	if filepath.Clean(sub) != sub {
		return 0, false
	}
	parts := strings.Split(sub, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return 0, false
		}
	}
	return len(parts), true
}

func authRefusal(err error) error {
	var ae *lifecycle.AuthError
	if errors.As(err, &ae) {
		msg := "the directory is not authorized for create_session"
		if ae.Reason != "" {
			msg += " (" + ae.Reason + ")"
		}
		if ae.Cause == lifecycle.CauseUnavailable {
			// The one cause a client is told (closed phrase, no path): a refusal without it looks
			// like a policy decision, and live it was a permission problem of the service user.
			msg += " (unavailable: a filesystem check could not complete; check the service user's read access to the lifecycle root, the directory and its Git metadata)"
		}
		switch ae.Code {
		case lifecycle.CodeNotFound:
			return execution.Fail("NOT_FOUND", "the directory does not exist (create_session never creates directories)")
		case lifecycle.CodeInvalidInput:
			return execution.Fail("INVALID_INPUT", msg)
		}
		return execution.Fail("FORBIDDEN", msg)
	}
	if errors.Is(err, security.ErrCheckUnavailable) {
		return &execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "the directory check did not complete; storage unavailable", Retryable: true}
	}
	return execution.Fail("FORBIDDEN", "the directory is not authorized for create_session")
}

// createCall is create_session. Order, with the reason for each step:
//  1. input validation and CIRAK_READ_ONLY (no state touched);
//  2. the idempotency lookup: a recorded outcome is returned before any cap, so a replay is
//     never refused by the cap its own creation just reached;
//  3. the path (config + live directory, no native call): root, subdirectory, depth, Git top
//     level: every path refusal is local, so "no native call" holds for them;
//  4. the hourly counter, then the native catalog count (the only native READ);
//  5. the identity re-check, then the one POST, then the verification of its answer.
func (s *Server) createCall(ctx context.Context, a args) (any, error) {
	c := s.Create
	if c == nil {
		return nil, execution.Fail("INVALID_INPUT", "unknown tool")
	}
	if s.ReadOnly {
		return nil, execution.Fail("FORBIDDEN", "mutations disabled on this bridge")
	}
	if !validCreateTitle(a.Title) {
		return nil, execution.Fail("INVALID_INPUT", "title must be 1 to 200 characters without control characters")
	}
	if n := len(a.IdempotencyKey); n < 8 || n > 128 {
		return nil, execution.Fail("INVALID_INPUT", "idempotency_key must be 8 to 128 bytes")
	}
	if a.Project == "" && a.Root == "" { // either-or, said as such (review #1870 P3-2): the schema no longer requires root, so the call says what is missing
		return nil, execution.Fail("INVALID_INPUT", "give project (a name from list_catalog) or root")
	}
	harness := a.Harness
	switch harness {
	case "", harnessOpenCode:
		harness = harnessOpenCode
	case harnessClaudeCode:
	default:
		return nil, execution.Fail("INVALID_INPUT", "harness must be opencode or claudecode")
	}
	if !validShortJob(a.ShortJob) {
		return nil, execution.Fail("INVALID_INPUT", "short_job must be 1 to 18 characters on one line, with no control character; it is never cut")
	}
	if a.ShortJob != "" && a.Project == "" {
		return nil, execution.Fail("INVALID_INPUT", "short_job goes with project: it is kept with the project's agent")
	}
	if a.Agent != "" && (a.Project == "" || !agentName.MatchString(a.Agent)) {
		return nil, execution.Fail("INVALID_INPUT", "agent is a name of 1 to 16 lower-case letters, digits and dashes, and goes with project")
	}
	if a.Workspace != "" && (a.Project == "" || !agentName.MatchString(a.Workspace)) {
		return nil, execution.Fail("INVALID_INPUT", "workspace is a name of 1 to 16 lower-case letters, digits and dashes, and goes with project")
	}
	if a.Resources != nil && (a.Project == "" || !validResources(*a.Resources)) {
		return nil, execution.Fail("INVALID_INPUT", "resources goes with project and gives at least one of memory_mib (512 to 32768), cpus (1 to 8), agents (1 to 16), disk_gib (1 to 200)")
	}
	if a.Project != "" {
		// ADR-022 A1 section 6: a project name instead of a root. The root is built from the name by the binding layer; nothing else is accepted.
		if a.Root != "" {
			return nil, execution.Fail("INVALID_INPUT", "give project or root, not both")
		}
		if projects.ValidName(a.Project) != nil {
			return nil, execution.Fail("INVALID_INPUT", "project must be a project name from list_catalog")
		}
		if a.Harness == "" {
			harness = harnessClaudeCode // a project's workspace runs Claude Code only (D95 item 3)
			a.Harness = harnessClaudeCode
		}
		var rok bool
		if c.bind != nil {
			a.Root, rok = c.bind.ProjectRoot(a.Project)
		}
		if !rok {
			return nil, execution.Fail("FORBIDDEN", "workspace_not_bound: projects cannot be opened in a workspace on this bridge")
		}
	}
	if a.Model != "" {
		if harness == harnessOpenCode && a.Project != "" && c.ocInWS { // OC-C2: the model of an OpenCode agent of a project, from the configured allowlist, checked before anything is made
			if _, _, e := s.resolveOpenCodeSelection(a.Model, ""); e != nil {
				return nil, e
			}
		} else if harness != harnessClaudeCode {
			return nil, execution.Fail("INVALID_INPUT", "model goes with a claudecode session")
		} else if _, e := s.resolveClaudeModel(a.Model); e != nil { // the closed list of a prompt's model: a refused model starts nothing
			return nil, e
		}
	}
	createEv(ctx).harness = harness
	depth, ok := subdirDepth(a.Subdirectory)
	if !ok {
		return nil, execution.Fail("INVALID_INPUT", "subdirectory must be a relative, clean path without .. or control characters")
	}
	ev := createEv(ctx)
	var root *lifecycle.Root
	for i := range c.cfg.Roots {
		if c.cfg.Roots[i].Path == a.Root {
			root = &c.cfg.Roots[i]
			ev.rootIdx = i
		}
	}
	if root == nil && c.bind != nil {
		// ADR-022 A1: the root of a workspace bound to a cloned project is admitted next to the configured roots, from the records at this call. A binding that is not admitted now (the
		// project paused or gone, its directory replaced, its remote changed) is refused with the closed word and never used.
		br, found, reason := c.bind.Bound(ctx, a.Root)
		switch {
		case found && reason != "":
			return nil, execution.Fail("FORBIDDEN", "the project of this root is not admitted for a workspace: "+reason)
		case found && br.Bound && br.Path == a.Root && br.Template != "":
			root = &br
			ev.project = filepath.Base(br.Path)
		}
	}
	if root == nil {
		return nil, execution.Fail("FORBIDDEN", "root is not a configured lifecycle root")
	}
	if a.Project != "" && !root.Bound {
		// a project is opened only through its binding; a configured root that happens to have the project's path is not one
		return nil, execution.Fail("FORBIDDEN", "workspace_not_bound: the project has no workspace binding")
	}
	// WIRE-1b (task #1528): a templated root is a workspace root (ADR-038 6.6). The create path that makes its workspace and its session directory is not wired in this
	// build, and this tool must never create a session in the host directory of such a root: refused before the key is reserved or anything is started.
	if root.Template != "" {
		if harness != harnessClaudeCode {
			if c.ocInWS && a.Project != "" { // OC-C2: the switch is on and a project is named: its OpenCode agent gets a container of its own
				if _, ok := c.ws.(OpenCodeAgentWorkspaces); !ok {
					return nil, execution.Fail("FORBIDDEN", "workspace_opencode_not_wired: this bridge makes no OpenCode agent in a workspace")
				}
			} else if c.ocInWS { // OC-C1: by root the agent would share this container; an OpenCode agent of a project gets its own
				return nil, execution.Fail("FORBIDDEN", "workspace_opencode_one_agent: an OpenCode agent has a container of its own, so one is not made on an existing container by root: give project (and harness opencode) and the Bridge makes the agent its own workspace (ADR-038 A19 part 4)")
			} else {
				return nil, execution.Fail("FORBIDDEN", "workspace_opencode_not_wired: OpenCode does not run in a workspace yet (D95 item 3)")
			}
		}
		if c.ws == nil {
			return nil, execution.Fail("FORBIDDEN", "workspace_create_not_wired: the root runs in a workspace (template "+root.Template+") and creating a session in a workspace is not available yet")
		}
	}
	if depth > root.MaxDepth {
		return nil, execution.Fail("FORBIDDEN", fmt.Sprintf("subdirectory is deeper than max_depth %d of the root", root.MaxDepth))
	}

	sum := sha256.Sum256([]byte(a.IdempotencyKey))
	keyHash := hex.EncodeToString(sum[:])
	// ADR-035 2.3: the harness is part of the request, so the same key with another harness is
	// IDEMPOTENCY_CONFLICT (the default and an explicit opencode are the same request). The form is part of it too (review #1845 P3-1): a project and the root it resolves to are
	// different requests, so one answer never replays as the other (the root form carries a path, the project form never does).
	parts := []string{a.Root, a.Subdirectory, a.Title, harness, "project:" + a.Project, "agent:" + a.Agent, "workspace:" + a.Workspace}
	if a.Model != "" { // MODEL-PER-AGENT-2: part of the request only when given
		parts = append(parts, "model:"+a.Model)
	}
	if r := a.Resources; r != nil { // RESOURCES-BY-JOB: part of the request only when given, so every earlier key keeps its fingerprint
		parts = append(parts, fmt.Sprintf("resources:%d/%d/%d/%d", r.MemoryMiB, r.CPUs, r.Agents, r.DiskGiB))
	}
	if a.ShortJob != "" { // LIVE-1: part of the request only when given, so every earlier key keeps its fingerprint
		parts = append(parts, "job:"+a.ShortJob)
	}
	fp := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	rec, owner, err := c.reg.reserve(keyHash, fp)
	if err != nil {
		return nil, err
	}
	if !owner {
		select {
		case <-rec.done:
		case <-ctx.Done():
			return nil, &execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "an identical request is in flight; wait and retry", Retryable: true}
		}
		ev.replay = true // a recorded outcome is returned from here on (a timed-out waiter is not a replay)
		if rec.err != nil {
			return nil, rec.err
		}
		out := *rec.out
		out.Replay = true // the recorded outcome itself is untouched: only this copy says "replay"
		return out, nil
	}
	// A panic below must not leave the record pending (a retry of the key would wait on it
	// forever): before the POST was sent it is a refusal (the key is free again), after it the
	// outcome is unknown (the same key is never POSTed again). The panic then continues.
	defer func() {
		if p := recover(); p != nil {
			select {
			case <-rec.done:
			default:
				if ev.posted {
					ev.counted = false
					c.reg.finish(keyHash, rec, nil, unknownOutcome("the Bridge failed after the native create was sent; the session may exist: find it through the catalog (hb_key "+keyHash[:16]+"); it is not retried", false))
				} else {
					c.reg.abandon(keyHash, rec, execution.Fail("INTERNAL", "panic during create_session"))
				}
			}
			panic(p)
		}
	}()
	if harness == harnessClaudeCode {
		return c.runClaude(ctx, s, root, a, keyHash, rec)
	}
	if root.Template != "" { // OC-C2: checked above: a project, the switch, a source that makes OpenCode agents
		return c.runOpenCodeAgent(ctx, s, root, a, keyHash, rec)
	}
	out, err := c.run(ctx, s, root, a, keyHash, rec, fp)
	return out, err
}

func (c *CreateConfig) run(ctx context.Context, s *Server, root *lifecycle.Root, a args, keyHash string, rec *createRecord, fp [32]byte) (any, error) {
	refuse := func(err error) (any, error) {
		c.reg.abandon(keyHash, rec, err)
		return nil, err
	}
	// 3. the path.
	dir := root.Path
	if a.Subdirectory != "" {
		dir = root.Path + "/" + a.Subdirectory
	}
	grant, err := c.auth.Authorize(ctx, dir, lifecycle.ModeCreate)
	if err != nil {
		return refuse(authRefusal(err))
	}
	// 4. serialize creates so the caps hold under concurrency, then count.
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return refuse(&execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "another create_session is in progress; retry", Retryable: true})
	}
	ev := createEv(ctx)
	ev.rootMax, ev.totalMax, ev.hourMax = root.MaxSessions, c.cfg.MaxTotalSessions, c.cfg.CreatePerHour
	ev.hour, ev.hourKnown = c.reg.postsInWindow(c.now()), true
	if ev.hour >= c.cfg.CreatePerHour {
		return refuse(sessionLimit("create_per_hour reached; retry after the window"))
	}
	if err := c.checkCaps(ctx, s.Client, root); err != nil {
		return refuse(err)
	}
	// 5. identity re-check immediately before the native write.
	if err := grant.Recheck(ctx); err != nil {
		return refuse(authRefusal(err))
	}
	meta := map[string]string{"hb_origin": "bridge", "hb_key": keyHash[:16]}
	pctx, cancel := context.WithTimeout(ctx, createNativeBound())
	defer cancel()
	c.reg.notePost(c.now())
	ev.posted = true
	ev.hour++
	sess, perr := s.Client.CreateSession(pctx, grant.Directory, a.Title, meta)
	if createAfterPostHook != nil {
		createAfterPostHook()
	}
	if perr != nil {
		if opencode.IsDefiniteRefusal(perr) {
			return refuse(execution.Fail("UPSTREAM_FAILURE", "the native server refused the create"))
		}
		// A timeout, a lost response or an unreadable answer: the session may exist. Never
		// retried and never replayed: the recorded outcome is returned for the same key.
		ev.counted = false // a session may exist: the counts read before the POST are not final
		e := unknownOutcome("the native create did not complete or its answer was lost; the session may exist: find it through the catalog (hb_key "+meta["hb_key"]+"); it is not retried", false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	// Verify the answer (ADR-022 4.1 step 5).
	if !opencode.ValidID(sess.ID, "ses") {
		ev.counted = false
		e := unknownOutcome("the native answer carried no valid session ID; the session may exist: find it through the catalog (hb_key "+meta["hb_key"]+")", false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	if sess.Directory != grant.Directory || grant.Recheck(ctx) != nil {
		ev.sessionID = "opencode:" + sess.ID // well formed (checked above); the native path is not logged
		ev.counted = false                   // a session exists somewhere the Bridge did not place: the counts are not final
		e := unknownOutcome("the created session's directory differs from the requested path or its identity changed; bootstrap_may_be_outside_root=true; the session is not used: find it through the catalog (hb_key "+meta["hb_key"]+")", true)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	out := &CreateOutput{SessionID: "opencode:" + sess.ID, Root: root.Path, Directory: grant.Directory, Title: sess.Title, Created: true}
	ev.created, ev.sessionID = true, out.SessionID
	if ev.counted {
		ev.rootN++
		ev.totalN++
	}
	c.reg.finish(keyHash, rec, out, nil)
	return *out, nil
}

// checkCaps reads the native catalog under every configured root (one bounded read each, in
// parallel up to four) and refuses when this root or the total is at its cap. A count that
// cannot be established is not under the cap: it is SESSION_LIMIT (cap state unknown) or
// UPSTREAM_TIMEOUT, and nothing is written (ADR-022 3.3).
func (c *CreateConfig) checkCaps(ctx context.Context, client *opencode.Client, target *lifecycle.Root) error {
	type result struct {
		ids map[string]bool
		err error
	}
	// OC-CREATE (#3166): the count asks OpenCode only about the roots where OpenCode is used (a templated root runs Claude Code in a workspace, which OpenCode cannot enter: D95 item 3), and the
	// target root whatever it is. Every root that is asked and cannot be counted still refuses the create (fail closed stays).
	roots := make([]lifecycle.Root, 0, len(c.cfg.Roots))
	for _, r := range c.cfg.Roots {
		if r.Path == target.Path || c.cfg.OpenCodeUsed(r.Path) {
			roots = append(roots, r)
		}
	}
	results := make([]result, len(roots))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	rctx, cancel := context.WithTimeout(ctx, createNativeBound())
	defer cancel()
	for i := range roots {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			// The read below makes the native server open an instance at the root's path, so
			// the root must still be the directory recorded at startup, like the create
			// target (#265 P3-4). A root that changed is a count that cannot be established.
			if err := c.auth.CheckRoot(rctx, roots[i].Path); err != nil {
				results[i].err = fmt.Errorf("%w: %v", errRootMoved, err)
				return
			}
			list, err := client.ListDirectory(rctx, roots[i].Path, createCountWindow+1)
			if err != nil {
				results[i].err = err
				return
			}
			// A full window is not proof of completeness: the native server may clamp the
			// limit it is asked for, so exactly createCountWindow entries is "unknown", not
			// "complete" (#262 P3-1). Any real cap is far below the window.
			if len(list) >= createCountWindow {
				results[i].err = errTruncated
				return
			}
			ids := map[string]bool{}
			for _, sess := range list {
				// A session whose directory is outside the root is not this root's; one with no
				// directory cannot be placed and counts (an unknown is never under the cap).
				if sess.Directory != "" && !within(roots[i].Path, sess.Directory) {
					continue
				}
				id := sess.ID
				if id == "" {
					id = fmt.Sprintf("anon-%d-%d", i, len(ids))
				}
				ids[id] = true
			}
			results[i].ids = ids
		}(i)
	}
	wg.Wait()
	total := map[string]bool{}
	perRoot := 0
	for i, r := range results {
		if r.err != nil {
			// A count that is incomplete for any reason is never under the cap: a timeout is
			// UPSTREAM_TIMEOUT, everything else (truncated, a failing page, an unreadable
			// answer) is SESSION_LIMIT with the cap state unknown. Nothing was written.
			if errors.Is(r.err, context.DeadlineExceeded) || errors.Is(r.err, context.Canceled) || errors.Is(rctx.Err(), context.DeadlineExceeded) {
				return &execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "the native session count did not complete in time; no session was created", Retryable: true}
			}
			// which kind of thing could not be counted, in plain words and without a path; the Bridge's log says which root and why (class only, never what the native server sent)
			kind := "another root where sessions are made"
			if roots[i].Path == target.Path {
				kind = "the root of this session"
			}
			class := countFailClass(r.err)
			log.Printf("create_session: the OpenCode session count failed for root %s: %s", roots[i].Path, class)
			return sessionLimit("the number of existing sessions could not be established for " + kind + " (" + countFailWords(class) + "; cap state unknown); no session was created")
		}
		for id := range r.ids {
			total[id] = true
		}
		if roots[i].Path == target.Path {
			perRoot = len(r.ids)
		}
	}
	if ev := createEv(ctx); ev != nil {
		ev.rootN, ev.totalN, ev.counted = perRoot, len(total), true
	}
	if perRoot >= target.MaxSessions {
		return sessionLimit(fmt.Sprintf("max_sessions %d of the root reached", target.MaxSessions))
	}
	if len(total) >= c.cfg.MaxTotalSessions {
		return sessionLimit(fmt.Sprintf("max_total_sessions %d reached", c.cfg.MaxTotalSessions))
	}
	return nil
}

var (
	errTruncated = errors.New("native list truncated")
	errRootMoved = errors.New("the root is not the directory recorded at startup")
)

// countFailClass is the class of a count that failed, for the Bridge's log: a word, never the native server's text.
func countFailClass(err error) string {
	var he *opencode.HTTPError
	switch {
	case errors.Is(err, errTruncated):
		return "too many sessions to count"
	case errors.As(err, &he):
		return fmt.Sprintf("the native server answered %d", he.Status)
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	}
	if errors.Is(err, errRootMoved) {
		return "the directory is not the one recorded at startup"
	}
	return "the listing could not be read"
}

// countFailWords is countFailClass in the refusal's own words.
func countFailWords(class string) string {
	switch {
	case class == "too many sessions to count":
		return "there are too many to count"
	case strings.HasPrefix(class, "the native server answered"):
		return "the native server refused to list them"
	case class == "timed out":
		return "the count timed out"
	case strings.HasPrefix(class, "the directory"):
		return "the directory is not the one recorded at startup"
	}
	return "the list could not be read"
}

// within reports whether dir is root or lies under it, lexically.
func within(root, dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	rel, err := filepath.Rel(root, filepath.Clean(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
