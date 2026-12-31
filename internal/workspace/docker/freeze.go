package docker

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FREEZE (task #2749, D219 (1), ADR-022 A3 item 3): a running workspace is paused (the daemon freezes every process of its container) while the bundle of an agent's branch is read, and goes
// on after it. Nobody can write meanwhile, nothing is killed, and no record of runs is needed: the freeze does not ask whether a run is going, it makes the question not matter. Only the
// agent's branch and the objects it needs are read (`git bundle`, verified by the helper), so a `git commit` that the freeze caught between its objects and its ref leaves the older ref.
//
// The rules, each pinned by a test:
//   - the pause is the workspace's own harness container's (the allowlist knows no other), with no query and no body;
//   - the unpause is made in every case, on a context of its own (a cancelled request does not leave a paused workspace), and is tried again until it works;
//   - the longest freeze is maxFreeze: a timer ends it whatever the helper does; the helper's own bound is shorter while frozen;
//   - one freeze at a time per workspace, and while it lasts Stop, Start and a second freeze answer workspace_busy (retryable) so that nobody stops or starts a paused container;
//   - at the Bridge's start every paused workspace container that carries this Bridge's label is unpaused (RecoverFrozen): a Bridge that was killed between the two calls;
//   - a daemon that cannot pause (rootless without cgroup v2, an error) gives the answer of before, workspace_busy, and nothing was touched.

const (
	// maxFreeze is the longest a workspace stays paused for one bundle: 60 s (D238), shorter than the default no-progress threshold of a run (execution.DefaultNoProgressS, 120 s), so that a freeze
	// that ran to its limit is never taken for a stalled run; the helper's own bound while frozen is frozenBound of it (52.5 s). A bundle's read takes seconds.
	maxFreeze = 60 * time.Second
	// defaultUnfreezeEvery is how often a failed unpause is tried again; maxUnfreezeTries bounds the tries (the hold is then dropped and the error logged).
	defaultUnfreezeEvery = 2 * time.Second
	maxUnfreezeTries     = 150
)

// frozenBound is the helper's bound while the workspace is paused: the export's own bound, but never more than 7/8 of the longest freeze, so the helper ends before the timer does.
func frozenBound(timeout, limit time.Duration) time.Duration {
	if max := limit - limit/8; timeout > max {
		return max
	}
	return timeout
}

var reWorkspaceContainer = regexp.MustCompile(`^/?cirak-ws-ws_[a-z2-7]{26}$`)

// FreezeNote tells the caller of a bundle what was done to the workspace: Paused is true when it was running and was paused, Millis how long it stayed so. A caller puts one in the context
// with WithFreezeNote; the publisher passes it on in its answer.
type FreezeNote struct {
	Paused bool
	Millis int64
}

type freezeNoteKey struct{}

// WithFreezeNote returns a context in which Bundle writes what it did to n.
func WithFreezeNote(ctx context.Context, n *FreezeNote) context.Context {
	return context.WithValue(ctx, freezeNoteKey{}, n)
}

// FreezeNoteOf is the note a caller put in the context with WithFreezeNote, nil when there is none (a test double of the provider writes to it).
func FreezeNoteOf(ctx context.Context) *FreezeNote { return freezeNoteOf(ctx) }

func freezeNoteOf(ctx context.Context) *FreezeNote {
	n, _ := ctx.Value(freezeNoteKey{}).(*FreezeNote)
	return n
}

// freezeHold is one freeze of one workspace. release ends it (once); it is safe to call from the timer, the deferred path and a later call.
type freezeHold struct {
	p     *Provider
	id    workspace.ID
	at    time.Time
	once  sync.Once
	mu    sync.Mutex // guards timer: the timer's callback is release itself and may run before the assignment is done
	timer *time.Timer
}

func (p *Provider) freezeLimit() time.Duration {
	if p.freezeMax > 0 {
		return p.freezeMax
	}
	return maxFreeze
}

func (p *Provider) retryEvery() time.Duration {
	if p.unfreezeEvery > 0 {
		return p.unfreezeEvery
	}
	return defaultUnfreezeEvery
}

func busyError() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
}

// frozenCount is the number of freezes that are held now.
func (p *Provider) frozenCount() int {
	p.frzMu.Lock()
	defer p.frzMu.Unlock()
	return len(p.frozen)
}

// isFrozen says a freeze of the workspace is held now.
func (p *Provider) isFrozen(id workspace.ID) bool {
	p.frzMu.Lock()
	defer p.frzMu.Unlock()
	return p.frozen[id] != nil
}

// freeze pauses the workspace's container and keeps a hold on it. The error is workspace_busy when a freeze is held already or when the daemon would not pause: the caller's answer is then
// the one it gave before there was a freeze, and nothing was changed.
func (p *Provider) freeze(ctx context.Context, id workspace.ID) (*freezeHold, error) {
	h := &freezeHold{p: p, id: id}
	p.frzMu.Lock()
	if p.frozen[id] != nil {
		p.frzMu.Unlock()
		return nil, busyError()
	}
	if p.frozen == nil {
		p.frozen = map[workspace.ID]*freezeHold{}
	}
	p.frozen[id] = h
	p.frzMu.Unlock()
	name := ContainerName(id)
	if err := p.eng.PauseContainer(ctx, name); err != nil {
		if status(err) == 0 { // no answer at all (a timeout, a lost connection): the daemon may have paused it anyway; an answer that says no (a status) did not
			p.endFreezeCall(name)
		}
		p.dropHold(id, h)
		slog.Info("workspace freeze refused", "event", "workspace_freeze", "workspace", string(id), "outcome", "not_paused")
		return nil, busyError()
	}
	if c, err := p.eng.InspectContainer(ctx, name); err != nil || c.State.Status != "paused" {
		p.endFreezeCall(name)
		p.dropHold(id, h)
		slog.Info("workspace freeze refused", "event", "workspace_freeze", "workspace", string(id), "outcome", "not_paused")
		return nil, busyError()
	}
	h.at = time.Now()
	h.mu.Lock()
	h.timer = time.AfterFunc(p.freezeLimit(), h.release)
	h.mu.Unlock()
	slog.Info("workspace frozen", "event", "workspace_freeze", "workspace", string(id), "outcome", "paused")
	return h, nil
}

func (p *Provider) dropHold(id workspace.ID, h *freezeHold) {
	p.frzMu.Lock()
	if p.frozen[id] == h {
		delete(p.frozen, id)
	}
	p.frzMu.Unlock()
}

// endFreezeCall is one unpause on a context of its own; true when the workspace is not paused afterwards (it went on, or was not paused, or is gone).
func (p *Provider) endFreezeCall(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := p.eng.UnpauseContainer(ctx, name)
	if err == nil {
		return true
	}
	s := status(err)
	return s == http.StatusConflict || s == http.StatusNotFound // not paused, or gone
}

// release ends the freeze: the unpause is tried now and, when it fails, again every retryEvery in the background; the hold stays (and Stop refuses) until it worked.
func (h *freezeHold) release() {
	h.once.Do(func() {
		h.mu.Lock()
		t := h.timer
		h.mu.Unlock()
		if t != nil {
			t.Stop()
		}
		p, name := h.p, ContainerName(h.id)
		done := func() {
			p.dropHold(h.id, h)
			slog.Info("workspace thawed", "event", "workspace_unfreeze", "workspace", string(h.id), "outcome", "running", "held_ms", time.Since(h.at).Milliseconds())
		}
		if p.endFreezeCall(name) {
			done()
			return
		}
		go func() {
			for i := 0; i < maxUnfreezeTries; i++ {
				time.Sleep(p.retryEvery())
				if p.endFreezeCall(name) {
					done()
					return
				}
			}
			p.dropHold(h.id, h)
			slog.Error("workspace still paused: the unpause did not work", "event", "workspace_unfreeze", "workspace", string(h.id), "outcome", "failed")
		}()
	})
}

// held is how long the freeze has lasted.
func (h *freezeHold) held() time.Duration { return time.Since(h.at) }

// RecoverFrozen unpauses every paused workspace container that carries this Bridge's label (a Bridge that was killed between its pause and its unpause), and says how many. Call it once at
// the start, before any workspace is served. A container of another Bridge, or one that is no workspace's harness container, is never touched.
func (p *Provider) RecoverFrozen(ctx context.Context) (int, error) {
	list, err := p.eng.ListByLabel(ctx, "cirak.bridge", p.cfg.BridgeID)
	if err != nil {
		return 0, fail(err)
	}
	n := 0
	for _, c := range list {
		if c.State != "paused" || len(c.Names) != 1 || !reWorkspaceContainer.MatchString(c.Names[0]) {
			continue
		}
		name := c.Names[0]
		if name[0] == '/' {
			name = name[1:]
		}
		if p.endFreezeCall(name) {
			n++
			slog.Info("workspace thawed at start", "event", "workspace_unfreeze", "workspace", name, "outcome", "recovered")
		}
	}
	return n, nil
}
