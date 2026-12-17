package workspace

import (
	"context"
	"path/filepath"
	"sort"
	"sync"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// HostConfig is what the host provider needs from today's configuration. Nothing is read from the environment here.
type HostConfig struct {
	// CheckRoot answers whether a root exists and is admitted (ADR-022). Nil refuses every Create (fail closed).
	CheckRoot func(ctx context.Context, root string) error
	// OpenCodeURL and OpenCodeCredential are harness.opencode.url and the reference to its credential (R1).
	OpenCodeURL        string
	OpenCodeCredential string
	// Spawner is the Claude Code spawner (R2); nil means today's production spawner, runner.ExecSpawner.
	Spawner runner.Spawner
}

// MaxHostWorkspaces bounds the host provider's table.
const MaxHostWorkspaces = 4096

// host is ADR-038 section 4.2: the directory is the workspace; Start, Stop and Archive's compute step are no-ops (the shared OpenCode
// server is not the Bridge's to stop, ADR-002); Delete always refuses.
type host struct {
	cfg HostConfig
	mu  sync.Mutex
	ws  map[ID]Workspace
}

func newHostProvider(cfg HostConfig) *host { return &host{cfg: cfg, ws: map[ID]Workspace{}} }

func (h *host) Kind() string { return "host" }

func invalid() error { return &Error{Code: CodeInvalid, Reason: ReasonInvalidSpec} }

func okWorker(w string) bool {
	if len(w) > 64 {
		return false
	}
	for _, r := range w {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func (h *host) Create(ctx context.Context, spec Spec) (Workspace, error) {
	if err := ctx.Err(); err != nil {
		return Workspace{}, err
	}
	if !ValidID(string(spec.ID)) || spec.Root == "" || !filepath.IsAbs(spec.Root) || filepath.Clean(spec.Root) != spec.Root || spec.Template != "" || !okWorker(spec.Worker) {
		return Workspace{}, invalid()
	}
	if h.cfg.CheckRoot == nil || h.cfg.CheckRoot(ctx, spec.Root) != nil {
		return Workspace{}, &Error{Code: CodeForbidden, Reason: ReasonRootNotAdmitted}
	}
	want := Workspace{ID: spec.ID, Root: spec.Root, Worker: spec.Worker, Kind: "host", Status: StatusRunning}
	h.mu.Lock()
	defer h.mu.Unlock()
	if have, ok := h.ws[spec.ID]; ok {
		if have != want {
			return Workspace{}, &Error{Code: CodeForbidden, Reason: ReasonSpecConflict}
		}
		return have, nil
	}
	if len(h.ws) >= MaxHostWorkspaces {
		return Workspace{}, &Error{Code: CodeUpstream, Reason: ReasonQuota}
	}
	h.ws[spec.ID] = want
	return want, nil
}

func (h *host) known(id ID) (Workspace, error) {
	if !ValidID(string(id)) {
		return Workspace{}, invalid()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	w, ok := h.ws[id]
	if !ok {
		return Workspace{}, &Error{Code: CodeForbidden, Reason: ReasonUnknown}
	}
	return w, nil
}

func (h *host) Start(ctx context.Context, id ID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ValidID(string(id)) {
		return invalid()
	}
	return nil
}

func (h *host) Stop(ctx context.Context, id ID) error { return h.Start(ctx, id) }

func (h *host) Archive(ctx context.Context, id ID, _ ArtifactSink) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	if _, err := h.known(id); err != nil {
		return Receipt{}, err
	}
	// Nothing is exported and nothing is removed: the export for host roots is the maintainer's to enable (section 4.2, 6.3).
	return Receipt{ID: id, Kind: "host"}, nil
}

// Delete always refuses: ADR-036 3.3 stays exactly as written for host mode.
func (h *host) Delete(ctx context.Context, _ ID, _ Receipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return &Error{Code: CodeForbidden, Reason: ReasonHostWorkspace}
}

func (h *host) Status(ctx context.Context, id ID) (Status, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !ValidID(string(id)) {
		return "", invalid()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if w, ok := h.ws[id]; ok {
		return w.Status, nil
	}
	return StatusUnknown, nil
}

func (h *host) List(ctx context.Context) ([]Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.mu.Lock()
	out := make([]Workspace, 0, len(h.ws))
	for _, w := range h.ws {
		out = append(out, w)
	}
	h.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (h *host) OpenCode(ctx context.Context, id ID) (Endpoint, error) {
	if err := ctx.Err(); err != nil {
		return Endpoint{}, err
	}
	if _, err := h.known(id); err != nil {
		return Endpoint{}, err
	}
	return Endpoint{URL: h.cfg.OpenCodeURL, Credential: h.cfg.OpenCodeCredential}, nil
}

func (h *host) ClaudeSpawner(id ID) (runner.Spawner, error) {
	if _, err := h.known(id); err != nil {
		return nil, err
	}
	if h.cfg.Spawner != nil {
		return h.cfg.Spawner, nil
	}
	return runner.ExecSpawner{}, nil
}
