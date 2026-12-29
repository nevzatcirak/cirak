package execution

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// CONSOLE-S5a (task #2388): the manager tells one observer, once, each time an execution's state changes, with the session's title. It is the only thing the History
// store needs from the execution package; it adds no wait, no lock and no failure to a run.

type titled struct{ *fake }

func (t titled) Get(ctx context.Context, id string) (opencode.Session, error) {
	s, err := t.fake.Get(ctx, id)
	s.Title = "Fix retry\nsecond line"
	return s, err
}

type seen struct {
	mu sync.Mutex
	ev []Event
}

func (s *seen) add(e Event) { s.mu.Lock(); s.ev = append(s.ev, e); s.mu.Unlock() }
func (s *seen) states() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.ev {
		out = append(out, e.Execution.State)
	}
	return out
}

func TestTheObserverSeesEachStateOnceInOrderWithTheTitle(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(titled{f}, 2*time.Second, 2*time.Millisecond)
	t.Cleanup(m.Close)
	var o seen
	m.SetObserver(o.add)
	x, err := m.Send(context.Background(), "ses_test", "test", "obs-key-1")
	if err != nil {
		t.Fatal(err)
	}
	complete(f, x.MessageID, "tool-calls", "")
	waitState(t, m, x.ID, "running")
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
	got := o.states()
	want := []string{"submitting", "running", "completed"}
	if len(got) != len(want) {
		t.Fatalf("states %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("states %v, want %v", got, want)
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	last := o.ev[len(o.ev)-1]
	if last.Execution.ID != x.ID || last.Execution.SessionID != "opencode:ses_test" || last.Title != "Fix retry\nsecond line" {
		t.Fatalf("%+v", last)
	}
	if o.ev[0].Title != "" {
		t.Fatalf("the title is not known at admission: %q", o.ev[0].Title)
	}
}

func TestAnObserverThatPanicsNeverStopsTheRun(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	m.SetObserver(func(Event) { panic("the history store broke") })
	x, err := m.Send(context.Background(), "ses_test", "test", "obs-key-2")
	if err != nil {
		t.Fatal(err)
	}
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
}

func TestNoObserverChangesNothing(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	x, err := m.Send(context.Background(), "ses_test", "test", "obs-key-3")
	if err != nil {
		t.Fatal(err)
	}
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
	m.SetObserver(nil) // removing one that was never set is fine
}

func TestAnObserverSetLateSeesTheNextChangesOnly(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	x, err := m.Send(context.Background(), "ses_test", "test", "obs-key-4")
	if err != nil {
		t.Fatal(err)
	}
	complete(f, x.MessageID, "tool-calls", "")
	waitState(t, m, x.ID, "running")
	var o seen
	m.SetObserver(o.add)
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
	if got := o.states(); len(got) != 1 || got[0] != "completed" {
		t.Fatalf("%v", got)
	}
}

func TestAChangeThatKeepsTheStateIsNotAnEvent(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	var o seen
	m.SetObserver(o.add)
	x, err := m.Send(context.Background(), "ses_test", "test", "obs-key-5")
	if err != nil {
		t.Fatal(err)
	}
	complete(f, x.MessageID, "tool-calls", "")
	waitState(t, m, x.ID, "running")
	// the liveness and reconcile passes touch the view many times while the state stays running
	for i := 0; i < 20; i++ {
		if _, err := m.Snapshot(context.Background(), x.ID); err != nil {
			t.Fatal(err)
		}
	}
	complete(f, x.MessageID, "stop", "")
	waitState(t, m, x.ID, "completed")
	if got := o.states(); len(got) != 3 {
		t.Fatalf("%v", got)
	}
}
