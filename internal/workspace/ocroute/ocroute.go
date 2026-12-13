// Package ocroute is ADR-038 slice W3's adapter side (section 4.3): one OpenCode client per workspace endpoint, and the routing of a session to the workspace that owns it.
// The router asks a provider (Source) for the workspaces it knows and for each one's endpoint, and builds nothing of its own: the host server is a workspace of the host provider.
package ocroute

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Native is the part of an OpenCode client that routing hands out.
type Native interface {
	List(ctx context.Context) ([]opencode.Session, error)
	Get(ctx context.Context, id string) (opencode.Session, error)
}

// Source is a workspace provider as the router sees it.
type Source interface {
	List(ctx context.Context) ([]workspace.Workspace, error)
	OpenCode(ctx context.Context, id workspace.ID) (workspace.Endpoint, error)
}

// Request names a session. ToolArgs are the caller's tool arguments: they are never consulted.
type Request struct {
	Session  string
	ToolArgs map[string]string
}

// Listed is one session of the discovery union.
type Listed struct {
	Session   opencode.Session
	Workspace workspace.ID
	State     string // "running", "stopped" or "unavailable"
}

// Discovery is the union of every workspace's sessions.
type Discovery struct {
	Sessions    []Listed
	Unavailable []workspace.ID
	Ambiguous   []string
	Truncated   bool
}

// Options bound the discovery.
type Options struct {
	Deadline                time.Duration
	MaxWorkspaces           int
	MaxSessionsPerWorkspace int
}

// Router routes sessions to workspaces. A session's workspace is the one whose OpenCode listed it (the discovery of the workspaces the provider reports), never a tool
// argument. The client of an endpoint is built once and kept while the endpoint stays the same.
type Router struct {
	src     Source
	factory func(workspace.Endpoint) (Native, error)
	o       Options

	mu      sync.Mutex
	clients map[workspace.ID]cached
	owner   map[string]workspace.ID // "" is an ambiguous session
	snap    map[workspace.ID][]opencode.Session
}

type cached struct {
	ep workspace.Endpoint
	n  Native
}

const (
	defaultDeadline      = 5 * time.Second
	defaultMaxWorkspaces = 64
	defaultMaxSessions   = 1000
)

// New makes a router; factory builds the client of one endpoint (it reads the credential from the reference the endpoint carries; the router never sees a secret).
func New(src Source, factory func(workspace.Endpoint) (Native, error), o Options) *Router {
	if o.Deadline <= 0 {
		o.Deadline = defaultDeadline
	}
	if o.MaxWorkspaces <= 0 {
		o.MaxWorkspaces = defaultMaxWorkspaces
	}
	if o.MaxSessionsPerWorkspace <= 0 {
		o.MaxSessionsPerWorkspace = defaultMaxSessions
	}
	return &Router{src: src, factory: factory, o: o, clients: map[workspace.ID]cached{}, owner: map[string]workspace.ID{}, snap: map[workspace.ID][]opencode.Session{}}
}

func unavailable() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
}

// closed passes a provider's closed error through and hides anything else behind workspace_unavailable.
func closed(err error) error {
	var we *workspace.Error
	if errors.As(err, &we) {
		return we
	}
	return unavailable()
}

// client is the one client of a workspace's endpoint: built on first use, kept while the endpoint is the same, rebuilt when it changes.
func (r *Router) client(id workspace.ID, ep workspace.Endpoint) (Native, error) {
	r.mu.Lock()
	if c, ok := r.clients[id]; ok && c.ep == ep {
		r.mu.Unlock()
		return c.n, nil
	}
	r.mu.Unlock()
	n, err := r.factory(ep)
	if err != nil || n == nil {
		return nil, unavailable() // the factory's text can carry a path: it never leaves
	}
	r.mu.Lock()
	r.clients[id] = cached{ep: ep, n: n}
	r.mu.Unlock()
	return n, nil
}

func (r *Router) drop(id workspace.ID) {
	r.mu.Lock()
	delete(r.clients, id)
	r.mu.Unlock()
}

type result struct {
	ws       workspace.Workspace
	sessions []opencode.Session
	state    string
	trunc    bool
	bad      bool
}

// Discover is the union of the sessions of every workspace the Source lists (it walks Source.List and adds no server of its own, so sessions of a host workspace
// are in it only when the Source lists one), under a deadline per endpoint and caps. A stopped workspace is listed from the last snapshot
// with state "stopped" and its client is not called; a workspace that cannot be read is "unavailable" (its last snapshot, if any, is kept) and the others are still listed.
func (r *Router) Discover(ctx context.Context) (Discovery, error) {
	all, err := r.src.List(ctx)
	if err != nil {
		return Discovery{}, closed(err)
	}
	var wss []workspace.Workspace
	for _, w := range all {
		if !w.Orphaned && workspace.ValidID(string(w.ID)) {
			wss = append(wss, w)
		}
	}
	sort.Slice(wss, func(i, j int) bool { return wss[i].ID < wss[j].ID })
	var d Discovery
	if len(wss) > r.o.MaxWorkspaces {
		wss, d.Truncated = wss[:r.o.MaxWorkspaces], true
	}
	res := make([]result, len(wss))
	var wg sync.WaitGroup
	for i, w := range wss {
		res[i] = result{ws: w}
		if w.Status != workspace.StatusRunning {
			r.drop(w.ID)
			r.mu.Lock()
			res[i].sessions = r.snap[w.ID]
			r.mu.Unlock()
			res[i].state = "unavailable"
			if w.Status == workspace.StatusStopped || w.Status == workspace.StatusDormant {
				res[i].state = "stopped"
			}
			continue
		}
		wg.Add(1)
		go func(i int, w workspace.Workspace) {
			defer wg.Done()
			ep, err := r.src.OpenCode(ctx, w.ID)
			if err != nil {
				res[i].bad = true
				return
			}
			n, err := r.client(w.ID, ep)
			if err != nil {
				res[i].bad = true
				return
			}
			lctx, cancel := context.WithTimeout(ctx, r.o.Deadline)
			defer cancel()
			ss, err := n.List(lctx)
			if err != nil {
				res[i].bad = true
				return
			}
			res[i].sessions, res[i].state = ss, "running"
		}(i, w)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Discovery{}, err
	}
	owner := map[string]workspace.ID{}
	amb := map[string]bool{}
	r.mu.Lock()
	for _, x := range res {
		ss := x.sessions
		if x.bad {
			d.Unavailable = append(d.Unavailable, x.ws.ID)
			ss, x.state = r.snap[x.ws.ID], "unavailable"
		}
		if len(ss) > r.o.MaxSessionsPerWorkspace {
			ss, d.Truncated = ss[:r.o.MaxSessionsPerWorkspace], true
		}
		var kept []opencode.Session
		for _, s := range ss {
			if !opencode.ValidID(s.ID, "ses_") {
				continue
			}
			kept = append(kept, s)
			d.Sessions = append(d.Sessions, Listed{Session: s, Workspace: x.ws.ID, State: x.state})
			if prev, ok := owner[s.ID]; ok && prev != x.ws.ID {
				amb[s.ID] = true
			}
			owner[s.ID] = x.ws.ID
		}
		if x.state == "running" {
			r.snap[x.ws.ID] = kept
		}
	}
	for id := range amb {
		owner[id] = ""
		d.Ambiguous = append(d.Ambiguous, id)
	}
	sort.Strings(d.Ambiguous)
	r.owner = owner
	r.mu.Unlock()
	return d, nil
}

// For is the client of the workspace that owns the session. The provider is asked for the endpoint at every call (a workspace that stopped after the discovery has none, and
// its client is not touched). ToolArgs are never read.
func (r *Router) For(ctx context.Context, req Request) (Native, workspace.ID, error) {
	if !opencode.ValidID(req.Session, "ses_") {
		return nil, "", &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	ws, ok := r.lookup(req.Session)
	if !ok {
		if _, err := r.Discover(ctx); err != nil {
			return nil, "", err
		}
		if ws, ok = r.lookup(req.Session); !ok {
			return nil, "", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSessionUnknown}
		}
	}
	if ws == "" {
		return nil, "", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSessionAmbiguous}
	}
	ep, err := r.src.OpenCode(ctx, ws)
	if err != nil {
		return nil, "", closed(err)
	}
	n, err := r.client(ws, ep)
	if err != nil {
		return nil, "", err
	}
	return n, ws, nil
}

func (r *Router) lookup(session string) (workspace.ID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ws, ok := r.owner[session]
	return ws, ok
}
