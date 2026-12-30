package claudewire

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// WIRE-1d (task #1584, D97 item 1): the Claude sessions of a Docker workspace. Each registered workspace has its own Discovery, rooted at its work directory and reading only its own
// Claude configuration directory (`<state_dir>/<id>/claude`), next to the host discovery. The rule is fixed: a session is admitted only when its directory is the workspace's work
// directory or below, for a workspace the registry names; the allowed-root set of the host never grows at runtime, and the worker machinery is not used. A session id that two
// sources answer is refused, never guessed. The container user can write both directories, so everything in them is untrusted: the discovery's names-only resolution and its lstat chain
// (links, devices, a directory that is not the one the name resolves to) apply as they do to the host's own tree.

// WorkspaceDir is one registered workspace's directories: `<state_dir>/<ID>/work` and `<state_dir>/<ID>/claude`.
type WorkspaceDir struct {
	ID           string
	Work, Claude string
	// Root is the lifecycle root of the workspace's record (D101 item 1): a session directory under Work is checked by the Policy as Root plus its path below Work. Empty
	// (or not absolute and clean): no directory of the workspace is ever allowed.
	Root string
	// Project is the registry name of the project this workspace is bound to (ADR-022 A1), "" for the workspace of a configured templated root. For a bound workspace Root is
	// `<projects.clone_root>/<Project>`, operator configuration that a client is never told (task #1882): ClientDir answers the relative path below the project instead.
	Project string
	// Workspace is the workspace's name in its project (ADR-022 A2 3.1), "" for `main`; Layout is the workspace's layout (1: work/ is the project's clone and its one agent `main`;
	// 2: work/<agent> is each agent's clone), 0 when it could not be read. Both only matter for a bound workspace: they are what ClientPlace tells (SHOW-PROJ, D138).
	Workspace string
	Layout    int
	// Remote is set for a workspace whose directories are not on the Bridge's host (K8S-7b, Kubernetes: they are in its claim). Work and Claude keep their fixed shape and are the
	// paths the Remote answers for; nothing of the host's tree is read for this workspace. nil: the host's directories, as before.
	Remote RemoteDir
}

// RemoteDir is the way to a remote workspace's directories (K8S-7b). Tree is one snapshot of both, taken for one call (a discovery, or the recheck of one tail) and answering under
// the WorkspaceDir's own Work and Claude paths; Tail opens one transcript through the same way. Both only read. ErrWorkspaceStopped (wrapped or not) says the workspace does not run,
// so there is nothing to read now: nothing is started to read it (D207).
type RemoteDir interface {
	Tree(ctx context.Context) (claudecode.TreeFS, error)
	Tail(ctx context.Context) claudecode.TailFS
}

// ErrWorkspaceStopped is a remote workspace that does not run: its history is read when it is started (D207).
var ErrWorkspaceStopped = errors.New("claude: the workspace is stopped; its history is read when it is started")

// WorkspaceSource lists the registered workspaces on every call (nothing is remembered between calls: a removed workspace admits nothing from the next call on).
type WorkspaceSource func(ctx context.Context) ([]WorkspaceDir, error)

// SetWorkspaces installs the registry's view; nil (never set) leaves the host discovery exactly as it was.
func (h *Harness) SetWorkspaces(src WorkspaceSource) {
	if h != nil {
		h.wsrc.Store(src)
	}
}

func (h *Harness) workspaceSource() WorkspaceSource {
	if h == nil {
		return nil
	}
	f, _ := h.wsrc.Load().(WorkspaceSource)
	return f
}

// errWorkspaces is the closed failure of a registry that cannot be read or holds a directory that is not the fixed shape: it is not a plain refusal (ErrNotAdmitted), so a caller
// never takes it for "no such session", and it never carries a path.
var errWorkspaces = errors.New("claude: the workspaces of this Bridge could not be read")

var errDuplicate = &claudecode.Refusal{Reason: "the session id is answered by more than one source"}

// containerWork is where a workspace's work directory is bound in its container (ADR-038 U3; docker.containerWork): the CLI's cwd, and so the start of every project name it writes.
const containerWork = "/work"

var wsIDPattern = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)

func cleanAbs(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p }

// valid is the fixed shape: both directories absolute and clean, siblings named work and claude under a directory named after the workspace.
func (w WorkspaceDir) valid() bool {
	return wsIDPattern.MatchString(w.ID) && cleanAbs(w.Work) && cleanAbs(w.Claude) &&
		filepath.Base(w.Work) == "work" && filepath.Base(w.Claude) == "claude" &&
		filepath.Dir(w.Work) == filepath.Dir(w.Claude) && filepath.Base(filepath.Dir(w.Work)) == w.ID
}

// wsDisc is one registered workspace's Discovery with its id.
type wsDisc struct {
	id string
	d  *claudecode.Discovery
}

// The closed reasons a workspace is left out of an answer (WIRE-1g, D101 item 4): never a path or any text from inside the container.
const (
	wsReasonBudget     = "budget"     // the workspace's own call budget (entries, time) was exceeded
	wsReasonUnreadable = "unreadable" // its store is a link or not a directory, or it could not be read
	wsReasonMalformed  = "malformed"  // its registry entry is not the fixed shape
	wsReasonDuplicate  = "duplicate"  // it answers a session id that the host or another workspace answers
	wsReasonStopped    = "stopped"    // a remote workspace that does not run (K8S-7b, D207): its history is read when it is started
	wsLogWindow        = 5 * time.Minute
)

// wsRound collects what one call learned about each workspace; apply publishes it.
type wsRound struct {
	seen map[string]bool
	prob map[string]string
}

func newWsRound() *wsRound { return &wsRound{seen: map[string]bool{}, prob: map[string]string{}} }

// fail records a reason for a workspace; the first reason of a call stays.
func (w *wsRound) fail(id, reason string) {
	w.seen[id] = true
	if _, ok := w.prob[id]; !ok {
		w.prob[id] = reason
	}
}

func (w *wsRound) ok(id string) { w.seen[id] = true }

// failed records a workspace's failure of one call, unless the failure is the caller's own: an ended context makes every discovery answer ErrBudget, and that says nothing about the
// workspace (the workspace is then neither failed nor cleared: it was not consulted). It classifies by the caller's context when it records, not by the cause (#1685 P3-2): a
// workspace's own budget that ran out just before the caller's context ended is not recorded either. That under-reports, never admits anything, and the next call reports it.
func (w *wsRound) failed(ctx context.Context, id string, err error) {
	if ctx.Err() != nil {
		return
	}
	w.fail(id, failReason(err))
}

func failReason(err error) string {
	if errors.Is(err, claudecode.ErrBudget) {
		return wsReasonBudget
	}
	return wsReasonUnreadable
}

// apply makes the call's findings the harness's: a workspace that was seen and not failed is cleared, one that is no longer in the registry is dropped, and a new (workspace, reason)
// is logged once per window.
func (h *Harness) apply(w *wsRound, registry map[string]bool) {
	now := time.Now
	if h.wsNow != nil {
		now = h.wsNow
	}
	logf := log.Printf
	if h.wsLogf != nil {
		logf = h.wsLogf
	}
	h.wsmu.Lock()
	defer h.wsmu.Unlock()
	if h.wsProb == nil {
		h.wsProb, h.wsLogged = map[string]string{}, map[string]time.Time{}
	}
	for id := range h.wsProb {
		if !registry[id] {
			delete(h.wsProb, id)
		}
	}
	for key, at := range h.wsLogged { // an entry older than the window logs again anyway: keeping it only grows the map
		if now().Sub(at) >= wsLogWindow {
			delete(h.wsLogged, key)
		}
	}
	for id := range w.seen {
		if reason, bad := w.prob[id]; bad {
			h.wsProb[id] = reason
			key := id + " " + reason
			if at, ok := h.wsLogged[key]; !ok || now().Sub(at) >= wsLogWindow {
				h.wsLogged[key] = now()
				logf("claude workspace %s left out of sessions: %s", id, reason)
			}
		} else {
			delete(h.wsProb, id)
		}
	}
}

// WorkspaceProblems is the closed reason of each workspace that the last answers left out (budget, unreadable, malformed, duplicate); empty when none. It is for the console and
// `doctor`; it never carries a path or text from inside a container.
func (h *Harness) WorkspaceProblems() map[string]string {
	out := map[string]string{}
	if h == nil {
		return out
	}
	h.wsmu.Lock()
	defer h.wsmu.Unlock()
	for k, v := range h.wsProb {
		out[k] = v
	}
	return out
}

// workspaceDiscoveries is one Discovery per registered workspace. An unreadable registry fails the call (closed); an entry that is not the fixed shape contributes nothing and is
// reported as malformed (it has no usable id, so it is recorded under a fixed word when its id is not one).
func (h *Harness) workspaceDiscoveries(ctx context.Context, w *wsRound) ([]wsDisc, map[string]bool, error) {
	src := h.workspaceSource()
	if src == nil {
		return nil, nil, nil
	}
	dirs, err := src(ctx)
	if err != nil {
		return nil, nil, errWorkspaces
	}
	registry := map[string]bool{}
	out := make([]wsDisc, 0, len(dirs))
	for _, d := range dirs {
		if !d.valid() {
			id := "invalid"
			if wsIDPattern.MatchString(d.ID) {
				id = d.ID
			}
			registry[id] = true
			w.fail(id, wsReasonMalformed)
			continue
		}
		registry[d.ID] = true
		fsys := h.tree
		if d.Remote != nil { // K8S-7b: the workspace's own snapshot, never the host's tree at its paths; a workspace that does not run gives nothing and starts nothing (D207)
			t, err := d.Remote.Tree(ctx)
			if err != nil {
				reason := wsReasonUnreadable
				if errors.Is(err, ErrWorkspaceStopped) {
					reason = wsReasonStopped
				}
				w.fail(d.ID, reason)
				continue
			}
			fsys = t
		}
		// D101 item 3: the CLI in the container writes the names of its cwd under /work; they map back to this workspace's work directory, and only here
		out = append(out, wsDisc{id: d.ID, d: &claudecode.Discovery{FS: fsys, Home: h.home, Roots: []string{d.Work}, ConfigRoot: d.Claude, Mount: &claudecode.DiscoveryMount{Container: containerWork, Host: d.Work}}})
	}
	return out, registry, nil
}

// resolveAll is the runner's per-call admission over the host and the workspaces. Without a workspace source it is the host discovery's own answer, unchanged. A workspace that fails
// contributes nothing and is reported; a session id the host and a workspace both answer is the host's, and the workspace's copy is refused and reported.
func (h *Harness) resolveAll(ctx context.Context, uuid string) (claudecode.Admitted, error) {
	if h == nil || h.disc == nil {
		return claudecode.Admitted{}, claudecode.ErrNotAdmitted
	}
	host, herr := h.disc.Resolve(ctx, uuid)
	if h.workspaceSource() == nil {
		return host, herr
	}
	if herr != nil && !errors.Is(herr, claudecode.ErrNotAdmitted) {
		return claudecode.Admitted{}, herr
	}
	w := newWsRound()
	discs, registry, err := h.workspaceDiscoveries(ctx, w)
	if err != nil {
		return claudecode.Admitted{}, err
	}
	var hits []string
	var hit *claudecode.Admitted
	for _, d := range discs {
		a, err := d.d.Resolve(ctx, uuid)
		switch {
		case err == nil:
			w.ok(d.id)
			a := a
			hit = &a
			hits = append(hits, d.id)
		case errors.Is(err, claudecode.ErrNotAdmitted):
			w.ok(d.id)
		default:
			w.failed(ctx, d.id, err)
		}
	}
	if herr == nil {
		for _, id := range hits {
			w.fail(id, wsReasonDuplicate)
		}
	} else if len(hits) > 1 {
		for _, id := range hits {
			w.fail(id, wsReasonDuplicate)
		}
	}
	h.apply(w, registry)
	switch {
	case herr == nil:
		return host, nil
	case ctx.Err() != nil:
		// the caller gave up: a workspace may not have been consulted, so no workspace's copy is admitted (another one may hold the same id), and it is not "no such session"
		return claudecode.Admitted{}, ctx.Err()
	case len(hits) > 1:
		return claudecode.Admitted{}, errDuplicate
	case hit != nil:
		return *hit, nil
	}
	return claudecode.Admitted{}, herr
}

// existsAll is the collision check of create_session over the host and the workspaces: a transcript of the id anywhere is a collision. A workspace that fails contributes nothing and
// is reported; a host error still fails the check.
func (h *Harness) existsAll(ctx context.Context, uuid string) (bool, error) {
	if h == nil || h.disc == nil {
		return false, nil
	}
	ok, err := h.disc.Exists(ctx, uuid)
	if err != nil || h.workspaceSource() == nil {
		return ok, err
	}
	w := newWsRound()
	discs, registry, werr := h.workspaceDiscoveries(ctx, w)
	if werr != nil {
		return false, werr
	}
	for _, d := range discs {
		hit, err := d.d.Exists(ctx, uuid)
		if err != nil {
			w.failed(ctx, d.id, err)
			continue
		}
		w.ok(d.id)
		ok = ok || hit
	}
	h.apply(w, registry)
	if !ok && ctx.Err() != nil {
		return false, ctx.Err()
	}
	return ok, nil
}

// listWorkspaces lists the sessions of every registered workspace, with the host's own list. A workspace whose list fails contributes nothing and is reported. An id the host lists is the
// host's (a workspace's copy is dropped and reported); an id two workspaces list is dropped, both reported.
func (h *Harness) listWorkspaces(ctx context.Context, host []claudecode.Admitted) ([]claudecode.Admitted, error) {
	out, _, err := h.listWorkspacesRound(ctx, host)
	return out, err
}

// listWorkspacesRound is listWorkspaces that also returns the workspaces this very round left out and why (budget, unreadable, malformed, duplicate), as a copy that is the round's own:
// a caller that must not act on a partial answer (the removal of a workspace, WS-DELETE) reads it from the round that made the list, never from the harness's last published state,
// which another call may have replaced in between.
func (h *Harness) listWorkspacesRound(ctx context.Context, host []claudecode.Admitted) ([]claudecode.Admitted, map[string]string, error) {
	w := newWsRound()
	discs, registry, err := h.workspaceDiscoveries(ctx, w)
	if err != nil {
		return host, nil, err
	}
	if len(discs) == 0 {
		h.apply(w, registry)
		return host, roundProblems(w), nil
	}
	isHost := map[string]bool{}
	for _, a := range host {
		isHost[a.ID] = true
	}
	type owned struct {
		a  claudecode.Admitted
		ws string
	}
	var fromWS []owned
	count := map[string]int{}
	for _, d := range discs {
		l, err := d.d.List(ctx)
		if err != nil {
			w.failed(ctx, d.id, err)
			continue
		}
		w.ok(d.id)
		for _, a := range l {
			fromWS = append(fromWS, owned{a, d.id})
			count[a.ID]++
		}
	}
	out := append([]claudecode.Admitted(nil), host...)
	for _, o := range fromWS {
		switch {
		case isHost[o.a.ID] || count[o.a.ID] > 1:
			w.fail(o.ws, wsReasonDuplicate)
		default:
			out = append(out, o.a)
		}
	}
	h.apply(w, registry)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, roundProblems(w), nil
}

// roundProblems is a copy of what a round found wrong with each workspace.
func roundProblems(w *wsRound) map[string]string {
	out := make(map[string]string, len(w.prob))
	for id, reason := range w.prob {
		out[id] = reason
	}
	return out
}

// WorkspaceRootCheckFunc is the Policy's check of a workspace's session directory, translated to the record's root and the relative path
// (security.Policy.AllowsWorkspace, D101 item 1).
type WorkspaceRootCheckFunc func(ctx context.Context, session, root, rel string) (bool, error)

// SetWorkspaceRootCheck installs the Policy's workspace check; nil (never set) refuses every workspace directory.
func (h *Harness) SetWorkspaceRootCheck(f WorkspaceRootCheckFunc) {
	if h != nil {
		h.wsRootCheck.Store(f)
	}
}

// locateWorkspaceDir finds the registered workspace whose directory holds dir (D101 item 1). With workspaces it reads the registry on this call. mine false: dir is no registered
// workspace's and the host's own rules decide it. mine true with ok false: dir is inside a workspace's state directory but is not a directory the workspace check may be asked about (its
// claude directory, its own directory, an unclean spelling, a registry that cannot be read, an entry that is not the fixed shape): refused without asking anyone. ok true: root and rel
// are the record's lifecycle root and the path below the work directory, and project is the registry name when the workspace is bound to a project ("" otherwise).
func (h *Harness) locateWorkspaceDir(ctx context.Context, dir string) (root, rel string, entry WorkspaceDir, ok, mine bool, err error) {
	src := h.workspaceSource()
	if src == nil {
		return "", "", WorkspaceDir{}, false, false, nil
	}
	if !cleanAbs(dir) { // a relative or unclean spelling is nobody's directory: never handed to the host's check while workspaces exist
		return "", "", WorkspaceDir{}, false, true, nil
	}
	dirs, err := src(ctx)
	if err != nil {
		return "", "", WorkspaceDir{}, false, true, errWorkspaces
	}
	known := h.stateDirsKnown()
	for _, w := range dirs {
		if !w.valid() && !known { // without the state directories a malformed entry cannot be fenced off: closed
			return "", "", WorkspaceDir{}, false, true, errWorkspaces
		}
	}
	for _, w := range dirs {
		if !w.valid() { // fenced off by the state directories below (task #1657, #1647 P3-2): this entry admits nothing and fails nobody else
			continue
		}
		base := filepath.Dir(w.Work)
		if dir != base && !strings.HasPrefix(dir, base+"/") {
			continue
		}
		r, inWork := strings.CutPrefix(dir, w.Work)
		if !inWork || r != "" && r[0] != '/' || !cleanAbs(w.Root) || w.Root == "/" {
			return "", "", WorkspaceDir{}, false, true, nil
		}
		return w.Root, strings.TrimPrefix(r, "/"), w, true, true, nil
	}
	if h.underStateDir(dir) { // under the state directory but no registered workspace's work directory: refused, never the host's to decide (#1647 P3-1)
		return "", "", WorkspaceDir{}, false, true, nil
	}
	return "", "", WorkspaceDir{}, false, false, nil
}

// checkWorkspaceRoot is the workspace half of CheckRoot (D101 item 1): a directory that is a registered workspace's work directory, or below it, is asked of the Policy as the record's
// root plus the relative path; anything else inside a registered workspace's directory is refused without asking. mine false: the directory is no registered workspace's and the host's
// check decides it.
func (h *Harness) checkWorkspaceRoot(ctx context.Context, session, dir string) (ok, mine bool, err error) {
	root, rel, _, found, mine, err := h.locateWorkspaceDir(ctx, dir)
	if !mine || err != nil || !found {
		return false, mine, err
	}
	f, _ := h.wsRootCheck.Load().(WorkspaceRootCheckFunc)
	if f == nil {
		return false, true, nil
	}
	ok, err = f(ctx, session, root, rel)
	return ok, true, err
}

// ClientDir is the directory a client is told for a session directory (task #1842): a registered workspace's session directory is shown as its lifecycle root plus the path below the
// work directory, `<root>[/<rel>]`, which is the directory the session has in the container's own terms and the one the lifecycle caps count under; a directory that is no workspace's
// is itself; a directory inside a workspace's state directory that cannot be translated is "", never the state directory's path (the Bridge's own layout is not told to a client). **A bound
// workspace** (WorkspaceDir.Project set) is told as the path below the project, relative, "" at the project's own root: the lifecycle root of such a workspace is the clone root, operator
// configuration (ADR-022 A1 sections 6 and 13).
func (h *Harness) ClientDir(ctx context.Context, dir string) string {
	root, rel, w, ok, mine, err := h.locateWorkspaceDir(ctx, dir)
	switch {
	case err != nil || mine && !ok:
		return ""
	case !mine:
		return dir
	case w.Project != "": // a bound workspace: its root is the Bridge's clone of the project, never told (task #1882); the path below the project is
		return rel
	case rel == "":
		return root
	}
	return root + "/" + rel
}

// agentName is the shape of an agent's name (ADR-022 A2: the same as create_session's `name`).
var agentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// ClientPlace is where a session of a project's workspace is, as a client is told it (SHOW-PROJ, D138): the project's registry name, the workspace's name in the project, the agent and the
// path below the agent's clone of the project ("" at its root). ok is false for every directory that is no bound workspace's work directory or below it (a configured root's workspace, a host
// directory, anything else of the state directory). Nothing of it is a path of Cirak's own (the clone root, the state directory) or a text from inside the container: the names are the
// registry's and the record's, the agent and the path are the session directory's own components below the work directory, which the admission checked. When the layout is not known, or the
// directory is work/ itself or no agent's directory of a layout 2 workspace, the agent and the path are "" (never guessed).
func (h *Harness) ClientPlace(ctx context.Context, dir string) (project, workspace, agent, path string, ok bool) {
	if h == nil {
		return "", "", "", "", false
	}
	_, rel, w, found, mine, err := h.locateWorkspaceDir(ctx, dir)
	if err != nil || !mine || !found || w.Project == "" {
		return "", "", "", "", false
	}
	workspace = w.Workspace
	if workspace == "" {
		workspace = "main"
	}
	switch w.Layout {
	case 1:
		return w.Project, workspace, "main", rel, true
	case 2:
		a, below, _ := strings.Cut(rel, "/")
		if agentName.MatchString(a) {
			return w.Project, workspace, a, below, true
		}
	}
	return w.Project, workspace, "", "", true
}

// inWorkspaceClaudeDir reports whether a transcript path lies under `projects/` of a registered workspace's claude directory. It asks the registry on every call: a workspace that
// left it is no longer one. An unreadable registry is a closed failure, never "no"; a malformed entry cannot own a path and is skipped.
func (h *Harness) inWorkspaceClaudeDir(ctx context.Context, transcript string) (bool, error) {
	w, err := h.transcriptWorkspace(ctx, transcript)
	return w != nil, err
}

// transcriptWorkspace is the registered workspace whose claude directory holds the transcript, nil for none (inWorkspaceClaudeDir's rule; K8S-7b: the tail reads a remote one
// through its Remote).
func (h *Harness) transcriptWorkspace(ctx context.Context, transcript string) (*WorkspaceDir, error) {
	src := h.workspaceSource()
	if src == nil {
		return nil, nil
	}
	dirs, err := src(ctx)
	if err != nil {
		return nil, errWorkspaces
	}
	for _, w := range dirs {
		// D101 item 4: an entry that is not the fixed shape owns nothing (it is skipped and reported by the resolve/list/exists path); the host's sessions go on. Unlike
		// checkWorkspaceRoot this skip needs no state-directory fence (#1685 P3-1): a "yes" is the wider answer (the tail then reads a file of any owner, AnyOwner), so skipping an
		// entry can only give the stricter "no" (the file must be the Bridge's own) and never admits anything.
		if !w.valid() {
			continue
		}
		if strings.HasPrefix(transcript, w.Claude+"/projects/") {
			return &w, nil
		}
	}
	return nil, nil
}

// SetWorkspaceStateDirs installs the spellings of the workspaces' state directory (the configured one and the resolved one): a directory under any of them is a workspace
// directory, never a host one (task #1657).
func (h *Harness) SetWorkspaceStateDirs(dirs ...string) {
	if h == nil {
		return
	}
	var keep []string
	for _, d := range dirs {
		if cleanAbs(d) && d != "/" {
			keep = append(keep, d)
		}
	}
	h.wsState.Store(keep)
}

// underStateDir reports whether dir is a state directory of the workspaces or below one.
func (h *Harness) underStateDir(dir string) bool {
	ds, _ := h.wsState.Load().([]string)
	for _, d := range ds {
		if dir == d || strings.HasPrefix(dir, d+"/") {
			return true
		}
	}
	return false
}

// stateDirsKnown is whether the state directories were installed (then a malformed entry is refused by them and need not fail the whole check).
func (h *Harness) stateDirsKnown() bool {
	ds, _ := h.wsState.Load().([]string)
	return len(ds) > 0
}

// WorkspaceRightsFunc says the rights of the workspace a session directory belongs to (WS-WRITE, D119): "read" or "work", and "" for a directory that is no workspace's.
type WorkspaceRightsFunc func(dir string) string

// SetWorkspaceRights installs the rights source; nothing installed (the default) says nothing for every directory.
func (h *Harness) SetWorkspaceRights(f WorkspaceRightsFunc) {
	if h != nil {
		h.wsRights.Store(f)
	}
}

// SessionRights is mcp.ClaudeRightsSource: the workspace's rights word for a session's directory, "" when none is installed or the directory is no workspace's.
func (h *Harness) SessionRights(dir string) string {
	if h == nil {
		return ""
	}
	f, _ := h.wsRights.Load().(WorkspaceRightsFunc)
	if f == nil {
		return ""
	}
	return f(dir)
}
