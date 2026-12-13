// Package ocroute is ADR-038 slice W3's adapter side (section 4.3): one OpenCode client per workspace endpoint, and the routing of a session to the workspace that owns it.
// STUB: no behaviour yet.
package ocroute

import (
	"context"
	"errors"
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

// Router routes sessions to workspaces.
type Router struct{}

// New makes a router; factory builds the client of one endpoint.
func New(src Source, factory func(workspace.Endpoint) (Native, error), o Options) *Router {
	return &Router{}
}

func (r *Router) Discover(ctx context.Context) (Discovery, error) {
	return Discovery{}, errors.New("stub")
}

func (r *Router) For(ctx context.Context, req Request) (Native, workspace.ID, error) {
	return nil, "", errors.New("stub")
}
