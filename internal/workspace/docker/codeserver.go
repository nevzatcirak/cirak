package docker

import (
	"context"
	"net"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ADR-038 A1 slice CS1, the Docker side: code-server inside each workspace, from the read-only volume (VP1), reached only through the workspace's own Unix socket
// `<state_dir>/<id>/code.sock` (the forwarder pattern of ADR-038 7.4): **no port is published**, loopback included. The way the forwarder's bytes reach code-server's port inside the
// container (Upstream) and the start of code-server in the container are the mechanism of 7.4 that is **not built** (DESIGN-QUESTIONs); the provider asks for the first through
// its configuration, like W3's OpenCode, and without it CodeServer answers provider_not_built and no socket opens. Fake daemon only.

// CodeServerPort is the port code-server listens on inside the workspace, on the container's own loopback: never published, never bound on the host.
const CodeServerPort = wsrun.CodeServerListenPort

// The two socket names a workspace's private directory may hold. The forwarder takes one of these and nothing else.
const (
	OpenCodeSocketName = "opencode.sock"
	CodeSocketName     = "code.sock"
)

// CodeServerConfig turns CS1 on for the templates that enable `apps.code_server`. nil leaves code-server unreachable.
type CodeServerConfig struct {
	// Upstream opens a connection to the workspace's code-server port inside its container. It is the mechanism of 7.4 that is **not built** (DESIGN-QUESTION): without it
	// CodeServer answers provider_not_built and no forwarder is opened.
	Upstream func(ctx context.Context, id workspace.ID) (net.Conn, error)
	// Listen opens a named forwarder in a workspace's directory; nil is ListenForwarderAs as the Bridge's uid.
	Listen func(dir, name string, dial func(context.Context) (net.Conn, error)) (Forwarder, error)
	// ExecRelay (ADR-038 A3 UP2): the Upstream is the exec relay, `relay 8080`; refused together with an Upstream of the caller's own; nothing in production sets it.
	ExecRelay bool
}

// CodeServerCommand is the command line of code-server inside the container: from the volume, on the container's loopback only, no telemetry, no downloads, its settings and
// extensions in the workspace's own `code` directory (wsrun.CodeDataDir, a bind: they survive a restart of the container), the workspace's /work as the folder. It is what the wrapper's
// `serve-code` runs (wsrun.CodeServerArgs is the one list); the Bridge starts the wrapper, never this line. `--auth none` is on purpose and is a DESIGN-QUESTION: the only way in is the
// Bridge-owned 0600 socket behind the console gate (forward-auth, the gate secret, the identity pair), and there is no network address for a password to guard. UNVERIFIED against a real
// code-server.
func CodeServerCommand() []string {
	return append([]string{CodeServerPath}, wsrun.CodeServerArgs()...)
}

// codeServerFor says whether a workspace of this template has code-server (the template enables the app).
func (p *Provider) codeServerFor(template string) bool {
	t, ok := p.cfg.Templates.Lookup(template)
	return ok && t.Apps.CodeServer
}

// CodeServer is the endpoint of a **running** workspace's code-server: the forwarder's Unix socket of THIS workspace, no credential. The daemon is asked (a record that says
// running is not enough); a created, stopped or unknown-state workspace has no endpoint; a template that does not enable the app answers like an unknown workspace; and without an
// Upstream (7.4's mechanism, not built) there is none.
func (p *Provider) CodeServer(ctx context.Context, id workspace.ID) (workspace.Endpoint, error) {
	r, err := p.known(ctx, id)
	if err != nil {
		return workspace.Endpoint{}, err
	}
	if !p.codeServerFor(r.Template) {
		return workspace.Endpoint{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonUnknown}
	}
	if p.cfg.CodeServer == nil || p.cfg.CodeServer.Upstream == nil {
		return workspace.Endpoint{}, notBuilt()
	}
	if err := p.verify(ctx); err != nil {
		return workspace.Endpoint{}, err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return workspace.Endpoint{}, fail(err)
	}
	if stateOf(c.State.Status) != workspace.StatusRunning {
		return workspace.Endpoint{}, unavailable()
	}
	if err := p.ensureCodeForwarder(id); err != nil {
		return workspace.Endpoint{}, err
	}
	return workspace.Endpoint{URL: "unix://" + filepath.Join(p.cfg.StateDir, string(id), CodeSocketName)}, nil
}

// ensureCodeForwarder opens the workspace's code forwarder once (a second call keeps the open one). It dials the Upstream of THIS workspace only.
func (p *Provider) ensureCodeForwarder(id workspace.ID) error {
	cs := p.cfg.CodeServer
	if cs == nil || cs.Upstream == nil {
		return nil
	}
	p.fmu.Lock()
	defer p.fmu.Unlock()
	if _, ok := p.cfwds[id]; ok {
		return nil
	}
	f, err := cs.Listen(filepath.Join(p.cfg.StateDir, string(id)), CodeSocketName, func(ctx context.Context) (net.Conn, error) { return cs.Upstream(ctx, id) })
	if err != nil || f == nil {
		return unavailable()
	}
	p.cfwds[id] = f
	return nil
}

// closeCodeForwarder closes a workspace's code forwarder under the same lock that opens one.
func (p *Provider) closeCodeForwarder(id workspace.ID) {
	p.fmu.Lock()
	defer p.fmu.Unlock()
	if f := p.cfwds[id]; f != nil {
		delete(p.cfwds, id)
		_ = f.Close()
	}
}
