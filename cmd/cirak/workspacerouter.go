package main

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WIRE-1a (task #1508, ADR-038 4.3): the Claude runner has one Spawner. The router is that Spawner when the Docker provider is on. A run whose directory is a workspace's
// work directory (`<state_dir>/<id>/work`, or below it) goes to that workspace's container through the provider's own spawner; every other path goes to the host spawner
// as before. The one rule that matters: a path INSIDE the state directory that is not exactly a workspace's work directory (the workspace's claude directory, the registry,
// another workspace's files, an unclean spelling of any of them) is refused and is never started on the host: a host run in a workspace's tree would be the escape the
// container exists to prevent.

// errWorkOnHost is the refusal of a run that may write and run commands in a directory the router would start on the host.
var errWorkOnHost = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkOff}

var errRouterRefused = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonPath}

type workspaceRouter struct {
	state string
	// aliases are other spellings of the state directory (the configured one when it is a link): a path under one is refused, never started on the host
	aliases []string
	host    runner.Spawner
	// forWorkspace is the provider's ClaudeSpawner of one workspace; its closed refusal (a workspace the provider does not know, an apps volume that is not the pin, a template
	// without the Claude CLI) is handed on as it is.
	forWorkspace func(workspace.ID) (runner.Spawner, error)
}

func newWorkspaceRouter(state string, host runner.Spawner, forWorkspace func(workspace.ID) (runner.Spawner, error), aliases ...string) *workspaceRouter {
	r := &workspaceRouter{state: filepath.Clean(state), host: host, forWorkspace: forWorkspace}
	for _, a := range aliases {
		if a = filepath.Clean(a); a != r.state {
			r.aliases = append(r.aliases, a)
		}
	}
	return r
}

func (r *workspaceRouter) inside(p string) bool { return under(p, r.state) }

// sound reports whether the state directory and every alias are absolute and not the root: `under` is false for every path below "/" ("/"+"/" is the prefix), so a
// root state would make every directory, a workspace's included, look like the host's.
func (r *workspaceRouter) sound() bool {
	for _, d := range append([]string{r.state}, r.aliases...) {
		if !filepath.IsAbs(d) || d == "/" {
			return false
		}
	}
	return true
}

func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

func (r *workspaceRouter) insideAlias(p string) bool {
	for _, a := range r.aliases {
		if under(p, a) {
			return true
		}
	}
	return false
}

// Start implements runner.Spawner.
func (r *workspaceRouter) Start(sp runner.Spec) (runner.Child, error) {
	id, host, err := r.route(sp.Dir)
	if err != nil {
		return nil, err
	}
	if host {
		// WS-WRITE (D119): a run that may write files and run commands has the container as its only boundary; on the host it would have none
		if claudecode.IsWorkArgv(sp.Argv) {
			return nil, errWorkOnHost
		}
		return r.host.Start(sp)
	}
	s, err := r.forWorkspace(id)
	if err != nil {
		return nil, routedRefusal(err)
	}
	return s.Start(sp)
}

// ContainerPreflight implements runner.ContainerPreflighter (D97 item 2, task #1585) with Start's own routing: a host directory is not the router's (the runner's host
// checks apply unchanged); a workspace's work directory is checked by the provider's spawner checks, the preflight of what the container really gets; any other
// directory Start would refuse is a container run whose check always refuses, so it never falls back to the host's checks.
func (r *workspaceRouter) ContainerPreflight(dir string) (func() error, bool) {
	id, host, err := r.route(dir)
	switch {
	case err != nil:
		return func() error { return err }, true
	case host:
		return nil, false
	}
	return func() error {
		_, err := r.forWorkspace(id)
		return routedRefusal(err) // the closed word of a refusal reaches the person (START-23); nil stays nil
	}, true
}

// ContainerView implements runner.ContainerMapper (WIRE-1e-2, D101 items 2 and 3) with Start's own routing: a workspace's work directory, or below it, is /work (or below) in
// the container, and the transcript of its run is in the workspace's claude directory (bound at /home/ws/.claude). Every other directory, a refused one included, has no view.
func (r *workspaceRouter) ContainerView(dir string) (runner.ContainerView, bool) {
	v, err := r.wholeView(dir)
	return v, err == nil
}

// paths is the view of a workspace's directory without its rights: the paths alone, which need no spawner (a stopped workspace has none). ok is false for a directory that is not a
// workspace's.
func (r *workspaceRouter) paths(dir string) (runner.ContainerView, workspace.ID, bool) {
	id, host, err := r.route(dir)
	if err != nil || host {
		return runner.ContainerView{}, "", false
	}
	work := filepath.Join(r.state, string(id), "work")
	return runner.ContainerView{Dir: "/work" + strings.TrimPrefix(dir, work), ClaudeHost: filepath.Join(r.state, string(id), "claude")}, id, true
}

// wholeView is ContainerView with the reason of its refusal: the closed word of the provider's refusal (START-23-2), errRouterRefused for a directory that is not a workspace's.
func (r *workspaceRouter) wholeView(dir string) (runner.ContainerView, error) {
	v, id, ok := r.paths(dir)
	if !ok {
		return runner.ContainerView{}, errRouterRefused
	}
	// WS-WRITE (D119): the rights are the workspace's own spawner's (decided from its record and its container); a workspace whose spawner is refused has no view
	s, err := r.forWorkspace(id)
	if err != nil {
		return runner.ContainerView{}, routedRefusal(err)
	}
	if rs, ok := s.(interface{ Rights() string }); ok {
		v.Rights = rs.Rights()
	}
	return v, nil
}

// Inside implements runner.ContainerMapper: whether a path lies in the state directory or one of its other spellings (cleaned or not). A router that cannot tell (over the
// root, or with no absolute state directory) counts everything as inside.
func (r *workspaceRouter) Inside(p string) bool {
	if !r.sound() {
		return true
	}
	c := filepath.Clean(p)
	return r.inside(p) || r.inside(c) || r.insideAlias(p) || r.insideAlias(c)
}

// route is Start's decision for a directory: the host's, a workspace's, or refused.
func (r *workspaceRouter) route(dir string) (workspace.ID, bool, error) {
	// an empty or relative directory is no host root: refused, never started on the host (review #1518 P3-1)
	if !filepath.IsAbs(dir) {
		return "", false, errRouterRefused
	}
	// a router over the root (or no absolute state directory at all) cannot tell a workspace's directory from the host's: it starts nothing (review #1542 P3-1)
	if !r.sound() {
		return "", false, errRouterRefused
	}
	clean := filepath.Clean(dir)
	if r.insideAlias(dir) || r.insideAlias(clean) {
		return "", false, errRouterRefused
	}
	if !r.inside(dir) && !r.inside(clean) {
		return "", true, nil
	}
	id, ok := r.workDirOf(dir, clean)
	if !ok {
		return "", false, errRouterRefused
	}
	return id, false, nil
}

// workDirOf reports the workspace whose work directory dir is, or is below. dir must be clean and absolute, and the first component below the state directory must be a
// workspace ID, the second exactly "work".
func (r *workspaceRouter) workDirOf(dir, clean string) (workspace.ID, bool) {
	if dir != clean || !filepath.IsAbs(dir) || !r.inside(dir) || dir == r.state {
		return "", false
	}
	parts := strings.SplitN(dir[len(r.state)+1:], "/", 3)
	if len(parts) < 2 || parts[1] != "work" || !workspace.ValidID(parts[0]) {
		return "", false
	}
	return workspace.ID(parts[0]), true
}

// routedStartRefusal is a closed refusal of the workspace's spawner (a workspace the provider does not know, an apps volume that is not the pin, a container that is not the pinned work
// body): nothing of the run existed, so it carries its closed word (runner.StartRefusal) and the run's failure can say which.
type routedStartRefusal struct{ we *workspace.Error }

func (e *routedStartRefusal) Error() string            { return e.we.Error() }
func (e *routedStartRefusal) Unwrap() error            { return e.we }
func (e *routedStartRefusal) StartRefusedWord() string { return e.we.Reason }

// StartRefusedDetail is the numbers of the refusal (a workspace_host_full of the start of a stopped workspace, START-23), for its sentence (LIVE-1, task #2120).
func (e *routedStartRefusal) StartRefusedDetail() *reasontext.Detail { return e.we.Detail }

func routedRefusal(err error) error {
	var we *workspace.Error
	if errors.As(err, &we) && we.Reason != "" {
		return &routedStartRefusal{we}
	}
	return err
}
