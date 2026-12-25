package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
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
	// seeder puts a project's repository into a new workspace's work directory before its first start (ADR-022 A1 WP2). Nil: no workspace is seeded, which is every workspace until
	// WP1's binding says which root is a project's.
	seeder *workspaceSeeder
}

// workspaceSeeder is the seam of WP2: "seed this workspace from this project directory". source says whether a root is a project's clone (WP1 supplies it; nothing does yet);
// seed is seed.Seeder.Seed; neverStarted is docker.Provider.NeverStarted; seeded is seed.Seeded.
type workspaceSeeder struct {
	source       func(root string) (src string, rem projects.Remote, ok bool)
	seed         func(ctx context.Context, req seed.Request) error
	neverStarted func(ctx context.Context, id workspace.ID) (bool, error)
	seeded       func(dir string) (bool, error)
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
		ids[workspaceIDFor(bridgeID, k)] = k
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

var errEnsureRefused = &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}

// The subdirectory's depth against the root's max_depth is NOT checked here: create_session checks it first (internal/mcp/create.go), and the call from create_session to this
// ensurer (WIRE-1e) must keep that order or pass MaxDepth (review #1539 P3-3).
//
// WorkDir makes sure the root's workspace exists and runs, and returns the host path of the session directory in it, with the workspace ID. The workspace is found in the
// provider's own list first (a lost answer never makes a second one) and created only when it is not there; a stopped one is started.
func (e *workspaceEnsurer) WorkDir(ctx context.Context, root, subdir string) (string, workspace.ID, error) {
	tpl, ok := e.roots[root]
	if !ok || !filepath.IsAbs(root) || filepath.Clean(root) != root || !cleanSubdir(subdir) {
		return "", "", errEnsureRefused
	}
	id := workspaceIDFor(e.bridge, root)
	l := e.locks[root]
	select {
	case l <- struct{}{}:
		defer func() { <-l }()
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, e.timeout)
	defer cancel()
	list, err := e.p.List(ctx)
	if err != nil {
		return "", "", err
	}
	var have *workspace.Workspace
	for i := range list {
		if list[i].ID == id {
			have = &list[i]
		}
	}
	if have != nil && (have.Root != root || have.Template != tpl) {
		// the fixed ID names this root's workspace; another root or template under it is not this workspace's: fail closed, never started or used (review #1539 P3-2)
		return "", "", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSpecConflict}
	}
	if have == nil {
		w, err := e.p.Create(ctx, workspace.Spec{ID: id, Root: root, Template: tpl})
		if err != nil {
			return "", "", withReasonWords(err)
		}
		have = &w
	}
	// the seed has a bound of its own (Seeder.Timeout, ten minutes by default): a copy may take longer than the ensure's two minutes, and what follows it gets a fresh bound
	ran, err := e.seedBeforeStart(parent, id, root, have.Status)
	if err != nil {
		return "", "", err
	}
	if ran {
		var c2 context.CancelFunc
		ctx, c2 = context.WithTimeout(parent, e.timeout)
		defer c2()
	}
	if have.Status != workspace.StatusRunning {
		if err := e.p.Start(ctx, id); err != nil {
			return "", "", err
		}
	}
	work := filepath.Join(e.state, string(id), "work")
	dir := work
	if subdir != "" {
		dir += "/" + subdir
		var want docker.ACL
		if e.cuid != nil {
			c, err := e.cuid(ctx, id)
			if err != nil {
				return "", "", err
			}
			want = docker.WorkDefaultACL(e.bridgeUID, c)
		}
		if err := e.mkSub(work, subdir, want); err != nil {
			return "", "", &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		}
	}
	return dir, id, nil
}

// seedBeforeStart makes sure a project's workspace holds its repository before it is started (ADR-022 A1 section 5): the order is Create, seed, Start, and the container has never run
// while the seed writes. A root that is not a project's is not touched. A project's workspace that is already running and is not seeded is refused (the seed cannot be made once the
// container may have run); a seed that fails is refused with the existing storage word and its closed reason goes to the journal.
func (e *workspaceEnsurer) seedBeforeStart(parent context.Context, id workspace.ID, root string, st workspace.Status) (ran bool, err error) {
	sd := e.seeder
	if sd == nil || sd.source == nil {
		return false, nil
	}
	src, rem, ok := sd.source(root)
	if !ok {
		return false, nil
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

// seedStartGuard is wslife.Deps.StartGuard for a state directory: a workspace whose seed marker says `copying` (a seed is running, or crashed and not yet repeated), or whose marker cannot
// be read, is not started by the lifecycle (a prompt's autostart, the console's Start): a container that has run can no longer be seeded (ADR-022 A1 WP2; R1821-C P2-1, R1820-E P2-1).
// A workspace with no marker or with `done` is not held. WHICH workspace is a project's and has no marker YET (created, not yet seeded) is WP1's data (#1825): until it supplies it, only
// the seed's own ensure starts a workspace between its create and its seed, and the seed asks again before it grants (Request.Recheck).
func seedStartGuard(stateDir string) func(context.Context, workspace.ID) error {
	return func(_ context.Context, id workspace.ID) error {
		if !workspace.ValidID(string(id)) {
			return errNotSeeded
		}
		st, err := seed.State(filepath.Join(stateDir, string(id)))
		if err != nil || st == "copying" {
			return errNotSeeded
		}
		return nil
	}
}

var errNotSeeded = errors.New("the workspace is not seeded")

// RootOf maps a session directory inside a registered workspace's work directory back to the lifecycle root whose workspace it is: the caps of create_session count sessions by
// root, and a workspace session's directory is not under the root's path. Anything else (the claude directory, another prefix, an unknown workspace) is not a root's.
func (e *workspaceEnsurer) RootOf(dir string) (string, bool) {
	if dir == "" || filepath.Clean(dir) != dir || !strings.HasPrefix(dir, e.state+"/") {
		return "", false
	}
	parts := strings.SplitN(dir[len(e.state)+1:], "/", 3)
	if len(parts) < 2 || parts[1] != "work" {
		return "", false
	}
	root, ok := e.ids[workspace.ID(parts[0])]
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
		var we *workspace.Error
		if errors.As(err, &we) {
			return "", "", &mcp.WorkspaceError{Reason: we.Reason, Err: err}
		}
		return "", "", err
	}
	return dir, string(id), nil
}

func (c createWorkspaces) RootOf(dir string) (string, bool) { return c.e.RootOf(dir) }

var _ mcp.WorkspaceSessions = createWorkspaces{}
