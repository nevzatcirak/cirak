package wslife

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-CLEAN (task #1913, ADR-038 A12): the clear of a stopped workspace's download cache goes through the Manager, so that it holds the workspace's lock (no start, stop, export
// or delete of the same workspace runs while the cache is emptied, and the provider's cleaner container is the only one of that workspace) and leaves an attempt and an outcome
// line. Its callers (slice 2, DQ-3) are the console's button (the workspaces socket) and `cirak workspace cache clear` (the admin socket).

// CacheClearer is the provider's clear of a stopped workspace's cache (the docker provider's ClearCache, which falls back to a cleaner run as the workspace's own uid).
type CacheClearer interface {
	ClearCache(ctx context.Context, id workspace.ID) error
}

// ClearCache empties the cache of a stopped workspace under its lock. For a host workspace (workspace_host) or without a CacheClearer (unavailable) it refuses with one
// `refused` line and asks nothing. The
// provider's own closed refusal (busy, ownership, storage, wrapper_old) comes back as it is; the outcome line says only clear_failed.
func (m *Manager) ClearCache(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	if m.d.Kind == "" || m.d.Kind == "host" {
		_ = m.line(ctx, PhaseRefused, Line{Transition: "clear_cache", Outcome: "refused", Reason: "host_workspace", Workspace: id})
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonHostWorkspace} // a host workspace has no cache of the Bridge's
	}
	if m.d.Cache == nil {
		_ = m.line(ctx, PhaseRefused, Line{Transition: "clear_cache", Outcome: "refused", Reason: "clear_off", Workspace: id})
		return unavailable()
	}
	if _, err := m.d.Records.Get(ctx, id); err != nil {
		return closed(err)
	}
	var cerr error
	ok, err := m.transition(ctx, id, "clear_cache", "clear_manual", func() (string, int, int64) {
		if cerr = m.d.Cache.ClearCache(ctx, id); cerr != nil {
			return "clear_failed", 0, 0
		}
		return "", 0, 0
	})
	if cerr != nil {
		return closed(cerr)
	}
	if err != nil || !ok {
		return unavailable()
	}
	return nil
}
