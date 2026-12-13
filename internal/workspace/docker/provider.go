package docker

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Config is what the Docker provider needs. The wiring supplies the real file system (OSFS), the registry over workspaces.json and the admission check of ADR-022.
type Config struct {
	Socket        string // the rootless daemon's socket, a path (the `unix://` prefix of workspace.docker.host is cut by the caller)
	BridgeID      string // the value of the `cirak.bridge` label: List matches only containers with it
	StateDir      string // workspace.state_dir
	Group         string // the dedicated group of 7.1, "cirak-wsx"
	BridgeUID     uint32
	BridgeGID     uint32 // the Bridge's primary group: the workspace directories are never given to it
	Templates     *workspace.Templates
	Registry      *workspace.Registry
	CheckRoot     func(ctx context.Context, root string) error // exists and is admitted (ADR-022); nil refuses every create
	MaxWorkspaces int                                          // lifecycle `max_workspaces`
	// SecretPath is W3's: the host path of a workspace's `opencode.password` once W3 has made it. Without it no secret is mounted.
	SecretPath func(id workspace.ID) (string, bool)
	FS         FS
	Now        func() time.Time
	// Peer reads the uid at the other end of a connection to the daemon (SO_PEERCRED on Linux); nil means the operating system's. It is read at every new connection.
	Peer func(net.Conn) (uint32, error)
	// ClaudeRunMax is the run cap of a Claude run in a workspace (W4): the wrapper in the container stops the child at it, without the Bridge. Zero refuses the spawner.
	ClaudeRunMax time.Duration
	// ClaudeReapWitness answers, after a Claude run's wrapper ended, whether no process of the run is left in the workspace, as seen from OUTSIDE the container (the
	// daemon, never the container itself: review #1171 F1). The wrapper's marker is written where a same-uid child can write too, so it is advisory: the run's guard is
	// released only when the marker, the wrapper's normal exit and this witness all agree. nil (the mechanism is a maintainer decision, task #1173 DESIGN-QUESTION) means
	// no run is ever proven reaped: its execution ends unknown and the guard stays held.
	ClaudeReapWitness func(ctx context.Context, id workspace.ID) (bool, error)
}

// DefaultWrapper and DefaultClaude are the image's fixed paths of the wrapper (ADR-038 U4 (a), cmd/cirak-ws-run) and of the Claude Code CLI (W4).
const (
	DefaultWrapper = "/usr/local/bin/cirak-ws-run"
	DefaultClaude  = "/usr/local/bin/claude"
)

var (
	bridgeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	groupPattern    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	imageUser       = regexp.MustCompile(`^[1-9][0-9]*(:[1-9][0-9]*)?$`)
)

// Provider is the Docker provider of ADR-038 section 7: plain containers on a rootless daemon, one internal network per workspace.
type Provider struct {
	cfg Config
	eng *Engine
	mu  sync.Mutex
	ok  bool // the daemon was seen to be rootless
}

// New validates the configuration and the socket (7.1) and contacts nothing: the daemon is first asked at the first call.
func New(cfg Config) (*Provider, error) {
	if !bridgeIDPattern.MatchString(cfg.BridgeID) || !groupPattern.MatchString(cfg.Group) || cfg.StateDir == "" || cfg.StateDir[0] != '/' || cfg.Registry == nil || cfg.Templates == nil ||
		cfg.FS == nil || cfg.MaxWorkspaces < 1 || cfg.BridgeUID == 0 {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	owner, err := checkSocketOwner(cfg.FS, cfg.Socket, cfg.BridgeUID)
	if err != nil {
		return nil, err
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	peer := cfg.Peer
	if peer == nil {
		peer = OSPeerUID
	}
	// every connection: the other end is the socket's owner, never root, never the Bridge (a rootful daemon behind the path would be root)
	check := func(c net.Conn) error {
		uid, err := peer(c)
		if err != nil || uid == 0 || uid == cfg.BridgeUID || uid != owner {
			return refuseSocket()
		}
		return nil
	}
	return &Provider{cfg: cfg, eng: NewEngine(cfg.Socket, check)}, nil
}

func (p *Provider) Kind() string { return "docker" }

// RefusedCalls is how many Engine calls the allowlist refused: the provider asks for none that is forbidden, so it stays 0.
func (p *Provider) RefusedCalls() int64 { return p.eng.Refused() }

func unavailable() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
}
func notBuilt() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonNotBuilt}
}

// fail turns any daemon or file error into a closed reason; a context that ended stays itself.
func fail(err error) error {
	if err == nil {
		return nil
	}
	var we *workspace.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.As(err, &we):
		return err
	}
	return unavailable()
}

func status(err error) int {
	var e *engineError
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// verify asks the daemon, once, whether it is rootless (`SecurityOptions` has `name=rootless`): a rootful daemon is never used (7.1).
func (p *Provider) verify(ctx context.Context) error {
	p.mu.Lock()
	ok := p.ok
	p.mu.Unlock()
	if ok {
		return nil
	}
	i, err := p.eng.Info(ctx)
	if err != nil {
		return fail(err)
	}
	for _, o := range i.SecurityOptions {
		if o == "name=rootless" {
			p.mu.Lock()
			p.ok = true
			p.mu.Unlock()
			return nil
		}
	}
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonNotRootless}
}

func (p *Provider) disk(t string) int {
	if tpl, ok := p.cfg.Templates.Lookup(t); ok {
		return tpl.DiskGiB
	}
	return 1
}

func workspaceOf(r workspace.Record) workspace.Workspace {
	return workspace.Workspace{ID: r.ID, Root: r.Root, Template: r.Template, Worker: r.Worker, Kind: "docker", Status: r.Status}
}

func (p *Provider) put(ctx context.Context, r workspace.Record, st workspace.Status) (workspace.Record, error) {
	r.Status, r.UpdatedAt = st, p.cfg.Now()
	if err := p.cfg.Registry.Put(ctx, r); err != nil {
		return r, err
	}
	return r, nil
}

func (p *Provider) Create(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return workspace.Workspace{}, err
	}
	invalid := &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	secret := ""
	if p.cfg.SecretPath != nil && workspace.ValidID(string(spec.ID)) {
		if s, ok := p.cfg.SecretPath(spec.ID); ok {
			if !SecretInside(p.cfg.StateDir, spec.ID, s) {
				return workspace.Workspace{}, refuseOwnership() // review #1162 F3: the secret is mounted only from the workspace's own directory
			}
			secret = s
		}
	}
	if !workspace.ValidID(string(spec.ID)) || spec.Template == "" || spec.Root == "" || spec.Root[0] != '/' {
		return workspace.Workspace{}, invalid
	}
	tpl, ok := p.cfg.Templates.Lookup(spec.Template)
	if !ok {
		return workspace.Workspace{}, invalid
	}
	if p.cfg.CheckRoot == nil || p.cfg.CheckRoot(ctx, spec.Root) != nil {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonRootNotAdmitted}
	}
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return workspace.Workspace{}, fail(err)
	}
	for _, r := range recs {
		if r.ID == spec.ID {
			if r.Root != spec.Root || r.Template != spec.Template || r.Worker != spec.Worker {
				return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSpecConflict}
			}
			return workspaceOf(r), nil
		}
	}
	if len(recs) >= p.cfg.MaxWorkspaces {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	}
	if err := p.verify(ctx); err != nil {
		return workspace.Workspace{}, err
	}
	if err := CheckSpace(p.cfg.FS, p.cfg.StateDir, tpl.DiskGiB); err != nil {
		return workspace.Workspace{}, err
	}
	img, err := p.eng.InspectImage(ctx, tpl.Image)
	if err != nil {
		if status(err) == http.StatusNotFound {
			return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
		}
		return workspace.Workspace{}, fail(err)
	}
	if !imageUser.MatchString(img.Config.User) {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
	}
	if err := PinDirs(p.cfg.FS, p.cfg.StateDir, spec.ID, p.cfg.Group, p.cfg.BridgeUID, p.cfg.BridgeGID); err != nil {
		return workspace.Workspace{}, err
	}
	now := p.cfg.Now()
	rec := workspace.Record{ID: spec.ID, Template: spec.Template, Root: spec.Root, Worker: spec.Worker, Status: workspace.StatusCreating, CreatedAt: now, UpdatedAt: now}
	if err := p.cfg.Registry.Put(ctx, rec); err != nil {
		return workspace.Workspace{}, fail(err)
	}
	labels := map[string]string{"cirak.workspace": string(spec.ID), "cirak.bridge": p.cfg.BridgeID}
	failed := func(err error) (workspace.Workspace, error) {
		_, _ = p.put(ctx, rec, workspace.StatusFailed) // the record says so; nothing is deleted, the leftovers are reported by List
		return workspace.Workspace{}, fail(err)
	}
	if err := p.eng.CreateNetwork(ctx, NetworkName(spec.ID), labels); err != nil {
		if status(err) != http.StatusConflict {
			return failed(err)
		}
		// a network with this name exists (a leftover): used only when it is internal and this Bridge's own for this workspace (review #1162 F4); otherwise refused, nothing deleted
		n, ierr := p.eng.InspectNetwork(ctx, NetworkName(spec.ID))
		if ierr != nil {
			return failed(ierr)
		}
		if !n.Internal || n.Labels["cirak.bridge"] != p.cfg.BridgeID || n.Labels["cirak.workspace"] != string(spec.ID) {
			_, _ = p.put(ctx, rec, workspace.StatusFailed)
			return workspace.Workspace{}, refuseOwnership()
		}
	}
	if err := p.eng.CreateContainer(ctx, ContainerName(spec.ID), BuildBody(tpl, spec.ID, p.cfg.BridgeID, p.cfg.StateDir, img.Config.User, secret)); err != nil {
		if status(err) == http.StatusNotFound {
			err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
		}
		return failed(err)
	}
	rec, err = p.put(ctx, rec, workspace.StatusStopped)
	if err != nil {
		return workspace.Workspace{}, fail(err)
	}
	return workspaceOf(rec), nil
}

func (p *Provider) known(ctx context.Context, id workspace.ID) (workspace.Record, error) {
	if err := ctx.Err(); err != nil {
		return workspace.Record{}, err
	}
	if !workspace.ValidID(string(id)) {
		return workspace.Record{}, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	r, err := p.cfg.Registry.Get(ctx, id)
	if err != nil {
		return workspace.Record{}, err // an unknown ID is FORBIDDEN workspace_unknown, an unreadable state file is workspace_unavailable
	}
	return r, nil
}

func (p *Provider) Start(ctx context.Context, id workspace.ID) error {
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	if err := CheckSpace(p.cfg.FS, p.cfg.StateDir, p.disk(r.Template)); err != nil {
		return err
	}
	if err := p.eng.StartContainer(ctx, ContainerName(id)); err != nil && status(err) != http.StatusNotModified {
		return fail(err)
	}
	_, err = p.put(ctx, r, workspace.StatusRunning)
	return fail(err)
}

func (p *Provider) Stop(ctx context.Context, id workspace.ID) error {
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	if err := p.eng.StopContainer(ctx, ContainerName(id)); err != nil && status(err) != http.StatusNotModified {
		return fail(err)
	}
	_, err = p.put(ctx, r, workspace.StatusStopped)
	return fail(err)
}

// stateOf maps a container's state word to a workspace status; a word it does not know is unknown, never a guess.
func stateOf(s string) workspace.Status {
	switch s {
	case "running", "restarting", "paused":
		return workspace.StatusRunning
	case "created", "exited":
		return workspace.StatusStopped
	case "dead", "removing":
		return workspace.StatusFailed
	}
	return workspace.StatusUnknown
}

func (p *Provider) Status(ctx context.Context, id workspace.ID) (workspace.Status, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !workspace.ValidID(string(id)) {
		return "", &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	if _, err := p.cfg.Registry.Get(ctx, id); err != nil {
		var we *workspace.Error
		if errors.As(err, &we) && we.Reason == workspace.ReasonUnknown {
			return workspace.StatusUnknown, nil
		}
		return "", err
	}
	if err := p.verify(ctx); err != nil {
		return "", err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		if status(err) == http.StatusNotFound {
			return workspace.StatusFailed, nil
		}
		return "", fail(err)
	}
	return stateOf(c.State.Status), nil
}

// List is this Bridge's workspaces: every record of workspaces.json with its container's state, and every container that has this Bridge's label and is not in the records,
// reported as an orphan (Orphaned, status unknown). An orphan is never deleted, stopped or adopted.
func (p *Provider) List(ctx context.Context) ([]workspace.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return nil, err
	}
	if err := p.verify(ctx); err != nil {
		return nil, err
	}
	cs, err := p.eng.ListByLabel(ctx, "cirak.bridge", p.cfg.BridgeID)
	if err != nil {
		return nil, fail(err)
	}
	live := map[workspace.ID]string{}
	var nameless []workspace.Workspace
	for _, c := range cs {
		if id := workspace.ID(c.Labels["cirak.workspace"]); workspace.ValidID(string(id)) {
			live[id] = c.State
		} else {
			// this Bridge's label, an unusable workspace label (review #1162 F5): reported by its name, never skipped
			nameless = append(nameless, workspace.Workspace{ID: workspace.ID(safeName(c.Names)), Kind: "docker", Status: workspace.StatusUnknown, Orphaned: true})
		}
	}
	var out []workspace.Workspace
	seen := map[workspace.ID]bool{}
	for _, r := range recs {
		w := workspaceOf(r)
		if st, ok := live[r.ID]; ok {
			w.Status = stateOf(st)
			if r.Status == workspace.StatusCreating && w.Status == workspace.StatusStopped {
				w.Status = workspace.StatusStopped
			}
		} else if r.Status != workspace.StatusCreating {
			w.Status = workspace.StatusFailed
		}
		seen[r.ID] = true
		out = append(out, w)
	}
	for id := range live {
		if !seen[id] {
			out = append(out, workspace.Workspace{ID: id, Kind: "docker", Status: workspace.StatusUnknown, Orphaned: true})
		}
	}
	out = append(out, nameless...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// safeName is a container's name for a report: the first name without its slash, every character outside [A-Za-z0-9_.-] replaced, at most 128 characters.
func safeName(names []string) string {
	n := "container"
	if len(names) > 0 {
		n = strings.TrimPrefix(names[0], "/")
	}
	b := []byte(n)
	if len(b) > 128 {
		b = b[:128]
	}
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			b[i] = '_'
		}
	}
	if len(b) == 0 {
		return "container"
	}
	return string(b)
}

// What a later slice builds is refused, never half-done.
func (p *Provider) Archive(context.Context, workspace.ID, workspace.ArtifactSink) (workspace.Receipt, error) {
	return workspace.Receipt{}, notBuilt()
}
func (p *Provider) Delete(context.Context, workspace.ID, workspace.Receipt) error { return notBuilt() }
func (p *Provider) OpenCode(context.Context, workspace.ID) (workspace.Endpoint, error) {
	return workspace.Endpoint{}, notBuilt()
}
