package machine

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// NODE-N2: two Cirak in one test, on loopback. The main one has the hub and the pairing; the node has only its identity directory and its link. Nothing listens that did not before: the hub's listener is
// the one of M1.1 (loopback only), the node dials out.

func TestTwoCirakOnLoopbackJoinLinkGoAwayAreRemovedAndMayJoinAgain(t *testing.T) {
	r := newPairRig(t) // the main Cirak
	r.p.gap = 48 * time.Hour
	nodeDir := filepath.Join(t.TempDir(), "node") // the node's own state directory

	join := func(code string) Joined {
		t.Helper()
		type res struct {
			j   Joined
			err error
		}
		done := make(chan res, 1)
		go func() { j, err := Join(context.Background(), r.opts(code, "laptop")); done <- res{j, err} }()
		if err := r.approve("laptop"); err != nil {
			t.Fatal(err)
		}
		out := <-done
		if out.err != nil {
			t.Fatal(out.err)
		}
		return out.j
	}
	startLink := func(j Joined) (stop func(), states func() []LinkState) {
		t.Helper()
		agent, err := AgentFromJoined(j, newFake("docker"), nil)
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var seen []LinkState
		l := &Link{Agent: agent, Addr: r.addr, OnState: func(s LinkState) { mu.Lock(); seen = append(seen, s); mu.Unlock() },
			Sleep: func(ctx context.Context, _ time.Duration) error { time.Sleep(5 * time.Millisecond); return ctx.Err() }}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- l.Run(ctx) }()
		t.Cleanup(cancel)
		return func() { cancel(); <-done }, func() []LinkState { mu.Lock(); defer mu.Unlock(); return append([]LinkState(nil), seen...) }
	}

	code, _, err := r.p.NewCode("default")
	if err != nil {
		t.Fatal(err)
	}
	j := join(code)
	if err := SaveJoined(nodeDir, j); err != nil {
		t.Fatal(err)
	}
	j, err = LoadJoined(nodeDir) // the node starts from what it saved, as after a restart
	if err != nil {
		t.Fatal(err)
	}
	stop, states := startLink(j)
	r.waitConnected(t, "laptop", true)
	if m := r.info(t, "laptop"); m.State != "connected" || m.RemoveAfterDays != 30 {
		t.Fatalf("the main one sees %+v", m)
	}
	if st := states(); len(st) < 2 || st[0] != LinkConnecting || st[len(st)-1] != LinkLinked {
		t.Fatalf("the node's states %v", st)
	}
	// the node goes away; the main one counts
	stop()
	r.waitAway(t, "laptop")
	r.p.Tick(r.now())
	r.advance(10 * day)
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.State != "away" || !near(m.AwayS, int64(10*day/time.Second), 5) {
		t.Fatalf("%+v", m)
	}
	// it comes back by itself: the clock is zero again
	stop, _ = startLink(j)
	r.waitConnected(t, "laptop", true)
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.AwayS != 0 {
		t.Fatalf("%+v", m)
	}
	stop()
	r.waitAway(t, "laptop")
	// away for good: removed after the 30 days; the node's link is refused like a stranger's
	r.p.Tick(r.now())
	r.advance(31 * day)
	if got := r.p.Tick(r.now()); len(got) != 1 {
		t.Fatalf("not removed: %v", got)
	}
	stop, states = startLink(j)
	time.Sleep(150 * time.Millisecond)
	if r.h.Connected("laptop") {
		t.Fatal("a removed machine linked")
	}
	if st := states(); len(st) == 0 || st[len(st)-1] == LinkLinked {
		t.Fatalf("the node believes it is linked: %v", st)
	}
	stop()
	// the same name joins again with a new code, from a node directory that is gone: nothing was left behind
	code2, _, err := r.p.NewCode("default")
	if err != nil {
		t.Fatal(err)
	}
	j2 := join(code2)
	stop, _ = startLink(j2)
	defer stop()
	r.waitConnected(t, "laptop", true)
}
