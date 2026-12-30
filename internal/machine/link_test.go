package machine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// NODE-N2 (slice N4, node side): the link from the node outwards dials again with growing pauses and never faster than the cap.

func TestLinkPausesDoubleToFiveMinutesAndAreSpreadByAFifth(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, 64 * time.Second, 128 * time.Second, 256 * time.Second, 300 * time.Second, 300 * time.Second}
	for i, w := range want {
		if got := linkPause(i+1, 0.5); got != w {
			t.Errorf("pause %d at the middle of the spread: %v, want %v", i+1, got, w)
		}
	}
	for n := 1; n <= 12; n++ {
		mid := linkPause(n, 0.5)
		lo, hi := linkPause(n, 0), linkPause(n, 0.999999)
		if lo != mid*8/10 || hi > 5*time.Minute || (mid < 250*time.Second && (hi < mid*119/100 || hi > mid*12/10)) {
			t.Errorf("pause %d spread: %v .. %v around %v", n, lo, hi, mid)
		}
	}
	if linkPause(0, 0.5) != time.Second || linkPause(1000, 0.5) != 300*time.Second {
		t.Error("an out of range count is clamped, not zero or huge")
	}
}

func TestTheLinkDialsAgainAfterEveryEndGrowsItsPausesAndStartsAgainAfterAStableSession(t *testing.T) {
	var mu sync.Mutex
	var pauses []time.Duration
	var states []LinkState
	clock := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	l := &Link{
		Addr:    "127.0.0.1:1",
		Now:     func() time.Time { mu.Lock(); defer mu.Unlock(); return clock },
		Spread:  func() float64 { return 0.5 },
		OnState: func(s LinkState) { mu.Lock(); states = append(states, s); mu.Unlock() },
		Sleep: func(_ context.Context, d time.Duration) error {
			mu.Lock()
			pauses = append(pauses, d)
			mu.Unlock()
			return nil
		},
	}
	l.serve = func(context.Context, string) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		switch n {
		case 1, 2, 3:
			return errors.New("refused") // never linked
		case 4:
			l.up()
			mu.Lock()
			clock = clock.Add(2 * time.Minute) // a stable session, then it ends
			mu.Unlock()
			return nil
		case 5:
			return errors.New("refused")
		}
		cancel()
		return nil
	}
	if err := l.Run(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []time.Duration{2500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, time.Second, 2 * time.Second} // the first is the first dial's own
	if len(pauses) < len(want) {
		t.Fatalf("pauses %v", pauses)
	}
	for i, w := range want {
		if pauses[i] != w {
			t.Fatalf("pause %d is %v, want %v (all %v)", i+1, pauses[i], w, pauses)
		}
	}
	if len(states) == 0 || states[0] != LinkConnecting {
		t.Fatalf("states %v", states)
	}
}

func TestTheLinkStopsAtOnceWhenTheContextEndsAndNeverDialsWithoutAnAgent(t *testing.T) {
	l := &Link{Addr: "127.0.0.1:1"}
	if err := l.Run(context.Background()); err == nil {
		t.Fatal("a link with no agent ran")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dialled := false
	l2 := &Link{Addr: "127.0.0.1:1"}
	l2.serve = func(context.Context, string) error { dialled = true; return nil }
	if err := l2.Run(ctx); err != nil || dialled {
		t.Fatalf("an ended context dialled=%v err=%v", dialled, err)
	}
}
