package machine

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"
)

// NODE-N2 (ADR-042 A2 slice N4, node side): the link from the node outwards. The node dials the main Cirak (the connection M1.1 built: a signed challenge, the pinned server key); nothing on the node listens.
// When the link ends, for any reason, the node dials again with growing pauses: 1 s doubling to five minutes, spread by a fifth either way so that many nodes do not come back in step. A link that held
// for a minute or more was a real one, and the next pause starts from 1 s again.

// LinkState is what the node knows of its link.
type LinkState string

// The states of a link.
const (
	LinkConnecting LinkState = "connecting"
	LinkLinked     LinkState = "linked"
	LinkAway       LinkState = "away"
)

const (
	linkPauseFirst  = time.Second
	linkPauseCap    = 5 * time.Minute
	linkStableAfter = time.Minute
)

// Link keeps one machine's control link to the main Cirak up.
type Link struct {
	Agent   *Agent
	Addr    string
	Sleep   func(ctx context.Context, d time.Duration) error // default: a timer that the context cuts short
	Now     func() time.Time
	Spread  func() float64 // in [0,1)
	OnState func(LinkState)

	serve func(ctx context.Context, addr string) error // a test replaces the dial

	mu       sync.Mutex
	linkedAt time.Time // when the current session came up (zero: it has not)
}

// up is called when the link is up.
func (l *Link) up() {
	l.mu.Lock()
	l.linkedAt = l.clock()
	l.mu.Unlock()
	l.state(LinkLinked)
}

func (l *Link) clock() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Link) state(s LinkState) {
	if l.OnState != nil {
		l.OnState(s)
	}
}

// Run links, and links again, until the context ends. It returns an error only when it cannot start at all (no agent).
func (l *Link) Run(ctx context.Context) error {
	serve := l.serve
	if serve == nil {
		if l.Agent == nil {
			return errors.New("machine: a link needs an agent")
		}
		l.Agent.up = l.up
		serve = l.Agent.Serve
	}
	now, spread, sleep := l.Now, l.Spread, l.Sleep
	if now == nil {
		now = time.Now
	}
	if spread == nil {
		spread = rand.Float64
	}
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	n := 0
	// the first dial is spread too: many nodes that start together (a power cut) do not dial together
	if sleep(ctx, time.Duration(spread()*float64(5*time.Second))) != nil {
		l.state(LinkAway)
		return nil
	}
	for ctx.Err() == nil {
		l.state(LinkConnecting)
		l.mu.Lock()
		l.linkedAt = time.Time{}
		l.mu.Unlock()
		_ = serve(ctx, l.Addr) // an error and a clean end are the same to the link: the pause follows
		if ctx.Err() != nil {
			break
		}
		l.state(LinkAway)
		l.mu.Lock()
		at := l.linkedAt
		l.mu.Unlock()
		if !at.IsZero() && now().Sub(at) >= linkStableAfter { // held for a minute from the moment it was up, not from the dial
			n = 0
		}
		n++
		if sleep(ctx, linkPause(n, spread())) != nil {
			break
		}
	}
	l.state(LinkAway)
	return nil
}

// linkPause is the pause before dial number n (1 is the first retry): 1 s doubling to five minutes, spread by u in [0,1) to plus or minus a fifth.
func linkPause(n int, u float64) time.Duration {
	if n < 1 {
		n = 1
	}
	d := linkPauseFirst
	for i := 1; i < n && d < linkPauseCap; i++ {
		d *= 2
	}
	if d > linkPauseCap {
		d = linkPauseCap
	}
	if u < 0 {
		u = 0
	} else if u >= 1 {
		u = 0.999999
	}
	if d = d * time.Duration(800+int(400*u)) / 1000; d > linkPauseCap {
		d = linkPauseCap // the spread never takes a pause over the cap
	}
	return d
}
