package execution

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// FLAKE-LIVENESS (task #2381). A probe reads the native history first and takes ObservedAt from the clock afterwards (reconcile.go, lnow): its observation is never
// later than its stamp, but its data can be older than the stamp. So a wait for "an observation stamped at or after T" can return a probe that read the native
// history before the test wrote it. TestLivenessHostileNativeJSON waited that way and failed now and then in the race run with `progress <nil> after observation`.

// progressObservedAfter is the wait of TestLivenessHostileNativeJSON: an observation stamped at or after `after` that carries the progress the test wrote.
func progressObservedAfter(after time.Time) func(Execution) bool {
	return func(x Execution) bool {
		// the progress is what tells that the probe read the parts: a stamp alone does not, since a probe stamps after it reads
		return x.Liveness != nil && !x.Liveness.ObservedAt.Before(after) && x.Liveness.LastNativeProgressAt != nil
	}
}

// gatedRunner holds one probe at its last native read (Permissions), after its history read and before its stamp.
type gatedRunner struct {
	*fake
	mu      sync.Mutex
	armed   bool
	entered chan struct{}
	release chan struct{}
}

func (g *gatedRunner) Permissions(ctx context.Context) ([]opencode.Permission, error) {
	g.mu.Lock()
	hold := g.armed
	g.armed = false
	g.mu.Unlock()
	if hold {
		close(g.entered)
		<-g.release
	}
	return g.fake.Permissions(ctx)
}

// The interleaving of the flake, made to happen every time: a probe reads the history before the parts exist, the test writes them and moves the clock, then the
// probe takes its stamp. The wait must not take that probe's observation as the one that saw the parts.
func TestTheHostileJSONWaitIgnoresAProbeThatReadBeforeTheParts(t *testing.T) {
	f := &fake{status: "idle"}
	g := &gatedRunner{fake: f, entered: make(chan struct{}), release: make(chan struct{})}
	start := time.Now()
	clock := &fakeClock{t: start}
	m := NewWithTiming(g, time.Minute, 2*time.Millisecond)
	m.clock = clock.Now
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "fixture", "gated-key")
	if err != nil {
		t.Fatal(err)
	}
	setStatus(f, &opencode.Status{Type: "busy", Attempt: json.RawMessage(`"x"`), Next: json.RawMessage(`-5`)})
	waitLiveness(t, m, x.ID, func(x Execution) bool { return x.Liveness != nil && x.Liveness.NativeStatus == "busy" })
	g.mu.Lock()
	g.armed = true
	g.mu.Unlock()
	select {
	case <-g.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no probe reached the gate")
	}
	valid := start.Add(-time.Minute)
	assistant(f, x.MessageID, ms(start.Add(time.Hour)), 0, "", "", textPart(valid))
	clock.Advance(time.Millisecond)
	observedAfter := clock.Now()
	close(g.release)
	got := waitLiveness(t, m, x.ID, progressObservedAfter(observedAfter))
	l := got.Liveness
	if l.LastNativeProgressAt == nil || !l.LastNativeProgressAt.Equal(time.UnixMilli(ms(valid))) || l.LastNativeProgressAt.After(l.ObservedAt) {
		t.Fatalf("the wait took a probe that read before the parts: progress %v, observed %v", l.LastNativeProgressAt, l.ObservedAt)
	}
}
