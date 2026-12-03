package mcp

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// DASH-CLAUDE-TESTS (#897 P3-1): two properties of the R878-FIX-1 single-flight that the first concurrency tests did
// not pin. (a) A caller whose own deadline ends while a STALE re-discovery is still running gets no IDs (fail closed),
// never the last cached set beyond claudeRootTTL ("at most 2 s, never beyond", CONTRACTS); (b) while one discovery is in
// flight every other caller joins it, so the native listing is called exactly once (a hang costs one goroutine, not one
// per request).

// flightRootClaude is a root listing whose calls can be counted and made to block from a given call number onward.
type flightRootClaude struct {
	*fakeRootClaude
	mu            sync.Mutex
	calls         int
	concurrent    int
	maxConcurrent int
	blockFrom     int
	blocked       chan struct{} // closed when the first blocking ListByRoot starts
	released      chan struct{} // closed by release to let the blocked calls finish
	unblocked     chan struct{} // closed when a blocked call leaves its select
	blockOnce     sync.Once
	releaseOnce   sync.Once
	unblockOnce   sync.Once
}

func newFlightRootClaude() *flightRootClaude {
	base := newFakeClaude()
	base.sess = nil
	return &flightRootClaude{
		fakeRootClaude: &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}},
		blocked:        make(chan struct{}),
		released:       make(chan struct{}),
		unblocked:      make(chan struct{}),
	}
}

func (f *flightRootClaude) ListByRoot(ctx context.Context) ([]claudecode.Session, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.concurrent++
	if f.concurrent > f.maxConcurrent {
		f.maxConcurrent = f.concurrent
	}
	block := f.blockFrom > 0 && n >= f.blockFrom
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.concurrent--
		f.mu.Unlock()
	}()
	if !block {
		return f.fakeRootClaude.ListByRoot(ctx)
	}
	f.blockOnce.Do(func() { close(f.blocked) })
	select {
	case <-f.released:
	case <-ctx.Done():
		f.unblockOnce.Do(func() { close(f.unblocked) })
		return nil, ctx.Err()
	}
	f.unblockOnce.Do(func() { close(f.unblocked) })
	return f.fakeRootClaude.ListByRoot(ctx)
}

func (f *flightRootClaude) blockCallsFrom(n int) {
	f.mu.Lock()
	f.blockFrom = n
	f.mu.Unlock()
}

func (f *flightRootClaude) release() {
	f.releaseOnce.Do(func() { close(f.released) })
}

func (f *flightRootClaude) stats() (calls, maxConcurrent int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.maxConcurrent
}

func dashFlightEnv(t *testing.T) (*discoveryEnv, *flightRootClaude, dashboard.Source) {
	t.Helper()
	e := newDiscoveryEnv(t, false)
	f := newFlightRootClaude()
	e.s.Claude = f
	e.s.Policy.EnableClaudeRootAdmission()
	t.Cleanup(f.release)
	return e, f, e.s.DashboardSource(nil)
}

func waitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not happen within 5s", what)
	}
}

// TestDashboardStaleClaudeDiscoveryFailsClosedOnACallerDeadline pins (a): once claudeRootTTL has passed and the
// re-discovery hangs, a caller whose context ends sees no Claude row and NOT_FOUND for the previously admitted session.
func TestDashboardStaleClaudeDiscoveryFailsClosedOnACallerDeadline(t *testing.T) {
	e, f, src := dashFlightEnv(t)
	advance := dashClock(src)
	idA := "44444444-4444-4444-8444-444444444444"
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	f.blockCallsFrom(2) // the first discovery succeeds; the stale re-discovery blocks

	rows, err := src.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 1 {
		t.Fatalf("first discovery listed %v, want the admitted session", ids)
	}
	advance(claudeRootTTL + time.Second)

	detailCtx, detailCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer detailCancel()
	if _, err := src.SessionDetail(detailCtx, "claudecode", idA); err != dashboard.ErrNotFound {
		t.Errorf("detail after the TTL with a hanging re-discovery = %v, want ErrNotFound (fail closed, not the stale cache)", err)
	}
	waitSignal(t, f.blocked, "the stale re-discovery")

	timelineCtx, timelineCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer timelineCancel()
	if _, err := src.SessionTimeline(timelineCtx, "claudecode", idA, dashboard.TimelinePage{}); err != dashboard.ErrNotFound {
		t.Errorf("timeline after the TTL with a hanging re-discovery = %v, want ErrNotFound (fail closed, not the stale cache)", err)
	}

	listCtx, listCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer listCancel()
	rows, err = src.Sessions(listCtx)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 0 {
		t.Errorf("Sessions after the TTL with a hanging re-discovery listed %v, want no Claude row (fail closed)", ids)
	}
}

// TestDashboardClaudeDiscoveryIsSingleFlightWhileBlocked pins (b): the concurrent callers of the shared primitive leave
// exactly one native listing in flight.
func TestDashboardClaudeDiscoveryIsSingleFlightWhileBlocked(t *testing.T) {
	e, f, src := dashFlightEnv(t)
	d := src.(*dashSource)
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	f.blockCallsFrom(1)

	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _ = d.rootClaude(context.Background())
		}()
	}
	close(start)
	waitSignal(t, f.blocked, "the first discovery")
	// A small bounded wait so every caller reaches rootClaude; the discovery stays blocked until release.
	time.Sleep(200 * time.Millisecond)
	calls, maxConcurrent := f.stats()
	if calls != 1 {
		t.Errorf("ListByRoot calls while one discovery is blocked = %d, want exactly 1 (single-flight)", calls)
	}
	if maxConcurrent != 1 {
		t.Errorf("concurrent ListByRoot calls = %d, want exactly 1 (single-flight)", maxConcurrent)
	}
	f.release()
	wg.Wait()
}
