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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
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
	p      workspaceCreator
	bridge string
	state  string
	roots  map[string]string // templated lifecycle root path -> template name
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
	tools func(ctx context.Context, id workspace.ID) (docker.ToolsReport, error)
	// ADR-022 A1 WP1: the workspaces of cloned projects. binder nil: none is admitted. The workspace of a project is made like a templated root's, under the same fixed ID rule, with the
	// binding in its Spec; its lock is made on first use (the set of projects is not fixed).
	binder       projectBinder
	bindTemplate string // workspace.default_template; "" refuses a new binding (workspace_not_bound)
	maxProjects  int    // projects.max_projects: no more live bound workspaces than this (0: no extra bound)
	bindAudit    func(ctx context.Context, project, template, origin string) error
	bindOrigin   string // who asks, for the `workspace_bind` line: `chat` or `console`, set by the wiring that owns the ensurer (review #1832 P3-5)
	dynMu        sync.Mutex
	dynLocks     map[string]chan struct{}
}

// workspaceSeeder is the seam of WP2: "seed this workspace from this project's clone". The source is not a field: it is the admitted binding (wsbind.Candidate: the clone's root and the
// registry's remote, decided again under the root's lock), so no second answer can name another directory (JOIN-SEED, review #1847 P3-J1). seed is seed.Seeder.Seed; neverStarted is
// docker.Provider.NeverStarted; seeded is seed.Seeded.
type workspaceSeeder struct {
	seed         func(ctx context.Context, req seed.Request) error
	neverStarted func(ctx context.Context, id workspace.ID) (bool, error)
	seeded       func(dir string) (bool, error)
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

// setSeeder gives the ensurer the seeder of the process (ADR-022 A1 WP2; main wires it with the binding rules). It is not a switch: whether a bound workspace may be made is derived
// from what the seeder really has (seederWired).
func (e *workspaceEnsurer) setSeeder(sd *workspaceSeeder) { e.seeder = sd }

// useTools wires the first-open installer (TOOLCHAIN-3).
func (e *workspaceEnsurer) useTools(f func(ctx context.Context, id workspace.ID) (docker.ToolsReport, error)) {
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

// currentWorkspaceID is the ID of the root's workspace now: the first generation whose record is not a tombstone, or, when every earlier generation is a tombstone, the next one
// that has no record. ok is false when all maxGenerations generations are tombstones.
func currentWorkspaceID(bridgeID, root string, list []workspace.Workspace) (workspace.ID, bool) {
	byID := make(map[workspace.ID]workspace.Status, len(list))
	for _, w := range list {
		byID[w.ID] = w.Status
	}
	for g := 1; g <= maxGenerations; g++ {
		id := workspaceIDForGen(bridgeID, root, g)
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
}

func (e *workspaceEnsurer) workDir(ctx context.Context, root, subdir string) (string, workspace.ID, ensured, error) {
	var got ensured
	tpl, ok := e.roots[root]
	bound := false
	if !ok && e.isBoundRoot(root) {
		ok, bound = true, true
	}
	if !ok || !filepath.IsAbs(root) || filepath.Clean(root) != root || !cleanSubdir(subdir) {
		return "", "", got, errEnsureRefused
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
	id, found := currentWorkspaceID(e.bridge, root, list)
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
		name, _ := e.binder.NameOf(root)
		var err error
		if cand, err = e.binder.Resolve(name); err != nil {
			return "", "", got, err
		}
		if have != nil {
			tpl = have.Template
		} else if tpl = e.bindTemplate; tpl == "" {
			return "", "", got, &wsbind.Refusal{Reason: ReasonNotBound}
		}
		if !e.seederWired() { // new or existing: a bound workspace is served only where its seed can be checked and, when it is not done, made
			return "", "", got, &wsbind.Refusal{Reason: ReasonSeederNotWired}
		}
		if have == nil {
			n := 0
			for i := range list {
				if list[i].Binding.Bound() && list[i].Status != workspace.StatusDeleted {
					n++
				}
			}
			if n >= e.maxProjects {
				return "", "", got, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonQuota}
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
		w, err := e.p.Create(ctx, workspace.Spec{ID: id, Root: root, Template: tpl, Binding: cand.Binding})
		if err != nil {
			return "", "", got, withReasonWords(err)
		}
		have = &w
		got.created = true
	}
	// the seed has a bound of its own (Seeder.Timeout, ten minutes by default): a copy may take longer than the ensure's two minutes, and what follows it gets a fresh bound
	var seedCand *wsbind.Candidate
	if bound {
		seedCand = &cand
	}
	ran, err := e.seedBeforeStart(parent, id, seedCand, have.Status, &got)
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
		if err := e.p.Start(ctx, id); err != nil {
			return "", "", got, err
		}
		got.status = workspace.StatusRunning
		started = true
	}
	if started && e.tools != nil && !workspace.IsUntrusted(have.Template) {
		// TOOLCHAIN-3: this call started the container, so this is an open: the installer runs now, before the call returns and so before the first prompt is answered. A project that asks for
		// nothing the image lacks makes no request and costs one exec. A failure never refuses the open; it is told as a sentence.
		tctx, ctools := context.WithTimeout(parent, toolsEnsureTimeout)
		rep, terr := e.tools(tctx, id)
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
	work := filepath.Join(e.state, string(id), "work")
	dir := work
	if subdir != "" {
		dir += "/" + subdir
		var want docker.ACL
		if e.cuid != nil {
			c, err := e.cuid(ctx, id)
			if err != nil {
				return "", "", got, err
			}
			want = docker.WorkDefaultACL(e.bridgeUID, c)
		}
		if err := e.mkSub(work, subdir, want); err != nil {
			return "", "", got, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		}
	}
	return dir, id, got, nil
}

// seedBeforeStart makes sure a project's workspace holds its repository before it is started (ADR-022 A1 section 5): the order is Create, seed, Start, and the container has never run
// while the seed writes. A root that is not a project's is not touched. A project's workspace that is already running and is not seeded is refused (the seed cannot be made once the
// container may have run); a seed that fails is refused with the existing storage word and its closed reason goes to the journal.
func (e *workspaceEnsurer) seedBeforeStart(parent context.Context, id workspace.ID, cand *wsbind.Candidate, st workspace.Status, got *ensured) (ran bool, err error) {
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
	if err := sd.seed(sctx, seed.Request{Dir: dir, Source: src, Remote: rem, ContainerUID: c, NeverStarted: never, Recheck: recheck}); err != nil {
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
	var rf *wsbind.Refusal
	if errors.As(err, &rf) {
		return &mcp.WorkspaceError{Reason: rf.Reason, Err: err}
	}
	var we *workspace.Error
	if errors.As(err, &we) {
		return &mcp.WorkspaceError{Reason: we.Reason, Err: err}
	}
	return err
}

// ProjectWorkDir is WorkDir for a project's workspace and says what the Chat answer says of it (mcp.ProjectWorkspaces). Nothing is seeded before WP2, so Seeded is false and no
// branch is told; a push needs a seeded repository, so CanPush is false too.
func (c createWorkspaces) ProjectWorkDir(ctx context.Context, root, subdir string) (string, string, mcp.WorkspaceView, error) {
	dir, id, got, err := c.e.workDir(ctx, root, subdir)
	if err != nil {
		return "", "", mcp.WorkspaceView{}, c.refusal(err)
	}
	// Seeded is what the marker says NOW (never assumed from the call having returned): `done`. The branch is the one the seed's clone has, read from the new .git/HEAD; the container
	// user owns that file, so it is read through os.Root, at most 256 bytes, only as `ref: refs/heads/<name>`, and mcp.SafeBranch still checks it before it is told. CanPush stays false:
	// a push needs a login in the profile, which nothing here reads (DQ of #1835): a seeded workspace says `no_github_login`, an untrusted one `untrusted_template`.
	v := mcp.WorkspaceView{State: string(got.status), Created: got.created, Reason: "not_seeded", RefreshFailed: got.refreshFailed, RepoAgeSeconds: int64(got.staleAge / time.Second), ToolProblems: strings.Join(got.toolProblems, "\n")}
	if sd := c.e.seeder; sd != nil && sd.seeded != nil {
		state := filepath.Join(c.e.state, string(id))
		if ok, err := sd.seeded(state); err == nil && ok {
			v.Seeded, v.Reason = true, "no_github_login" // nothing reads a profile login yet: a seeded workspace cannot push
			v.Branch = seededBranch(filepath.Join(state, "work"))
			if workspace.IsUntrusted(got.template) {
				v.Reason = "untrusted_template"
			}
		}
	}
	return dir, string(id), v, nil
}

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
