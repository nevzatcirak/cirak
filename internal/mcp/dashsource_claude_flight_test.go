package mcp

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// R878-FIX-1: the Claude root discovery is single-flight WITHOUT a lock across the native call, waiters leave on their own
// context, one caller's cancellation never poisons the shared result, and a root-admitted session is served by the timeline
// and the expand path as well as by detail.

// blockingRootClaude blocks ListByRoot until released (or until the caller's context ends, like a discovery that checks its
// context between filesystem calls), so a test can hold a discovery open.
type blockingRootClaude struct {
	*fakeRootClaude
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingRootClaude) ListByRoot(ctx context.Context) ([]claudecode.Session, error) {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
		return b.fakeRootClaude.ListByRoot(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func dashBlockingEnv(t *testing.T) (*discoveryEnv, *blockingRootClaude, dashboard.Source) {
	t.Helper()
	e := newDiscoveryEnv(t, false)
	base := newFakeClaude()
	base.sess = nil
	b := &blockingRootClaude{
		fakeRootClaude: &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}},
		started:        make(chan struct{}), release: make(chan struct{}),
	}
	t.Cleanup(func() {
		select {
		case <-b.release:
		default:
			close(b.release)
		}
	})
	e.s.Claude = b
	e.s.Policy.EnableClaudeRootAdmission()
	return e, b, e.s.DashboardSource(nil)
}

// within fails the test when fn does not return inside d.
func returnsWithin(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %v while a Claude discovery hangs", what, d)
	}
}

func TestDashboardOtherCallersAreNotBlockedWhileAClaudeDiscoveryHangs(t *testing.T) {
	e, b, src := dashBlockingEnv(t)
	b.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	go func() { _, _ = src.Sessions(context.Background()) }() // the first caller starts the discovery and waits
	select {
	case <-b.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the discovery did not start")
	}
	returnsWithin(t, time.Second, "Health", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		if _, err := src.Health(ctx); err != nil {
			t.Errorf("Health: %v", err)
		}
	})
	returnsWithin(t, 2*time.Second, "Sessions", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		rows, err := src.Sessions(ctx)
		if err != nil {
			t.Errorf("Sessions must not fail because the Claude part is unavailable: %v", err)
			return
		}
		var oc int
		for _, r := range rows {
			if r.Harness == "opencode" {
				oc++
			}
		}
		if oc != 1 || len(claudeRowIDs(rows)) != 0 {
			t.Errorf("rows while the discovery hangs: opencode=%d claude=%v, want the OpenCode row and no Claude row", oc, claudeRowIDs(rows))
		}
	})
	returnsWithin(t, time.Second, "SessionDetail of an unlisted Claude id", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		if _, err := src.SessionDetail(ctx, "claudecode", "66666666-6666-4666-8666-666666666666"); err != dashboard.ErrNotFound {
			t.Errorf("detail = %v, want ErrNotFound (fail closed)", err)
		}
	})
}

func TestDashboardACancelledCallerDoesNotPoisonTheSharedDiscovery(t *testing.T) {
	e, b, src := dashBlockingEnv(t)
	advance := dashClock(src)
	_ = advance
	b.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := make(chan struct{})
	go func() { _, _ = src.Sessions(ctxA); close(doneA) }()
	select {
	case <-b.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the discovery did not start")
	}
	cancelA() // the first client disconnects while the discovery is running
	select {
	case <-doneA:
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled caller did not return")
	}
	close(b.release) // the discovery can now finish: it is the shared one, not the cancelled caller's
	ctxB, cancelB := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelB()
	rows, err := src.Sessions(ctxB)
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 1 {
		t.Fatalf("after another client's cancellation the next request sees %v, want the admitted session", ids)
	}
	h, err := src.Health(ctxB)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range h.Reach {
		if r.Harness == "claudecode" && r.State != "reachable" {
			t.Fatalf("claudecode reachability = %q after a cancelled caller, want reachable", r.State)
		}
	}
}

func TestDashboardTimelineAndExpandServeARootAdmittedClaudeSession(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	f.history = claudecode.ReadResult{Records: []claudecode.Record{
		{Seq: 1, Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", Name: "Read", Input: `{"file":"x"}`}},
	}}
	ctx := context.Background()
	idA := "44444444-4444-4444-8444-444444444444"
	idB := "66666666-6666-4666-8666-666666666666"
	if _, err := src.SessionTimeline(ctx, "claudecode", idA, dashboard.TimelinePage{}); err != nil {
		t.Fatalf("timeline of a root-admitted session: %v", err)
	}
	tl, err := src.SessionTimeline(ctx, "claudecode", idA, dashboard.TimelinePage{Expand: "rec_1"})
	if err != nil || tl.Expanded == nil {
		t.Fatalf("expand of a root-admitted session = %+v, %v", tl, err)
	}
	if _, err := src.SessionTimeline(ctx, "claudecode", idB, dashboard.TimelinePage{}); err != dashboard.ErrNotFound {
		t.Fatalf("timeline of a refused id = %v, want ErrNotFound", err)
	}
	if _, err := src.SessionTimeline(ctx, "claudecode", idB, dashboard.TimelinePage{Expand: "rec_1"}); err != dashboard.ErrNotFound {
		t.Fatalf("expand of a refused id = %v, want ErrNotFound", err)
	}
}

func TestDashboardListsASessionInBothTheACLAndTheRootListingOnce(t *testing.T) {
	e := newDiscoveryEnv(t, true) // claudeGlobal is an explicit acl.sessions entry
	base := newFakeClaude()
	f := &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}}
	f.list = []claudecode.Session{{ID: claudeGlobal, Root: mustDir(t, e.root, "dup")}}
	e.s.Claude = f
	e.s.Policy.EnableClaudeRootAdmission()
	rows, err := e.s.DashboardSource(nil).Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 1 {
		t.Fatalf("a session in the ACL and in the root listing appears %d times: %v", len(ids), ids)
	}
}

func TestDashboardHealthSaysBudgetWhenTheDiscoveryOutlivesItsBudget(t *testing.T) {
	e, b, src := dashBlockingEnv(t)
	advance := dashClock(src)
	b.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	go func() { _, _ = src.Sessions(context.Background()) }()
	select {
	case <-b.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the discovery did not start")
	}
	state := func() string {
		h, err := src.Health(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range h.Reach {
			if r.Harness == "claudecode" {
				return r.State
			}
		}
		return ""
	}
	if s := state(); s != "not read" {
		t.Fatalf("while the first discovery runs inside its budget the state is %q, want not read", s)
	}
	advance(claudeDiscoveryBudget + time.Second)
	if s := state(); s != "unavailable (budget)" {
		t.Fatalf("a discovery past its budget shows %q, want unavailable (budget)", s)
	}
}
