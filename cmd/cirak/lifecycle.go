package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-022 / ADR-025 production wiring (maintainer decision D22): the merged lifecycle surface is
// enabled by default, with no extra enable switch, and is inert until the operator configures it.
//
//	CIRAK_LIFECYCLE_CONFIG  path of the lifecycle configuration (internal/lifecycle: roots, modes, caps).
//	CIRAK_OVERLAY_DIR       directory of the archive overlay (ADR-025 4.1, D18 Q5/Q6).
//
// Unset CIRAK_LIFECYCLE_CONFIG: no lifecycle tool, exactly the previous tool set. Set and valid:
// list_catalog and create_session are registered; with a valid CIRAK_OVERLAY_DIR the three archive
// tools too. Invalid configuration is a refusal to start, never "start without it". CIRAK_READ_ONLY
// registers list_catalog only (the overlay is then opened without the write role): create_session and
// the archive tools never exist on a read-only ingress. ADR-012 authorization and the per-session
// ACL are untouched: the lifecycle roots grant nothing to the existing tools (ADR-022 3.2).

const envOverlayDir = "CIRAK_OVERLAY_DIR"

// The archived-session refusal of send_prompt (ADR-025 4.5, D18 Q1) is installed in every process that
// can send and has the overlay loaded: the lock holder through ArchiveConfig.Install, a process without the
// lock (a second writer, which behaves as a reader, ADR-025 4.3) through the same memory-only lookup.
// The lookup does no I/O (execution.SetArchiveCheck), so a process that is not the lock holder refreshes
// its snapshot from a poller: every archiveWatchEvery it calls Store.Archived, which re-checks the file
// identity at most once a second (ADR-025 Q8) and keeps the last good snapshot when the file cannot be
// read (4.4: an unknown state never blocks unrelated prompts). An archive made by the lock holder is
// therefore refused here within about one second plus one tick (about 1.25 s) of the file replacement.
// A read-only ingress sends nothing (send_prompt is refused at call time), so it installs no check.
const (
	archiveWatchEvery = 250 * time.Millisecond
	archiveWatchProbe = "opencode:ses_00000000000000000000000000" // any ID: the call is made for its refresh
)

// lifecycleWiring is the validated lifecycle state of one process. A nil *lifecycleWiring means the
// feature is not configured.
type lifecycleWiring struct {
	catalog *mcp.CatalogConfig
	create  *mcp.CreateConfig  // nil on a read-only ingress
	archive *mcp.ArchiveConfig // nil without an overlay, on a read-only ingress, or without the write lock
	// remove is delete_session (ADR-036 S1): nil unless a root grants the delete mode and this process holds the overlay write lock.
	remove *mcp.DeleteConfig
	// deleteRefused is set when delete_enabled_at could not be recorded at startup: delete stays refused (the summary says so).
	deleteRefused bool
	store         *overlay.Store         // nil without CIRAK_OVERLAY_DIR
	openCodeUsed  func(path string) bool // OC-CREATE (#3166): where OpenCode is used (a templated root is not)
	roots         int

	readOnly bool
	// The archive poller of a process that is not the lock holder (nil when none runs).
	stop chan struct{}
	done chan struct{}
	// The auto-archive timer (ADR-036 S3): autoDays from the configuration (0: off); autoStop/autoDone are nil when no timer runs.
	autoDays int
	autoStop chan struct{}
	autoDone chan struct{}

	closeOnce sync.Once
}

// lifecycleConfig is the validation part of openLifecycle that touches nothing: the lifecycle file (its
// own strict rules), the overlay directory setting and their all-or-nothing relation. It returns a nil
// config when the feature is not configured. `cirak config check` calls it, so the check and the start share
// one validator (ADR-027 section 1.5).
func lifecycleConfig(env func(string) string, uid int) (*lifecycle.Config, string, error) {
	cfg, err := lifecycle.FromEnv(env, uid)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", lifecycle.EnvConfig, err)
	}
	dir := env(envOverlayDir)
	if cfg == nil {
		if dir != "" {
			return nil, "", fmt.Errorf("%s is set but %s is not: the archive overlay needs lifecycle roots, refusing to start without them", envOverlayDir, lifecycle.EnvConfig)
		}
		return nil, "", nil
	}
	if !cfg.Enabled() {
		return nil, "", fmt.Errorf("%s names no root: configure at least one root or unset the variable", lifecycle.EnvConfig)
	}
	if cfg.DeleteEnabled() && dir == "" {
		// ADR-036 guard 5: delete is archive-first, and the archive and deleted.json live in the overlay directory.
		return nil, "", fmt.Errorf("%s grants the delete mode but %s is not set: delete needs the archive overlay", lifecycle.EnvConfig, envOverlayDir)
	}
	if cfg.AutoArchiveEnabled() && dir == "" {
		// ADR-036 S3: auto-archive is archive_session, whose label lives in the overlay directory.
		return nil, "", fmt.Errorf("%s sets auto_archive_idle_days but %s is not set: auto-archive needs the archive overlay", lifecycle.EnvConfig, envOverlayDir)
	}
	return cfg, dir, nil
}

// openLifecycle resolves the configuration before any listener is opened. uid is the service user.
func openLifecycle(env func(string) string, uid int, readOnly bool) (*lifecycleWiring, error) {
	cfg, dir, err := lifecycleConfig(env, uid)
	if err != nil || cfg == nil {
		return nil, err
	}
	paths := make([]string, 0, len(cfg.Roots))
	for _, r := range cfg.Roots {
		paths = append(paths, r.Path)
	}
	roots, err := security.NewLifecycleRoots(paths)
	if err != nil {
		return nil, fmt.Errorf("lifecycle roots: %w", err)
	}
	w := &lifecycleWiring{catalog: &mcp.CatalogConfig{Roots: roots, Profiles: profilesChat(env)}, roots: len(cfg.Roots), readOnly: readOnly, openCodeUsed: cfg.OpenCodeUsed}
	fail := func(err error) (*lifecycleWiring, error) {
		w.Close()
		return nil, err
	}
	if dir != "" {
		// The writer role is taken only by a process that can mutate (ADR-025 4.3, D18 Q3): an invalid
		// file is then a startup error. A read-only process opens the directory as a reader.
		store, err := overlay.Open(dir, overlay.Options{Writer: !readOnly})
		if err != nil {
			return fail(fmt.Errorf("%s: %w", envOverlayDir, err))
		}
		w.store = store
		w.catalog.Overlay = store
	}
	if readOnly {
		return w, nil
	}
	create, err := mcp.NewCreateConfig(cfg)
	if err != nil {
		return fail(fmt.Errorf("create_session: %w", err))
	}
	w.create = create
	// A writer that did not get the overlay lock behaves as a reader (ADR-025 4.3): it keeps the
	// catalog and create tools, and registers no archive tool.
	if w.store != nil && w.store.CanWrite() {
		archive, err := mcp.NewArchiveConfig(cfg, w.store)
		if err != nil {
			return fail(fmt.Errorf("archive tools: %w", err))
		}
		w.archive = archive
		w.autoDays = cfg.AutoArchiveIdleDays
		if cfg.DeleteEnabled() {
			remove, err := mcp.NewDeleteConfig(cfg, w.store, audit.Default())
			if err != nil {
				return fail(fmt.Errorf("delete_session: %w", err))
			}
			// delete_enabled_at is recorded once per delete root (ADR-036 guard 5, D65 Q6 (a)). A failure starts the Bridge with
			// delete refused for those roots (delete_state_unavailable), never with an old clock.
			ctx, cancel := context.WithTimeout(context.Background(), overlay.WriteBound)
			if err := remove.Enable(ctx); err != nil {
				slog.Warn("delete_session: delete_enabled_at could not be recorded; delete stays refused for the roots without one", "error", err.Error())
				w.deleteRefused = true
			}
			cancel()
			w.remove = remove
		}
	}
	return w, nil
}

// setWorkspaces gives create_session the workspaces of the running runtime (WIRE-1e-2, D95 item 1, D101): a templated root's create makes its workspace through the runtime's
// ensurer and runs the bootstrap in it. Without the create tool (a read-only process) or without a runtime (the host provider) nothing is set and a templated root stays refused
// (workspace_create_not_wired); OpenCode on a templated root is refused either way (D95 item 3).
func (w *lifecycleWiring) setWorkspaces(rt *workspaceRuntime) {
	if w == nil || rt == nil || rt.Ensurer() == nil {
		return
	}
	w.create.SetWorkspaces(createWorkspaces{rt.Ensurer()})  // a nil create (a read-only ingress) is a no-op
	w.create.SetOpenCodeInWorkspaces(rt.openCodeIn)         // OC-C1: OpenCode runs in a workspace's container (workspace.opencode_in_workspaces)
	w.archive.SetWorkspaces(createWorkspaces{rt.Ensurer()}) // WP4: the archive tools admit a workspace's session through its root (a nil archive is a no-op)
}

// Close stops the archive poller and releases the overlay. It is safe on a nil wiring, for concurrent
// callers and idempotent: the first call does the work, every other call returns once it is done (a
// sync.Once blocks the later callers until the first one finished).
func (w *lifecycleWiring) Close() {
	if w == nil {
		return
	}
	w.closeOnce.Do(func() {
		if w.autoStop != nil {
			close(w.autoStop)
			<-w.autoDone // a pass in flight sees its context cancelled and returns before the overlay closes
		}
		if w.stop != nil {
			close(w.stop)
			<-w.done // done stays set, closed, so a caller can see the poller has stopped
		}
		if w.store != nil {
			w.store.Close()
		}
	})
}

// apply sets the lifecycle configuration on the one mcp.Server. It is safe on a nil wiring (nothing
// is set, so the tool set is unchanged).
func (w *lifecycleWiring) apply(s *mcp.Server, runs *execution.Manager) {
	if w == nil {
		return
	}
	s.Catalog = w.catalog
	s.OpenCodeRoot = w.openCodeUsed // OC-CREATE (#3166): discovery and the catalog do not ask OpenCode about a root it is not used for
	s.Create = w.create
	s.Archive = w.archive
	s.Delete = w.remove
	switch {
	case w.archive != nil:
		w.archive.Install(runs) // the lock holder: send_prompt refuses an archived session
		w.startAutoArchive(s)
	case w.store != nil && !w.readOnly:
		// A writer that lost the overlay lock still refuses prompts to an archived session (D18 Q1).
		// Same lookup as Install, kept fresh by the poller.
		store := w.store
		runs.SetArchiveCheck(func(session string) bool { return store.ArchivedKnown("opencode:" + session) })
		w.startPoller()
	}
	// ADR-025 A1 (D77): a Claude session archived in the same overlay refuses a new run, in every process that refuses an archived OpenCode one.
	if c, ok := s.Claude.(claudeArchiveCheck); ok && (w.archive != nil || (w.store != nil && !w.readOnly)) {
		store := w.store
		c.SetArchiveCheck(func(session string) bool { return store.ArchivedKnown(session) })
	}
}

// claudeArchiveCheck is the Claude adapter's archive refusal of a new run (claudewire.Harness).
type claudeArchiveCheck interface {
	SetArchiveCheck(func(session string) bool)
}

// The auto-archive timer (ADR-036 S3, section 7; D65 Q4). It runs only in the process that holds the overlay's write role
// (the one with the archive tools), never on a read-only ingress, and only with auto_archive_idle_days set. One pass at a
// time: the first a minute after the start, then every hour (the cap archive_per_hour is hourly). A pass is
// mcp.Server.AutoArchiveIdle: archive_session's own path, never a removal. Variables only so a test can count and speed it.
var (
	autoArchiveEvery = time.Hour
	autoArchiveFirst = time.Minute
	autoArchivePass  = func(s *mcp.Server, ctx context.Context, now time.Time) { s.AutoArchiveIdle(ctx, now) }
)

// startAutoArchive starts the timer; Close stops it and waits for a pass in flight to return.
func (w *lifecycleWiring) startAutoArchive(s *mcp.Server) {
	if w.autoStop != nil || w.autoDays <= 0 || w.archive == nil || w.readOnly {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	w.autoStop, w.autoDone = stop, done
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-stop
		cancel()
	}()
	go func() {
		defer close(done)
		defer cancel()
		t := time.NewTimer(autoArchiveFirst)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				autoArchivePass(s, ctx, time.Now())
				t.Reset(autoArchiveEvery)
			}
		}
	}()
}

// startPoller refreshes the snapshot of a process that does not hold the overlay lock.
func (w *lifecycleWiring) startPoller() {
	if w.stop != nil {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	w.stop, w.done = stop, done
	store := w.store
	go func() {
		defer close(done)
		t := time.NewTicker(archiveWatchEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_, _ = store.Archived(context.Background(), archiveWatchProbe) // refreshes; the answer is not used
			}
		}
	}()
}

// tools names the lifecycle tools this wiring registers.
func (w *lifecycleWiring) tools() []string {
	if w == nil {
		return nil
	}
	out := []string{"list_catalog"}
	if w.create != nil {
		out = append(out, "create_session")
	}
	if w.archive != nil {
		out = append(out, "archive_session", "unarchive_session", "close_session")
	}
	if w.remove != nil {
		out = append(out, "delete_session")
	}
	return out
}

// summary is the startup line: the registered lifecycle tools and the root count. It never names a
// path, a variable value or a secret.
func (w *lifecycleWiring) summary(readOnly bool) string {
	if w == nil {
		return "lifecycle: not configured, no lifecycle tools registered (roots=0)"
	}
	s := fmt.Sprintf("lifecycle: registered %s (roots=%d, overlay=%t)", strings.Join(w.tools(), ","), w.roots, w.store != nil)
	if readOnly {
		s += "; read-only ingress: no mutating lifecycle tool"
	}
	if w.autoDays > 0 && w.archive != nil && !readOnly {
		s += fmt.Sprintf("; auto-archive of idle sessions on (auto_archive_idle_days=%d, archive only)", w.autoDays)
	}
	if w.deleteRefused {
		s += "; delete_session refuses every call until delete_enabled_at is recorded (deleted.json unusable)"
	}
	return s
}
