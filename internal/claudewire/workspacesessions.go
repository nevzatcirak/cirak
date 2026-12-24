package claudewire

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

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
}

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

// workspaceDiscoveries is one Discovery per registered workspace; any entry that is not the fixed shape fails the call (closed).
func (h *Harness) workspaceDiscoveries(ctx context.Context) ([]*claudecode.Discovery, error) {
	src := h.workspaceSource()
	if src == nil {
		return nil, nil
	}
	dirs, err := src(ctx)
	if err != nil {
		return nil, errWorkspaces
	}
	out := make([]*claudecode.Discovery, 0, len(dirs))
	for _, w := range dirs {
		if !w.valid() {
			return nil, errWorkspaces
		}
		// D101 item 3: the CLI in the container writes the names of its cwd under /work; they map back to this workspace's work directory, and only here
		out = append(out, &claudecode.Discovery{FS: h.tree, Home: h.home, Roots: []string{w.Work}, ConfigRoot: w.Claude, Mount: &claudecode.DiscoveryMount{Container: containerWork, Host: w.Work}})
	}
	return out, nil
}

// resolveAll is the runner's per-call admission over the host and the workspaces. Without a workspace source it is the host discovery's own answer, unchanged.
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
	discs, err := h.workspaceDiscoveries(ctx)
	if err != nil {
		return claudecode.Admitted{}, err
	}
	var hit *claudecode.Admitted
	for _, d := range discs {
		a, err := d.Resolve(ctx, uuid)
		switch {
		case err == nil:
			if hit != nil {
				return claudecode.Admitted{}, errDuplicate
			}
			a := a
			hit = &a
		case errors.Is(err, claudecode.ErrNotAdmitted):
		default:
			return claudecode.Admitted{}, err
		}
	}
	switch {
	case herr == nil && hit != nil:
		return claudecode.Admitted{}, errDuplicate
	case herr == nil:
		return host, nil
	case hit != nil:
		return *hit, nil
	}
	return claudecode.Admitted{}, herr
}

// existsAll is the collision check of create_session over the host and the workspaces: a transcript of the id anywhere is a collision.
func (h *Harness) existsAll(ctx context.Context, uuid string) (bool, error) {
	if h == nil || h.disc == nil {
		return false, nil
	}
	ok, err := h.disc.Exists(ctx, uuid)
	if err != nil || h.workspaceSource() == nil {
		return ok, err
	}
	discs, werr := h.workspaceDiscoveries(ctx)
	if werr != nil {
		return false, werr
	}
	for _, d := range discs {
		hit, err := d.Exists(ctx, uuid)
		if err != nil {
			return false, err
		}
		ok = ok || hit
	}
	return ok, nil
}

// listWorkspaces lists the sessions of every registered workspace, with the host's own list, and drops every id that more than one source lists.
func (h *Harness) listWorkspaces(ctx context.Context, host []claudecode.Admitted) ([]claudecode.Admitted, error) {
	discs, err := h.workspaceDiscoveries(ctx)
	if err != nil || len(discs) == 0 {
		return host, err
	}
	all := append([]claudecode.Admitted(nil), host...)
	for _, d := range discs {
		l, err := d.List(ctx)
		if err != nil {
			return nil, err
		}
		all = append(all, l...)
	}
	count := map[string]int{}
	for _, a := range all {
		count[a.ID]++
	}
	out := all[:0]
	for _, a := range all {
		if count[a.ID] == 1 {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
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

// checkWorkspaceRoot is the workspace half of CheckRoot (D101 item 1). With workspaces it reads the registry on this call: a directory that is a registered workspace's work
// directory, or below it, is asked of the Policy as the record's root plus the relative path; anything else inside a registered workspace's directory (its claude directory,
// its own directory, an unclean spelling) is refused without asking. mine false: the directory is no registered workspace's and the host's check decides it.
func (h *Harness) checkWorkspaceRoot(ctx context.Context, session, dir string) (ok, mine bool, err error) {
	src := h.workspaceSource()
	if src == nil {
		return false, false, nil
	}
	if !cleanAbs(dir) { // a relative or unclean spelling is nobody's directory: never handed to the host's check while workspaces exist
		return false, true, nil
	}
	dirs, err := src(ctx)
	if err != nil {
		return false, true, errWorkspaces
	}
	known := h.stateDirsKnown()
	for _, w := range dirs {
		if !w.valid() && !known { // without the state directories a malformed entry cannot be fenced off: closed
			return false, true, errWorkspaces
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
		rel, inWork := strings.CutPrefix(dir, w.Work)
		if !inWork || rel != "" && rel[0] != '/' || !cleanAbs(w.Root) || w.Root == "/" {
			return false, true, nil
		}
		f, _ := h.wsRootCheck.Load().(WorkspaceRootCheckFunc)
		if f == nil {
			return false, true, nil
		}
		ok, err := f(ctx, session, w.Root, strings.TrimPrefix(rel, "/"))
		return ok, true, err
	}
	if h.underStateDir(dir) { // under the state directory but no registered workspace's work directory: refused, never the host's to decide (#1647 P3-1)
		return false, true, nil
	}
	return false, false, nil
}

// inWorkspaceClaudeDir reports whether a transcript path lies under `projects/` of a registered workspace's claude directory. It asks the registry on every call: a workspace that
// left it is no longer one. An unreadable registry is a closed failure, never "no".
func (h *Harness) inWorkspaceClaudeDir(ctx context.Context, transcript string) (bool, error) {
	src := h.workspaceSource()
	if src == nil {
		return false, nil
	}
	dirs, err := src(ctx)
	if err != nil {
		return false, errWorkspaces
	}
	for _, w := range dirs {
		if !w.valid() {
			return false, errWorkspaces
		}
		if strings.HasPrefix(transcript, w.Claude+"/projects/") {
			return true, nil
		}
	}
	return false, nil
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
