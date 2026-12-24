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
// workspace (the workspace is then neither failed nor cleared: it was not consulted).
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
		out = append(out, wsDisc{id: d.ID, d: &claudecode.Discovery{FS: h.tree, Home: h.home, Roots: []string{d.Work}, ConfigRoot: d.Claude}})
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
	w := newWsRound()
	discs, registry, err := h.workspaceDiscoveries(ctx, w)
	if err != nil {
		return host, err
	}
	if len(discs) == 0 {
		h.apply(w, registry)
		return host, nil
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
		return nil, ctx.Err()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// inWorkspaceClaudeDir reports whether a transcript path lies under `projects/` of a registered workspace's claude directory. It asks the registry on every call: a workspace that
// left it is no longer one. An unreadable registry is a closed failure, never "no"; a malformed entry cannot own a path and is skipped.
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
		if !w.valid() { // D101 item 4: an entry that is not the fixed shape owns nothing (it is skipped and reported by the resolve/list/exists path); the host's sessions go on
			continue
		}
		if strings.HasPrefix(transcript, w.Claude+"/projects/") {
			return true, nil
		}
	}
	return false, nil
}
