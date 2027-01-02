package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// WIRE-1b (task #1528, D95 item 1): a session of a templated root lives in `<state_dir>/<id>/work[/<subdir>]`; there is one workspace per templated root, made lazily by the
// first create_session. The ID is a function of the Bridge's identity and the root, so a retry after a lost answer, a second Bridge process and a concurrent first create all
// name the same workspace: nothing here can make a second one. This type is the Bridge's half; the MCP create path calls it (see the report on #1528 for what is open).

type workspaceCreator interface {
	Create(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error)
	Start(ctx context.Context, id workspace.ID) error
	List(ctx context.Context) ([]workspace.Workspace, error)
}

type workspaceEnsurer struct {
	// publishReady (PUB-3, ADR-022 A3) says whether a publication of a project would not be refused for a reason of the person's or the credential's: the answer of create_session tells it as
	// can_publish. nil (a Bridge that does not publish): false. It is set once at start (wirePublish) and reads nothing outside the Bridge.
	publishReady func(ctx context.Context, project string) bool
	// publishWhys (PUBLISH-WHY-EARLY, #2775) says every word that stops a publication of a project now (the publisher's own gate run to its end), for the answer of create_session; nil: none are told.
	publishWhys func(ctx context.Context, project string) []mcp.PublishReason
	p           workspaceCreator
	// openCode is the provider's endpoint of a running workspace's OpenCode (OC-C2); nil: the Bridge makes no OpenCode agent in a workspace. ocMu makes the choice of an agent's name and the making of its
	// workspace one step at a time: two creates must not pick the same free name (one OpenCode agent for each container, D266 (c)).
	openCode func(ctx context.Context, id workspace.ID) (workspace.Endpoint, error)
	// stop stops a workspace (the provider's Stop): an OpenCode create that fails before its native create leaves nothing running. ocReserved are the names chosen by creates that have not finished;
	// ocMu guards only the choosing and reserving of a name, not the build of the workspace.
	stop       func(ctx context.Context, id workspace.ID) error
	ocReserved map[string]bool
	ocMu       sync.Mutex
	bridge     string
	state      string
	roots      map[string]string // templated lifecycle root path -> template name
	// timeout bounds the provider calls of one ensure, whatever the caller's context is (a Docker call that hangs must not hold a root's lock for ever).
	timeout time.Duration
	// seedTimeout bounds the seed step alone: a copy of a large project takes longer than timeout (R1821-A P3-2), and what follows the seed gets a fresh timeout.
	seedTimeout time.Duration
	// locks: one per templated root, made at construction (the root set is fixed). The provider's create is idempotent by ID, but two concurrent first creates of the
	// SAME root must not race inside it; another root's ensure does not wait for this one (review #1539 P3-1). A lock is a one-slot channel so that the wait for it ends with the
	// caller's context (review #1553 P3-1): a create that hangs holds a root's lock for the ensure's own timeout, never for ever, and nobody queues behind it past their deadline.
	locks map[string]chan struct{}
	ids   map[workspace.ID]string // the fixed ID of each templated root's workspace -> the root (RootOf)
	// mkSub makes the session directory in a workspace's work directory (a test replaces it; the default never follows a link).
	mkSub func(work, sub string, want docker.ACL) error
	// verify checks a session directory the Bridge has just made (W7-ACL, D103): it must have inherited exactly the work directory's default list. The default refuses everything,
	// so an ensurer that was not given the daemon's uid (useACL) cannot make a directory the plane does not know.
	verify func(dir *os.File, want docker.ACL) error
	// cuid is the container user's mapped uid of a workspace (the provider's own answer, CONTAINER-UID #1763); the directory a session gets inherits the Bridge's and that uid's entries.
	cuid      func(ctx context.Context, id workspace.ID) (uint32, error)
	bridgeUID uint32
	// seeder puts a project's repository into a new workspace's work directory before its first start (ADR-022 A1 WP2). A bound workspace is made and served only while seederWired says
	// it can be seeded (JOIN-SEED, D120): there is no flag to flip, so a half-wired seeder is not a ready one.
	seeder *workspaceSeeder
	// tools is the first-open installer of toolchains (ADR-038 A11 slice 2, TOOLCHAIN-3): after the container is started and before the call returns (so before the first prompt is answered)
	// it runs in the workspace's own container. nil: nothing is prepared. It is the Docker provider's PrepareTools.
	tools func(ctx context.Context, id workspace.ID, dir string) (docker.ToolsReport, error)
	// start is how a stopped workspace is started (useStart); nil: the provider's Start.
	start func(ctx context.Context, id workspace.ID) error
	// ADR-022 A1 WP1: the workspaces of cloned projects. binder nil: none is admitted. The workspace of a project is made like a templated root's, under the same fixed ID rule, with the
	// binding in its Spec; its lock is made on first use (the set of projects is not fixed).
	binder       projectBinder
	bindTemplate string // workspace.default_template; "" refuses a new binding (workspace_not_bound)
	// projectLimits gives a project's limits (LIMITS-1, ADR-022 A2 section 5.1) to the Create of its workspace; nil or a zero answer: the template's own values.
	projectLimits func(project string) workspace.Limits
	// sizeOf is what a new workspace of the project and template gets for Chat's choice (RESOURCES-BY-JOB, task #2781): the limits, the agents at once and where they come from
	// (chosen, project, template); a choice over the project's ceiling is a *workspace.OverCeiling. nil: no choice is served (one is refused).
	sizeOf func(project, template string, c workspace.Choice) (workspace.Limits, int, string, error)
	// branchOf and lastRuns are what the project page reads of an agent's repository and transcripts (task #2048); nil is the real reading (seededBranch, lastRunByAgent), a test replaces them.
	branchOf  func(work, agent string) string // agent "": the repository is work/ itself (layout 1)
	lastRuns  func(projectsDir string, agents []string, layout int) map[string]time.Time
	lastWork  func(claudeDir string, agents []string, layout int, want map[string]bool) map[string]lastWorkRow  // CONSOLE-LIVE-28; nil is lastWorkByAgent
	runStarts func(claudeDir string, agents []string, layout int, running map[string]bool) map[string]time.Time // HOME-MINUTES; nil is runStartByAgent
	// firstRequests (HOME-WORDS, #2884) reads the first request kept for each agent of each workspace, by workspace ID then agent name: one read of the registry file for a project's page. nil: none.
	firstRequests func() map[string]map[string]string
	// models (MODEL-PER-AGENT-2) reads the model each agent was last asked to use and the one its last run really used, by workspace ID then agent name. nil: none known.
	models func() (asked, ran map[string]map[string]string)
	// shortJobs (STORE-3041) reads the short job kept for each agent of each workspace, by workspace ID then agent name, from the same record (one read); setShortJob keeps one, replacing an earlier one.
	shortJobs   func() map[string]map[string]string
	setShortJob func(ctx context.Context, id, agent, job string) error
	maxProjects int // projects.max_projects: no more projects with a live bound workspace than this (a project's further names do not count again: SPLIT-1)
	// projectMaxWorkspaces gives the number of workspaces a project may have (D136, SPLIT-1: set in the console only, next to the project's limits); nil or an answer under 1 is 1, so
	// that nothing changes until the person raises it.
	projectMaxWorkspaces func(project string) int
	bindAudit            func(ctx context.Context, project, template, origin string) error
	bindOrigin           string // who asks, for the `workspace_bind` line: `chat` or `console`, set by the wiring that owns the ensurer (review #1832 P3-5)
	dynMu                sync.Mutex
	dynLocks             map[string]chan struct{}
}

// workspaceSeeder is the seam of WP2: "seed this workspace from this project's clone". The source is not a field: it is the admitted binding (wsbind.Candidate: the clone's root and the
// registry's remote, decided again under the root's lock), so no second answer can name another directory (JOIN-SEED, review #1847 P3-J1). seed is seed.Seeder.Seed; neverStarted is
// docker.Provider.NeverStarted; seeded is seed.Seeded.
type workspaceSeeder struct {
	seed         func(ctx context.Context, req seed.Request) error
	neverStarted func(ctx context.Context, id workspace.ID) (bool, error)
	seeded       func(dir string) (bool, error)
	// SHARE-1 (ADR-022 A2 slice 3): layout 2. layout2 turns it on for a workspace that is seeded now (its first agent is work/<agent>); layout says which a seeded workspace has (no file: 1);
	// agents lists the agents of a layout 2 workspace; addAgent copies one more into it; space is the free-space watermark of the workspace. All are nil in a build without sharing, and the
	// ensurer then behaves exactly as before (layout 1, no agent).
	layout2 bool
	layout  func(dir string) (int, error)
	agents  func(dir string) ([]string, error)
	// workNames lists every name in work/ whatever it is: a name that exists as anything is not free for a new agent (task #2033). nil: only the agents' names are taken.
	workNames func(dir string) ([]string, error)
	addAgent  func(ctx context.Context, req seed.AgentRequest) error
	space     func(ctx context.Context, id workspace.ID) error
	// refresh is the Bridge's own clone's refresh before the FIRST seed (ADR-033 A1, WP5, D117): "refresh the project <name> from this remote". It returns how old the clone's state is when the
	// refresh did not happen and the closed reason as an error; nil error is a clone that is now the remote's present state. nil: no refresh (the seed is then the clone as it is).
	refresh func(ctx context.Context, name string, rem projects.Remote) (time.Duration, error)
}

// projectBinder is what the ensurer needs of the binding rules (wsbind.Binder).
type projectBinder interface {
	NameOf(root string) (string, bool)
	Resolve(name string) (wsbind.Candidate, error)
	RootOfID(id workspace.ID) (string, bool)
	BoundRoots(ctx context.Context) (map[workspace.ID]string, error)
	BoundIDs(ctx context.Context) (map[workspace.ID]bool, error)
}

// useBindings turns the workspaces of cloned projects on: b decides the binding, template is workspace.default_template, max is projects.max_projects, audit writes the
// `workspace_bind` line (an error refuses the bind before anything is made).
func (e *workspaceEnsurer) useBindings(b projectBinder, template string, max int, origin string, audit func(ctx context.Context, project, template, origin string) error) {
	e.binder, e.bindTemplate, e.maxProjects, e.bindOrigin, e.bindAudit = b, template, max, origin, audit
}

// setProjectLimits wires the source of a project's limits (the registry's, read at the moment of each create: a later change reaches only a workspace made after it).
func (e *workspaceEnsurer) setProjectLimits(f func(project string) workspace.Limits) {
	e.projectLimits = f
}

// setSizes wires sizeOf (RESOURCES-BY-JOB): the registry's ceiling under the templates, read at the moment of each create.
func (e *workspaceEnsurer) setSizes(f func(project, template string, c workspace.Choice) (workspace.Limits, int, string, error)) {
	e.sizeOf = f
}

// setProjectMaxWorkspaces wires the source of a project's number of workspaces (D136): the registry's, read at each create of a new name.
func (e *workspaceEnsurer) setProjectMaxWorkspaces(f func(project string) int) {
	e.projectMaxWorkspaces = f
}

// maxWorkspacesOf is the number of workspaces a project may have: its console setting, 1 when none (D136).
// projectLimitsOf is the project's own limits for a Create of its workspace (LIMITS-1); zero: the template's own values.
func (e *workspaceEnsurer) projectLimitsOf(project string) workspace.Limits {
	if e == nil || e.projectLimits == nil {
		return workspace.Limits{}
	}
	return e.projectLimits(project)
}

func (e *workspaceEnsurer) maxWorkspacesOf(project string) int {
	if e.projectMaxWorkspaces != nil {
		if n := e.projectMaxWorkspaces(project); n >= 1 {
			return n
		}
	}
	return 1
}

// setSeeder gives the ensurer the seeder of the process (ADR-022 A1 WP2; main wires it with the binding rules). It is not a switch: whether a bound workspace may be made is derived
// from what the seeder really has (seederWired).
func (e *workspaceEnsurer) setSeeder(sd *workspaceSeeder) { e.seeder = sd }

// useTools wires the first-open installer (TOOLCHAIN-3).
// useStart makes the ensurer start a stopped workspace through f instead of the provider's own Start (START-23-2): the Bridge gives it the lifecycle manager's start, so the start a
// create_session makes is counted in workspace_start_per_hour, guarded by the seed marker and audited like every other start. nil keeps the provider's.
func (e *workspaceEnsurer) useStart(f func(ctx context.Context, id workspace.ID) error) {
	e.start = f
}

func (e *workspaceEnsurer) useTools(f func(ctx context.Context, id workspace.ID, dir string) (docker.ToolsReport, error)) {
	e.tools = f
}

// toolsEnsureTimeout is the bound of the preparation inside one ensure: the installer's own ten minutes (D125) and its exec's minute, and a minute more for the answer.
const toolsEnsureTimeout = docker.ToolsExecTimeout + time.Minute

// seederWired is true only when a bound workspace can really be seeded: a binder to decide the source, every function of the seeder, and the container user's uid for the grant. It is
// derived, never set (JOIN-SEED, D120, review #1847 P3-J1): a caller that wires a seeder without one of these gets `seeder_not_wired`, not a workspace that was made and started empty.
func (e *workspaceEnsurer) seederWired() bool {
	sd := e.seeder
	return e.binder != nil && sd != nil && sd.seed != nil && sd.neverStarted != nil && sd.seeded != nil && e.cuid != nil
}

// boundIDs is the set the start guard holds to a finished seed: every workspace whose record carries a binding (not deleted). An ensurer with no binder has none; one that cannot read
// the records is an error, and the guard refuses on it.
func (e *workspaceEnsurer) boundIDs(ctx context.Context) (map[workspace.ID]bool, error) {
	if e == nil || e.binder == nil {
		return nil, nil
	}
	return e.binder.BoundIDs(ctx)
}

// ReasonSeederNotWired is the closed word of a new binding refused because nothing can seed its workspace yet (ADR-022 A1 section 12).
const ReasonSeederNotWired = "seeder_not_wired"

// isBoundRoot says whether root is the root of a project the binding rules know by name (a directory directly under projects.clone_root with a valid name). It decides nothing else.
func (e *workspaceEnsurer) isBoundRoot(root string) bool {
	if e == nil || e.binder == nil {
		return false
	}
	_, ok := e.binder.NameOf(root)
	return ok
}

// lockOf: the lock of a bound root is made on first use and kept. The set is bounded: WorkDir is reached only from create_session after the binding layer admitted the root (the name is
// in the projects registry, which is capped by projects.max_projects, and the project is cloned), so there is one lock per registered project name at most (review #1832 P3-3).
func (e *workspaceEnsurer) lockOf(root string, bound bool) chan struct{} {
	if !bound {
		return e.locks[root]
	}
	e.dynMu.Lock()
	defer e.dynMu.Unlock()
	if e.dynLocks == nil {
		e.dynLocks = map[string]chan struct{}{}
	}
	l, ok := e.dynLocks[root]
	if !ok {
		l = make(chan struct{}, 1)
		e.dynLocks[root] = l
	}
	return l
}

const ensureTimeout = 2 * time.Minute

// seedEnsureTimeout is the bound of the seed step of one ensure: above the seed's own ten minutes (seed.Seeder.Timeout), so that the seed's closed seed_timeout is what a slow copy answers.
const seedEnsureTimeout = 12 * time.Minute

func newWorkspaceEnsurer(p workspaceCreator, bridgeID, stateDir string, roots map[string]string) *workspaceEnsurer {
	cp := make(map[string]string, len(roots))
	for k, v := range roots {
		cp[k] = v
	}
	locks := make(map[string]chan struct{}, len(cp))
	ids := make(map[workspace.ID]string, len(cp))
	for k := range cp {
		locks[k] = make(chan struct{}, 1)
		for g := 1; g <= maxGenerations; g++ { // every generation of the root maps back to it: a removed workspace's sessions are still its root's
			ids[workspaceIDForGen(bridgeID, k, g)] = k
		}
	}
	e := &workspaceEnsurer{p: p, bridge: bridgeID, state: stateDir, roots: cp, timeout: ensureTimeout, seedTimeout: seedEnsureTimeout, locks: locks, ids: ids}
	e.verify = func(*os.File, docker.ACL) error { return errors.New("no daemon user") }
	e.mkSub = func(work, sub string, want docker.ACL) error {
		return makeSubdir(work, sub, func(d *os.File) error { return e.verify(d, want) })
	}
	return e
}

// useACL gives the ensurer the users of the workspace plane: the directory it makes inside a work directory must carry exactly the list that the work directory's default list gives
// (the Bridge's and the container user's named entries, no group, nothing else). cuid is the provider's answer for a workspace.
func (e *workspaceEnsurer) useACL(bridge uint32, cuid func(ctx context.Context, id workspace.ID) (uint32, error)) {
	e.bridgeUID, e.cuid = bridge, cuid
	e.verify = func(d *os.File, want docker.ACL) error {
		access, def, unknown := docker.ReadACLFile(d)
		if unknown || !access.Equal(want) || !def.Equal(want) {
			return errors.New("the new directory did not inherit the work directory's access list")
		}
		return nil
	}
}

var idEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// workspaceIDFor is the ID of the one workspace of a root under a Bridge identity: 16 bytes of a digest in the provider's own ID alphabet.
func workspaceIDFor(bridgeID, root string) workspace.ID {
	sum := sha256.Sum256([]byte("cirak-workspace-v1\x00" + bridgeID + "\x00" + root))
	return workspace.ID("ws_" + strings.ToLower(idEnc.EncodeToString(sum[:16])))
}

// maxGenerations bounds how many times a root's workspace can be removed and made again (WS-DELETE, ADR-038 A14 section 4): each removal leaves a tombstone whose id is never issued
// again (ADR-038 A5 section 3: "a name is never reused after a delete"), so the next workspace of the root has the next generation's id. The first generation's id is today's
// (workspaceIDFor), so no workspace that exists changes its id.
const maxGenerations = 64

// workspaceIDForGen is the ID of the gen-th workspace of a root: generation 1 is workspaceIDFor, the others add the generation to the digest's input.
func workspaceIDForGen(bridgeID, root string, gen int) workspace.ID {
	if gen <= 1 {
		return workspaceIDFor(bridgeID, root)
	}
	sum := sha256.Sum256([]byte("cirak-workspace-v1\x00" + bridgeID + "\x00" + root + "\x00" + strconv.Itoa(gen)))
	return workspace.ID("ws_" + strings.ToLower(idEnc.EncodeToString(sum[:16])))
}

// namedWorkspaceIDForGen is the ID of the gen-th workspace of the name `name` of a root (ADR-022 A2 3.1, SPLIT-1). The name `main` (or empty) keeps today's v1 ids, so every
// existing record is its project's `main` with nothing to do; any other name is the v2 digest of the Bridge, the root and the name, and its later generations add the generation.
func namedWorkspaceIDForGen(bridgeID, root, name string, gen int) workspace.ID {
	if name == "" || name == workspace.MainWorkspace {
		return workspaceIDForGen(bridgeID, root, gen)
	}
	in := "cirak-workspace-v2\x00" + bridgeID + "\x00" + root + "\x00" + name
	if gen > 1 {
		in += "\x00" + strconv.Itoa(gen)
	}
	sum := sha256.Sum256([]byte(in))
	return workspace.ID("ws_" + strings.ToLower(idEnc.EncodeToString(sum[:16])))
}

// currentWorkspaceID is the ID of the workspace of the name `name` (empty: `main`) of a root now: the first generation whose record is not a tombstone, or, when every earlier
// generation is a tombstone, the next one that has no record. ok is false when all maxGenerations generations are tombstones.
func currentWorkspaceID(bridgeID, root, name string, list []workspace.Workspace) (workspace.ID, bool) {
	byID := make(map[workspace.ID]workspace.Status, len(list))
	for _, w := range list {
		byID[w.ID] = w.Status
	}
	for g := 1; g <= maxGenerations; g++ {
		id := namedWorkspaceIDForGen(bridgeID, root, name, g)
		if st, ok := byID[id]; !ok || st != workspace.StatusDeleted {
			return id, true
		}
	}
	return "", false
}

// ReasonNotBound is the closed word of a new binding that has no template to use: workspace.default_template is not set (ADR-022 A1 section 4).
const ReasonNotBound = "workspace_not_bound"

var errEnsureRefused = &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}

// The subdirectory's depth against the root's max_depth is NOT checked here: create_session checks it first (internal/mcp/create.go), and the call from create_session to this
// ensurer (WIRE-1e) must keep that order or pass MaxDepth (review #1539 P3-3).
//
// WorkDir makes sure the root's workspace exists and runs, and returns the host path of the session directory in it, with the workspace ID. The workspace is found in the
// provider's own list first (a lost answer never makes a second one) and created only when it is not there; a stopped one is started.
func (e *workspaceEnsurer) WorkDir(ctx context.Context, root, subdir string) (string, workspace.ID, error) {
	dir, id, _, err := e.workDir(ctx, root, subdir)
	return dir, id, err
}

// ensured is what one WorkDir learned of the workspace: whether this call made it, its template and its status after the start.
type ensured struct {
	created  bool
	template string
	status   workspace.Status
	// WP5: this call seeded the workspace from a clone whose refresh failed; staleAge is the age of the copy it was seeded from. Never set for a call that did not seed.
	refreshFailed bool
	staleAge      time.Duration
	// TOOLCHAIN-3: this call ran the installer; toolProblems are one sentence each, built from closed words (docker.ToolsSentence).
	toolsRan     bool
	toolProblems []string
	agentNew     bool // this call copied a new agent into the workspace (FIX-2057)
	// SHARE-1: the agent the session runs in and the workspace's layout (0: not a project workspace, 1: work/ is the repository, 2: work/<agent>)
	agent  string
	layout int
	// RESOURCES-BY-JOB: what a workspace made by this call got (limits, agents at once, where from); sizeKept: a choice was given for a workspace that exists, which keeps its own
	size     workspace.Limits
	sizeRuns int
	sizeFrom string
	sizeKept bool
}

func (e *workspaceEnsurer) workDir(ctx context.Context, root, subdir string) (string, workspace.ID, ensured, error) {
	return e.workDirNamed(ctx, root, "", "", subdir)
}

// workDirAgent is workDir for a session of an agent (ADR-022 A2 slice 3): agent "" is a new agent in a layout 2 workspace (the first one, `main`, when the workspace is made now), a name is that
// agent (made when it is new). In a layout 1 workspace the one agent is `main`, whose directory is work/ itself.
func (e *workspaceEnsurer) workDirAgent(ctx context.Context, root, agent, subdir string) (string, workspace.ID, ensured, error) {
	return e.workDirNamed(ctx, root, "", agent, subdir)
}

// ReasonWorkspaceName is the closed word of a workspace name that is not one (ADR-022 A2 3.1: `^[a-z][a-z0-9-]{0,15}$`), or a name given for a root that is not a project's.
const ReasonWorkspaceName = "workspace_name"

// ReasonWorkspacesFull is the closed word of a new name of a project that already has as many workspaces as the console allows it (D136, SPLIT-1); the answer names the number and
// where it is set (mcp.WorkspaceError.Limit).
const ReasonWorkspacesFull = mcp.ReasonWorkspacesFull

// workspacesFull is the refusal of a project at its number of workspaces: the reason, the number and the names that exist, which the Chat answer says in a closed sentence.
type workspacesFull struct {
	limit int
	names []string
}

// ReasonMainFirst is the closed word of a further name asked for while the project has no live `main` (FIX-2054, P2-1 of review #2055): a further workspace is made only next to the
// project's first, so that no create under another name can take the slot the default (`main`) needs. The answer names the workspaces that exist (mcp.WorkspaceError.Names).
const ReasonMainFirst = mcp.ReasonMainFirst

// mainFirst is that refusal, with the names of the project's live workspaces (sorted; none when it has none).
type mainFirst struct{ names []string }

func (e *mainFirst) Error() string { return ReasonMainFirst }

func (e *workspacesFull) Error() string { return ReasonWorkspacesFull }

// workDirNamed is workDirAgent for the workspace of the name `name` of a project (ADR-022 A2 slice 2, SPLIT-1): empty or `main` is the project's first workspace (the v1 id, an empty
// Binding.Workspace); any other name is a further workspace on the same root, made when it does not exist, up to the project's number (D136). A root that is not a project's has only
// `main`.
func (e *workspaceEnsurer) workDirNamed(ctx context.Context, root, name, agent, subdir string) (string, workspace.ID, ensured, error) {
	var got ensured
	if agent != "" && !seed.ValidAgent(agent) {
		return "", "", got, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonAgentName}
	}
	if name == workspace.MainWorkspace {
		name = "" // `main` is recorded as the empty name, as every earlier record has it
	}
	if name != "" && !seed.ValidAgent(name) { // the same shape as an agent's name (A2 2.1 and 3.1)
		return "", "", got, &wsbind.Refusal{Reason: ReasonWorkspaceName}
	}
	tpl, ok := e.roots[root]
	bound := false
	if !ok && e.isBoundRoot(root) {
		ok, bound = true, true
	}
	if !ok || !filepath.IsAbs(root) || filepath.Clean(root) != root || !cleanSubdir(subdir) {
		return "", "", got, errEnsureRefused
	}
	if name != "" && !bound { // a configured templated root has its one workspace
		return "", "", got, &wsbind.Refusal{Reason: ReasonWorkspaceName}
	}
	l := e.lockOf(root, bound)
	select {
	case l <- struct{}{}:
		defer func() { <-l }()
	case <-ctx.Done():
		return "", "", got, ctx.Err()
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, e.timeout)
	defer cancel()
	list, err := e.p.List(ctx)
	if err != nil {
		return "", "", got, err
	}
	// a deleted workspace is a tombstone (WS-DELETE, task #1973) and its id is never issued again (A5 section 3): the root's workspace is the first generation that is not one
	id, found := currentWorkspaceID(e.bridge, root, name, list)
	if !found {
		return "", "", got, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonQuota}
	}
	var have *workspace.Workspace
	for i := range list {
		if list[i].ID == id {
			have = &list[i]
		}
	}
	var cand wsbind.Candidate
	if bound {
		// ADR-022 A1: the binding is decided again here, under the lock, from the registry and the directory as they are now; the workspace of an existing binding keeps its own template
		var err error
		pname, _ := e.binder.NameOf(root)
		if cand, err = e.binder.Resolve(pname); err != nil {
			return "", "", got, err
		}
		cand.Binding.Workspace = name // the name is part of the binding (3.1): a record found under the id must carry it
		if have != nil {
			tpl = have.Template
		} else if tpl = e.bindTemplate; tpl == "" {
			return "", "", got, &wsbind.Refusal{Reason: ReasonNotBound}
		}
		if !e.seederWired() { // new or existing: a bound workspace is served only where its seed can be checked and, when it is not done, made
			return "", "", got, &wsbind.Refusal{Reason: ReasonSeederNotWired}
		}
		if have == nil {
			// projects.max_projects counts projects, not workspaces (3.3): a further name of a project that has a live workspace is not a new project. The project's own number of
			// workspaces (D136) counts its live names, `main` included; both are read under the root's lock, so two first creates of one project cannot both pass.
			projs, names, haveMain := map[string]bool{}, []string(nil), false
			for i := range list {
				if b := list[i].Binding; b.Bound() && list[i].Status != workspace.StatusDeleted {
					projs[b.Project] = true
					if b.Project == cand.Binding.Project {
						names = append(names, b.Name())
						haveMain = haveMain || b.Workspace == ""
					}
				}
			}
			sort.Strings(names)
			if name != "" && !haveMain { // FIX-2054: a further name only next to a live main, which the default reaches
				return "", "", got, &mainFirst{names: names}
			}
			if !projs[cand.Binding.Project] && len(projs) >= e.maxProjects {
				return "", "", got, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonQuota}
			}
			if max := e.maxWorkspacesOf(cand.Binding.Project); len(names) >= max {
				return "", "", got, &workspacesFull{limit: max, names: names}
			}
		}
	}
	if have != nil && (have.Root != root || have.Template != tpl || have.Binding != cand.Binding) {
		// the fixed ID names this root's workspace; another root or template under it is not this workspace's: fail closed, never started or used (review #1539 P3-2)
		return "", "", got, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSpecConflict}
	}
	if have == nil {
		if bound {
			if e.bindAudit == nil || e.bindAudit(ctx, cand.Binding.Project, tpl, e.bindOrigin) != nil {
				return "", "", got, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
			}
		}
		spec := workspace.Spec{ID: id, Root: root, Template: tpl, Binding: cand.Binding, Owner: personStored(ctx)}
		if bound && e.projectLimits != nil {
			spec.Limits = e.projectLimits(cand.Binding.Project)
		}
		choice := choiceOf(ctx)
		if bound && e.sizeOf != nil { // RESOURCES-BY-JOB: Chat's choice under the project's ceiling, checked before anything is made; without one, what the workspace gets is told as before
			lim, runs, from, err := e.sizeOf(cand.Binding.Project, tpl, choice)
			if err != nil {
				return "", "", got, err
			}
			if !choice.IsZero() {
				spec.Limits, spec.Chosen = lim, choice
			}
			got.size, got.sizeRuns, got.sizeFrom = lim, runs, from
		} else if !choice.IsZero() {
			return "", "", got, &workspace.Error{Code: workspace.CodeForbidden, Reason: ReasonNoSizes}
		}
		w, err := e.p.Create(ctx, spec)
		if err != nil {
			return "", "", got, withReasonWords(err)
		}
		have = &w
		got.created = true
	} else if !choiceOf(ctx).IsZero() {
		got.sizeKept = true // a workspace that exists keeps its own: nothing changes under its agents
	}
	// the seed has a bound of its own (Seeder.Timeout, ten minutes by default): a copy may take longer than the ensure's two minutes, and what follows it gets a fresh bound
	var seedCand *wsbind.Candidate
	if bound {
		seedCand = &cand
	}
	ran, err := e.seedBeforeStart(parent, id, seedCand, have.Status, agent, &got)
	if err != nil {
		return "", "", got, err
	}
	if ran {
		var c2 context.CancelFunc
		ctx, c2 = context.WithTimeout(parent, e.timeout)
		defer c2()
	}
	got.template = have.Template
	got.status = have.Status
	started := false
	if have.Status != workspace.StatusRunning {
		start := e.p.Start
		if e.start != nil {
			start = e.start
		}
		if err := start(ctx, id); err != nil {
			return "", "", got, err
		}
		got.status = workspace.StatusRunning
		started = true
	}
	work := filepath.Join(e.state, string(id), "work")
	rel := subdir // the session's directory below work/
	if bound {
		chosen, lay, err := e.chooseAgent(parent, id, cand, agent, ran, &got)
		if err != nil {
			return "", "", got, err
		}
		got.agent, got.layout = chosen, lay
		if lay == 2 { // the agent's repository is work/<agent>, and the session's directory is in it
			if rel = chosen; subdir != "" {
				rel = chosen + "/" + subdir
			}
		}
	} else if agent != "" {
		return "", "", got, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentLayout} // an agent is a project workspace's
	}
	// TOOLCHAIN-3 (FIX-2057): the installer runs for the directory the session's repository is in: /work/<agent> in a layout 2 workspace (the agent's own version files), /work otherwise. It runs
	// at an open (this call started the container) and when this call made a new agent (a second agent in a running workspace may ask for another version).
	if (started || got.agentNew) && e.tools != nil && !workspace.IsUntrusted(have.Template) {
		repoDir := "/work"
		if got.layout == 2 {
			repoDir = "/work/" + got.agent
		}
		tctx, ctools := context.WithTimeout(parent, toolsEnsureTimeout)
		rep, terr := e.tools(tctx, id, repoDir)
		ctools()
		got.toolsRan = terr == nil && rep.Skipped == ""
		for _, p := range rep.Problems {
			got.toolProblems = append(got.toolProblems, docker.ToolsSentence(p))
		}
		if terr != nil || rep.Skipped != "" || len(rep.Problems) > 0 {
			log.Printf("workspace tools: %s skipped=%q problems=%d err=%v", id, rep.Skipped, len(rep.Problems), terr != nil)
		}
		var c3 context.CancelFunc
		ctx, c3 = context.WithTimeout(parent, e.timeout)
		defer c3()
	}
	dir := work
	if rel != "" {
		dir += "/" + rel
		var want docker.ACL
		if e.cuid != nil {
			c, err := e.cuid(ctx, id)
			if err != nil {
				return "", "", got, err
			}
			want = docker.WorkDefaultACL(e.bridgeUID, c)
		}
		if err := e.mkSub(work, rel, want); err != nil {
			return "", "", got, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		}
	}
	return dir, id, got, nil
}

// chooseAgent decides which agent a session of a project's workspace runs in, and the workspace's layout (ADR-022 A2 2.1, 3.2). A workspace without sharing wired, or made before A2 (no layout
// file), has the layout 1: its one agent is `main` and its directory is work/ itself, so any other name is refused (workspace_agent_layout: sharing there is a new workspace). In a layout 2
// workspace a name that is an agent is that agent; a new name is copied in now (AddAgent); no name is a new agent (a craft of the list by the title's plain words, D169), except for the workspace this very call seeded, whose
// first agent is the one the caller gets. justSeeded says that.
func (e *workspaceEnsurer) chooseAgent(parent context.Context, id workspace.ID, cand wsbind.Candidate, agent string, justSeeded bool, got *ensured) (string, int, error) {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	sd := e.seeder
	if sd == nil || !sd.layout2 || sd.layout == nil || sd.agents == nil {
		if agent != "" && agent != "main" {
			return "", 1, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentLayout}
		}
		return "main", 1, nil
	}
	dir := filepath.Join(e.state, string(id))
	lay, err := sd.layout(dir)
	if err != nil {
		log.Printf("workspace agents: the layout of %s is not readable", id)
		return "", 0, storage
	}
	if lay != 2 {
		if agent != "" && agent != "main" {
			return "", 1, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentLayout}
		}
		return "main", 1, nil
	}
	names, err := sd.agents(dir)
	if err != nil {
		log.Printf("workspace agents: the agents of %s are not listable", id)
		return "", 0, storage
	}
	has := func(n string) bool {
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
	switch {
	case agent != "" && has(agent):
		return agent, 2, nil
	case agent == "" && justSeeded && len(names) == 1:
		return names[0], 2, nil
	case agent == "":
		taken := map[string]bool{}
		for _, n := range names {
			taken[n] = true
		}
		if sd.workNames != nil { // a plain directory, a file or a link under a name is not free either
			all, werr := sd.workNames(dir)
			if werr != nil {
				log.Printf("workspace agents: the names in work/ of %s are not listable", id)
				return "", 0, storage
			}
			for _, n := range all {
				taken[n] = true
			}
		}
		agent = crafts.Pick(mcp.AgentWords(parent), func(n string) bool { return taken[n] }) // D169: a craft of the list by the title's plain words, never a taken name
	}
	// a new agent: copied into the workspace (it may be running)
	if sd.addAgent == nil || sd.space == nil || e.cuid == nil {
		return "", 0, storage
	}
	rem, ok := remoteOf(cand.Binding.Remote)
	if !ok {
		return "", 0, storage
	}
	pre, cancelPre := context.WithTimeout(parent, e.timeout)
	defer cancelPre()
	c, err := e.cuid(pre, id)
	if err != nil {
		return "", 0, err
	}
	// DQ-11 (D139): the Bridge's clone is refreshed before each new agent's copy, under the root's lock; when the refresh fails the copy is made from what is there and the answer says so
	if sd.refresh != nil {
		if age, rerr := sd.refresh(parent, filepath.Base(cand.Root), rem); rerr != nil {
			got.refreshFailed, got.staleAge = true, age
			var pe *projects.Error
			if errors.As(rerr, &pe) {
				log.Printf("workspace agents: %s: the clone was not refreshed before the copy of %s: %s", id, agent, pe.Reason)
			} else {
				log.Printf("workspace agents: %s: the clone was not refreshed before the copy of %s", id, agent)
			}
		}
	}
	sctx, cancel := context.WithTimeout(parent, e.seedTimeout)
	defer cancel()
	err = sd.addAgent(sctx, seed.AgentRequest{Dir: dir, Source: cand.Root, Remote: rem, ContainerUID: c, Agent: agent, Space: func() error {
		// its own context: the refresh above may have used up the one the questions before it had
		sc, cancelSpace := context.WithTimeout(parent, e.timeout)
		defer cancelSpace()
		return sd.space(sc, id)
	}})
	if err != nil {
		var se *seed.Error
		if !errors.As(err, &se) {
			log.Printf("workspace agents: %s: the copy of %s failed", id, agent)
			return "", 0, storage
		}
		log.Printf("workspace agents: %s: the copy of %s refused: %s", id, agent, se.Reason)
		switch se.Reason {
		case seed.ReasonAgentExists:
			return "", 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentExists}
		case seed.ReasonAgentBranch:
			return "", 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentBranch}
		}
		return "", 0, storage // no space, a failed clone, a failed grant: workspace_storage, nothing made
	}
	got.agentNew = true
	return agent, 2, nil
}

// catalogAgents is the list of a bound workspace's agents for list_catalog (ADR-022 A2 section 6): a layout 2 workspace's agents are the directories of its work/ that are repositories, a
// layout 1 workspace has the one agent `main` whose directory is /work. running says whether a run holds a slot in a container directory (docker.Provider.AgentRunning). A workspace whose
// layout or agents cannot be read lists none: the catalog never fails for it.
func (e *workspaceEnsurer) catalogAgents(running func(id workspace.ID, dir string) bool) func(rec workspace.Record) []mcp.CatalogAgent {
	return func(rec workspace.Record) []mcp.CatalogAgent {
		sd := e.seeder
		var asked, ran map[string]map[string]string
		if e.models != nil {
			asked, ran = e.models()
		}
		dir := filepath.Join(e.state, string(rec.ID))
		lay := 1
		if sd != nil && sd.layout2 && sd.layout != nil {
			l, err := sd.layout(dir)
			if err != nil {
				return nil
			}
			lay = l
		}
		if lay != 2 {
			return []mcp.CatalogAgent{{Name: "main", Directory: "/work", Running: running != nil && running(rec.ID, "/work")}}
		}
		if sd.agents == nil {
			return nil
		}
		names, err := sd.agents(dir)
		if err != nil {
			return nil
		}
		out := make([]mcp.CatalogAgent, 0, len(names))
		for _, n := range names {
			d := "/work/" + n
			out = append(out, mcp.CatalogAgent{Name: n, Directory: d, Running: running != nil && running(rec.ID, d), Model: asked[string(rec.ID)][n], ModelRan: ran[string(rec.ID)][n]})
		}
		return out
	}
}

// seedBeforeStart makes sure a project's workspace holds its repository before it is started (ADR-022 A1 section 5): the order is Create, seed, Start, and the container has never run
// while the seed writes. A root that is not a project's is not touched. A project's workspace that is already running and is not seeded is refused (the seed cannot be made once the
// container may have run); a seed that fails is refused with the existing storage word and its closed reason goes to the journal.
func (e *workspaceEnsurer) seedBeforeStart(parent context.Context, id workspace.ID, cand *wsbind.Candidate, st workspace.Status, agent string, got *ensured) (ran bool, err error) {
	if cand == nil {
		return false, nil // a root that is not a project's is never seeded
	}
	sd := e.seeder
	if sd == nil || sd.seed == nil || sd.neverStarted == nil || sd.seeded == nil {
		return false, &wsbind.Refusal{Reason: ReasonSeederNotWired}
	}
	src := cand.Root
	rem, ok := remoteOf(cand.Binding.Remote)
	if !ok {
		return false, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	}
	refused := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	dir := filepath.Join(e.state, string(id))
	done, err := sd.seeded(dir)
	if err != nil {
		log.Printf("workspace seed: the marker of %s is not readable (%v)", id, err)
		return false, refused
	}
	if done {
		return false, nil
	}
	if st == workspace.StatusRunning {
		log.Printf("workspace seed: %s runs and is not seeded (%s)", id, seed.ReasonStarted)
		return false, refused
	}
	pre, cancelPre := context.WithTimeout(parent, e.timeout) // the questions before the seed keep the ensure's own bound
	defer cancelPre()
	never, err := sd.neverStarted(pre, id)
	if err != nil {
		return false, err
	}
	if e.cuid == nil {
		return false, refused // no daemon user: the grant cannot name the container's user
	}
	c, err := e.cuid(pre, id)
	if err != nil {
		return false, err
	}
	// WP5: the Bridge's clone is refreshed now, before the FIRST seed and only when this call is going to seed (every refusal above has passed): under the project's root lock, so no second
	// seed or refresh of this project runs beside it. A refresh that did not happen never stops the workspace: it opens from the last state, and the call says so with the age.
	if sd.refresh != nil && never { // a container that may have run is not seeded (the seed refuses it), so its project is not fetched for it
		age, rerr := sd.refresh(parent, filepath.Base(src), rem)
		if rerr != nil {
			got.refreshFailed, got.staleAge = true, age
			var pe *projects.Error
			if errors.As(rerr, &pe) {
				log.Printf("workspace seed: %s: the clone was not refreshed: %s", id, pe.Reason)
			} else {
				log.Printf("workspace seed: %s: the clone was not refreshed", id)
			}
		}
	}
	// the proof is asked again after the copy and before the grant and the marker `done` (Request.Recheck): a start during the seed is seen
	recheck := func(rc context.Context) (bool, error) { return sd.neverStarted(rc, id) }
	sctx, cancelSeed := context.WithTimeout(parent, e.seedTimeout)
	defer cancelSeed()
	first := ""
	if sd.layout2 { // a workspace made now has the layout 2: its first agent is the one asked for, or `main`
		if first = agent; first == "" {
			first = "main" // D169 item 4: kept `main`; what depends on it is in ADR-022 A2 (the tests of the fakes, the real-Docker walks of rc.23 to rc.25, the branch cirak/<workspace>/main, Chat's texts)
		}
	}
	if err := sd.seed(sctx, seed.Request{Dir: dir, Source: src, Remote: rem, ContainerUID: c, NeverStarted: never, Recheck: recheck, Agent: first}); err != nil {
		var se *seed.Error
		if errors.As(err, &se) {
			log.Printf("workspace seed: %s refused: %s", id, se.Reason)
		} else {
			log.Printf("workspace seed: %s failed", id)
		}
		return true, refused
	}
	return true, nil
}

// remoteOf is the registry's remote ("org/repo", as Binding.Remote records it) as the seed takes it: two non-empty parts and nothing else. The binding was admitted against
// projects.remote_allow already (wsbind.Resolve); this only splits it.
func remoteOf(s string) (projects.Remote, bool) {
	org, repo, ok := strings.Cut(s, "/")
	if !ok || org == "" || repo == "" || strings.Contains(repo, "/") {
		return projects.Remote{}, false
	}
	return projects.Remote{Org: org, Repo: repo}, true
}

// seedStartGuard is wslife.Deps.StartGuard for a state directory (ADR-022 A1 WP2, D120): closed by default. A workspace whose record carries a binding (bound: the set is read now) is
// started by the lifecycle (a prompt's autostart, the console's Start, a wake) only when its seed marker says `done`: no marker, `copying`, an unreadable or unknown marker are all
// refused, and so is a bound set that cannot be read. A container that has run can no longer be seeded, and a workspace that was created and never seeded must not be the one that runs
// first (R1821-C P2-X). A workspace that is not bound keeps the older rule: `copying` or an unreadable marker refuse, no marker is not held. bound may be nil (no binding rules).
func seedStartGuard(stateDir string, bound func(context.Context) (map[workspace.ID]bool, error)) func(context.Context, workspace.ID) error {
	return func(ctx context.Context, id workspace.ID) error {
		if !workspace.ValidID(string(id)) {
			return errNotSeeded
		}
		var set map[workspace.ID]bool
		if bound != nil {
			var err error
			if set, err = bound(ctx); err != nil {
				return errNotSeeded
			}
		}
		st, err := seed.State(filepath.Join(stateDir, string(id)))
		if err != nil || st == "copying" {
			return errNotSeeded
		}
		if set[id] && st != "done" {
			return errNotSeeded
		}
		return nil
	}
}

var errNotSeeded = errors.New("the workspace is not seeded")

// RootOf maps a session directory inside a registered workspace's work directory back to the lifecycle root whose workspace it is: the caps of create_session count sessions by
// root, and a workspace session's directory is not under the root's path. Anything else (the claude directory, another prefix, an unknown workspace) is not a root's.
func (e *workspaceEnsurer) RootOf(dir string) (string, bool) {
	return e.rootOf(dir, func(id workspace.ID) (string, bool) {
		if e.binder == nil {
			return "", false
		}
		return e.binder.RootOfID(id)
	})
}

// RootResolver is RootOf with the bound workspaces read ONCE: the caps of create_session ask for every session of the listing, and a registry read per session was O(sessions x records)
// on the serialized create path (review #1831 P3-3). The read is bounded by ctx.
func (e *workspaceEnsurer) RootResolver(ctx context.Context) (func(dir string) (string, bool), error) {
	var bound map[workspace.ID]string
	if e.binder != nil {
		var err error
		if bound, err = e.binder.BoundRoots(ctx); err != nil {
			return nil, err
		}
	}
	return func(dir string) (string, bool) {
		return e.rootOf(dir, func(id workspace.ID) (string, bool) { r, ok := bound[id]; return r, ok })
	}, nil
}

func (e *workspaceEnsurer) rootOf(dir string, boundRoot func(workspace.ID) (string, bool)) (string, bool) {
	if dir == "" || filepath.Clean(dir) != dir || !strings.HasPrefix(dir, e.state+"/") {
		return "", false
	}
	parts := strings.SplitN(dir[len(e.state)+1:], "/", 3)
	if len(parts) < 2 || parts[1] != "work" {
		return "", false
	}
	root, ok := e.ids[workspace.ID(parts[0])]
	if !ok {
		root, ok = boundRoot(workspace.ID(parts[0]))
	}
	return root, ok
}

// makeSubdirBetween is a test seam: it runs between the check of a component and its open (a container that swaps the name in that window).
var makeSubdirBetween = func(part string) {}

// makeSubdir makes `<work>/<sub>` one component at a time inside an os.Root of the work directory: a name that is a link or not a directory is refused, and nothing is ever created
// outside work, whatever the container (which writes there) has planted. A new directory inherits the work directory's default list (W7-ACL, D103), so what the container's sub-uid
// makes inside is reached by the Bridge and the daemon; verify checks, on the open directory, that it did (no group, no setgid: nothing of the old layout is left). os.Root follows
// a RELATIVE link that stays inside work, so the Lstat check is what refuses one, and the directory opened is compared (device and inode) with the one checked: a name the
// container swaps for a link in between is refused (#1614 P3-2).
func makeSubdir(work, sub string, verify func(*os.File) error) error {
	root, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	cur := root
	for _, part := range strings.Split(sub, "/") {
		made := false
		fi, err := cur.Lstat(part)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := cur.Mkdir(part, 0o770); err != nil {
				return err
			}
			made = true
		case err != nil:
			return err
		case fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir():
			return errors.New("not a directory")
		}
		if fi == nil { // made just now: what is opened must be what was made
			if fi, err = cur.Lstat(part); err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
				return errors.New("not a directory")
			}
		}
		makeSubdirBetween(part)
		next, err := cur.OpenRoot(part)
		if err != nil {
			return err
		}
		if st, err := next.Stat("."); err != nil || !os.SameFile(st, fi) {
			next.Close()
			return errors.New("the directory changed while it was opened")
		}
		if made {
			d, err := next.Open(".")
			if err == nil {
				err = verify(d)
				d.Close()
			}
			if err != nil {
				next.Close()
				return err
			}
		}
		if cur != root {
			defer cur.Close()
		}
		cur = next
	}
	if cur != root {
		cur.Close()
	}
	return nil
}

// cleanSubdir accepts the empty string or a relative, clean path without a control character (the same shape create_session's subdirectory has).
func cleanSubdir(s string) bool {
	if s == "" {
		return true
	}
	if filepath.IsAbs(s) || filepath.Clean(s) != s || s == "." || s == ".." || strings.HasPrefix(s, "../") || strings.ContainsAny(s, "\x00\n\r") {
		return false
	}
	return true
}

// createWorkspaces is the ensurer as create_session sees it (mcp.WorkspaceSessions): the workspace ID as text, and a refusal of the provider as a closed reason (the daemon's own
// text never reaches a client). Wired in main through the lifecycle wiring (WIRE-1e-2, lifecycleWiring.setWorkspaces).
type createWorkspaces struct{ e *workspaceEnsurer }

func (c createWorkspaces) WorkDir(ctx context.Context, root, subdir string) (string, string, error) {
	dir, id, err := c.e.WorkDir(ctx, root, subdir)
	if err != nil {
		return "", "", c.refusal(err)
	}
	return dir, string(id), nil
}

func (c createWorkspaces) refusal(err error) error {
	var full *workspacesFull
	if errors.As(err, &full) {
		return &mcp.WorkspaceError{Reason: ReasonWorkspacesFull, Limit: full.limit, Names: full.names, Err: err}
	}
	var mf *mainFirst
	if errors.As(err, &mf) {
		return &mcp.WorkspaceError{Reason: ReasonMainFirst, Names: mf.names, Err: err}
	}
	var rf *wsbind.Refusal
	if errors.As(err, &rf) {
		return &mcp.WorkspaceError{Reason: rf.Reason, Err: err}
	}
	var oc *workspace.OverCeiling
	if errors.As(err, &oc) {
		return &mcp.WorkspaceError{Reason: mcp.ReasonOverCeiling, Over: &mcp.Over{Field: oc.Field, Want: oc.Want, Ceiling: oc.Ceiling, MemoryMiB: oc.MemoryMiB}, Err: err}
	}
	var we *workspace.Error
	if errors.As(err, &we) {
		return &mcp.WorkspaceError{Reason: we.Reason, Detail: we.Detail, Err: err}
	}
	return err
}

// ProjectWorkDir is WorkDir for a project's workspace and says what the Chat answer says of it (mcp.ProjectWorkspaces). Nothing is seeded before WP2, so Seeded is false and no
// branch is told; a push needs a seeded repository, so CanPush is false too.
func (c createWorkspaces) ProjectWorkDir(ctx context.Context, root, subdir string) (string, string, mcp.WorkspaceView, error) {
	return c.ProjectAgentWorkDir(ctx, root, "", subdir)
}

// ProjectAgentWorkDir is ProjectWorkDir for the session of an agent (mcp.ProjectAgentWorkspaces, ADR-022 A2 slice 3): the agent asked for, or a new one.
func (c createWorkspaces) ProjectAgentWorkDir(ctx context.Context, root, agent, subdir string) (string, string, mcp.WorkspaceView, error) {
	return c.ProjectNamedWorkDir(ctx, root, "", agent, subdir)
}

// ProjectNamedWorkDir is ProjectAgentWorkDir in the workspace of the name `name` of the project (mcp.ProjectNamedWorkspaces, ADR-022 A2 slice 2): empty is `main`.
func (c createWorkspaces) ProjectNamedWorkDir(ctx context.Context, root, name, agent, subdir string) (string, string, mcp.WorkspaceView, error) {
	dir, id, got, err := c.e.workDirNamed(ctx, root, name, agent, subdir)
	if err != nil {
		return "", "", mcp.WorkspaceView{}, c.refusal(err)
	}
	// Seeded is what the marker says NOW (never assumed from the call having returned): `done`. The branch is the one the seed's clone has, read from the new .git/HEAD; the container
	// user owns that file, so it is read through os.Root, at most 256 bytes, only as `ref: refs/heads/<name>`, and mcp.SafeBranch still checks it before it is told. CanPush stays false:
	// a push needs a login in the profile, which nothing here reads (DQ of #1835): a seeded workspace says nothing of a login (#2775), an untrusted one `untrusted_template`.
	v := mcp.WorkspaceView{State: string(got.status), Created: got.created, Reason: "not_seeded", RefreshFailed: got.refreshFailed, RepoAgeSeconds: int64(got.staleAge / time.Second),
		Name: workspace.Binding{Workspace: name}.Name(), ToolProblems: strings.Join(got.toolProblems, "\n"), ResourcesKept: got.sizeKept}
	if got.sizeFrom != "" {
		v.Resources, v.ResourcesFrom = mcp.Resources{MemoryMiB: got.size.MemoryMiB, CPUs: got.size.CPUs, Agents: got.sizeRuns, DiskGiB: got.size.DiskGiB}, got.sizeFrom
	}
	if f := c.e.publishReady; f != nil {
		v.CanPublish = f(ctx, filepath.Base(root)) // the project's name is the last element of the root the Bridge built (ProjectRoot)
	}
	if f := c.e.publishWhys; f != nil {
		v.PublishWhys = mcp.EncodePublishReasons(f(ctx, filepath.Base(root)))
	}
	if sd := c.e.seeder; sd != nil && sd.seeded != nil {
		state := filepath.Join(c.e.state, string(id))
		if ok, err := sd.seeded(state); err == nil && ok {
			v.Seeded, v.Reason = true, "" // a push by the agent is not how a branch leaves: publish_branch is (can_publish and publish_why say what stops it), so no login is named any more (#2775)
			agent := ""                   // layout 1: the repository is work/ itself
			if got.layout == 2 {
				agent = got.agent // layout 2: the agent's repository is work/<agent>, and its branch is cirak/<agent>
			}
			v.Branch = agentBranch(filepath.Join(state, "work"), agent)
			if workspace.IsUntrusted(got.template) {
				v.Reason = "untrusted_template"
			}
		}
	}
	if got.layout == 2 {
		v.Agent = got.agent
		v.Dir = "/work/" + got.agent
	} else if got.layout == 1 {
		v.Dir = "/work"
	}
	if job := mcp.ShortJobFrom(ctx); job != "" && (got.layout == 1 || got.layout == 2) { // LIVE-1 (#3001, D245 item 8): the job in a few words is kept with the agent
		who := "main"
		if got.layout == 2 {
			who = got.agent
		}
		if c.e.setShortJob != nil {
			if err := c.e.setShortJob(ctx, string(id), who, job); err != nil {
				log.Printf("short job: not kept for %s", id)
			}
		}
	}
	if v.Dir != "" && subdir != "" {
		v.Dir += "/" + subdir
	}
	return dir, string(id), v, nil
}

// ProjectOpenCodeAgent makes a NEW workspace of the project for a NEW OpenCode agent (mcp.OpenCodeAgentWorkspaces, OC-C2, D266 (c)): its name is a craft of the list, free among the project's
// workspaces, and it is the workspace's name AND its first agent's name (the seed makes that agent). A project with no live main, or at its number of workspaces, is refused as for any further name
// (the words say where the number is set). A workspace that already existed under the chosen name is never taken: one OpenCode agent for each container.
func (c createWorkspaces) ProjectOpenCodeAgent(ctx context.Context, root, subdir, resume string) (string, string, mcp.WorkspaceView, error) {
	e := c.e
	if e.openCode == nil {
		return "", "", mcp.WorkspaceView{}, &mcp.WorkspaceError{Reason: "workspace_opencode_not_wired", Err: errEnsureRefused}
	}
	cctx, cancel := context.WithTimeout(ctx, e.timeout)
	list, err := e.p.List(cctx)
	cancel()
	if err != nil {
		return "", "", mcp.WorkspaceView{}, c.refusal(err)
	}
	if resume != "" { // the workspace a failed create of this key made and stopped (FIX-3248): the same one, started again, never another
		live := false
		for _, w := range list {
			if w.Root == root && w.Status != workspace.StatusDeleted && w.Binding.Workspace == resume && resume != workspace.MainWorkspace && seed.ValidAgent(resume) {
				live = true
			}
		}
		if !live {
			return "", "", mcp.WorkspaceView{}, &mcp.WorkspaceError{Reason: "workspace_agent_layout", Err: errEnsureRefused}
		}
		_, id, v, err := c.ProjectNamedWorkDir(ctx, root, resume, resume, subdir)
		if err != nil {
			return "", "", mcp.WorkspaceView{}, err
		}
		if v.Created || v.Agent != resume || v.Name != resume {
			return "", "", mcp.WorkspaceView{}, &mcp.WorkspaceError{Reason: "workspace_agent_layout", Err: errEnsureRefused}
		}
		return resume, id, v, nil
	}
	// the name is chosen and RESERVED under the lock, and only then is the workspace built (it takes minutes: a seed): another create in the meantime takes another name (FIX-3248 P3-3)
	e.ocMu.Lock()
	name := pickOpenCodeAgentName(list, root, mcp.AgentWords(ctx), e.ocReserved)
	if name != "" {
		if e.ocReserved == nil {
			e.ocReserved = map[string]bool{}
		}
		e.ocReserved[name] = true
	}
	e.ocMu.Unlock()
	if name == "" {
		return "", "", mcp.WorkspaceView{}, &mcp.WorkspaceError{Reason: "workspace_names_full", Err: errEnsureRefused}
	}
	release := func() { e.ocMu.Lock(); delete(e.ocReserved, name); e.ocMu.Unlock() } // only a name that was NOT made is given back: a made one stays reserved (another create may hold a list from before it existed)
	_, id, v, err := c.ProjectNamedWorkDir(ctx, root, name, name, subdir)
	if err != nil {
		release()
		return "", "", mcp.WorkspaceView{}, err
	}
	if !v.Created || v.Agent != name || v.Name != name {
		// not a workspace made for this agent now (it existed, or the seed made another agent): never shared with it
		release()
		return "", "", mcp.WorkspaceView{}, &mcp.WorkspaceError{Reason: "workspace_agent_layout", Err: errEnsureRefused}
	}
	return name, id, v, nil
}

// StopOpenCodeAgent stops the workspace of an agent whose create failed before the native create (mcp.OpenCodeAgentWorkspaces): nothing of a failed try keeps running.
func (c createWorkspaces) StopOpenCodeAgent(ctx context.Context, wsID string) error {
	if c.e.stop == nil {
		return &mcp.WorkspaceError{Reason: "workspace_opencode_not_wired", Err: errEnsureRefused}
	}
	return c.e.stop(ctx, workspace.ID(wsID))
}

// pickOpenCodeAgentName is a craft of the list by the plain words of the title, not the name of any live workspace of the project (its root), `main` included; "" when the list is used up.
func pickOpenCodeAgentName(list []workspace.Workspace, root string, words []string, reserved map[string]bool) string {
	taken := map[string]bool{"main": true}
	for n := range reserved { // a name another create has reserved and not yet made
		taken[n] = true
	}
	for _, w := range list {
		if w.Root == root && w.Status != workspace.StatusDeleted {
			taken[w.Binding.Name()] = true
		}
	}
	return crafts.Pick(words, func(n string) bool { return taken[n] })
}

// OpenCodeClient is the client of the workspace's OpenCode (mcp.OpenCodeAgentWorkspaces): the provider's endpoint (a Unix socket and a credential file; the Bridge reads the password of its own
// workspace here, it is never logged or told), and the server is given up to openCodeReady to answer (it starts with the container).
func (c createWorkspaces) OpenCodeClient(ctx context.Context, wsID string) (*opencode.Client, error) {
	e := c.e
	if e.openCode == nil {
		return nil, &mcp.WorkspaceError{Reason: "workspace_opencode_not_wired", Err: errEnsureRefused}
	}
	ep, err := e.openCode(ctx, workspace.ID(wsID))
	if err != nil {
		return nil, c.refusal(err)
	}
	cl, err := openCodeClientOf(ep)
	if err != nil {
		return nil, &mcp.WorkspaceError{Reason: "workspace_opencode_not_wired", Err: err}
	}
	deadline := time.Now().Add(openCodeReady)
	for {
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, err := cl.List(rctx)
		cancel()
		if err == nil {
			return cl, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return nil, &mcp.WorkspaceError{Reason: "workspace_unavailable", Err: err}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(openCodeReadyStep):
		}
	}
}

// openCodeReady is how long the server of a new workspace's OpenCode is waited for; openCodeReadyStep the time between two looks.
var (
	openCodeReady     = 60 * time.Second
	openCodeReadyStep = time.Second
)

// openCodeClientOf builds the client of an endpoint of the provider: `unix://<socket>` and a credential file (the password, one line). Anything else is refused.
func openCodeClientOf(ep workspace.Endpoint) (*opencode.Client, error) {
	sock, ok := strings.CutPrefix(ep.URL, "unix://")
	if !ok || ep.Credential == "" {
		return nil, errors.New("the endpoint is not a unix socket with a credential")
	}
	b, err := os.ReadFile(ep.Credential)
	if err != nil {
		return nil, errors.New("the credential of the workspace's OpenCode cannot be read")
	}
	return opencode.NewUnix(sock, "opencode", strings.TrimSpace(string(b)))
}

var (
	_ mcp.ProjectAgentWorkspaces  = createWorkspaces{}
	_ mcp.OpenCodeAgentWorkspaces = createWorkspaces{}
	_ mcp.ProjectNamedWorkspaces  = createWorkspaces{}
)

// seededBranch is the branch name of the repository in work/ (`ref: refs/heads/<name>` in .git/HEAD), or "" when it is not one (a detached HEAD, a file of another shape, any error). The
// work directory is the container user's, so what is in it is data, and the container may have put anything there after its first start: it is opened through os.Root (nothing leaves
// work/), `.git` must be a real directory and `.git/HEAD` not a link by `Lstat` (a link is refused; `os.Root` would follow one inside work/), then it is opened without following a link and without blocking (a FIFO opens at once and is then refused, review #1883
// P2-1), and only a regular file is read, to at most 256 bytes, for its one shape. Whatever else is there is "no branch", never an error and never a wait.
func seededBranch(work string) string {
	r, err := os.OpenRoot(work)
	if err != nil {
		return ""
	}
	defer r.Close()
	return branchOfRoot(r)
}

// agentBranch is the branch of the repository work/<agent> (agent "": work/ itself), read with the agent's directory opened THROUGH a root of work/ (no link followed, the directory must
// be a real one): between the listing of the agents and the read, a container that can write work/ must not be able to point the name at another tree (review #2076 P3-2).
func agentBranch(work, agent string) string {
	if agent == "" {
		return seededBranch(work)
	}
	r, err := os.OpenRoot(work)
	if err != nil {
		return ""
	}
	defer r.Close()
	if fi, err := r.Lstat(agent); err != nil || !fi.IsDir() {
		return ""
	}
	sub, err := r.OpenRoot(agent)
	if err != nil {
		return ""
	}
	defer sub.Close()
	return branchOfRoot(sub)
}

// branchOfRoot is the branch of the repository whose work tree is r.
func branchOfRoot(r *os.Root) string {
	if st, err := r.Lstat(".git"); err != nil || !st.IsDir() {
		return ""
	}
	if st, err := r.Lstat(".git/HEAD"); err != nil || st.Mode()&os.ModeSymlink != 0 { // os.Root follows a link inside work/ by itself, so the link is refused here, not by O_NOFOLLOW alone
		return ""
	}
	f, err := r.OpenFile(".git/HEAD", os.O_RDONLY|noFollowNonBlock, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	buf := make([]byte, 256)
	n, _ := io.ReadFull(f, buf)
	line := strings.TrimSuffix(string(buf[:n]), "\n")
	name, ok := strings.CutPrefix(line, "ref: refs/heads/")
	if !ok || name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return ""
	}
	return name
}

func (c createWorkspaces) RootOf(dir string) (string, bool) { return c.e.RootOf(dir) }

func (c createWorkspaces) RootResolver(ctx context.Context) (func(string) (string, bool), error) {
	return c.e.RootResolver(ctx)
}

var _ mcp.WorkspaceSessions = createWorkspaces{}

// personStored is the owner a record of this request names (ADR-044 P2): the person of the context, and nothing for the fixed owner or for a context that names none.
func personStored(ctx context.Context) string {
	if p, ok := access.PersonFrom(ctx); ok {
		return owner.Stored(p)
	}
	return ""
}
