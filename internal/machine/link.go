package machine

import (
	"context"
	"errors"
	"time"
)

// NODE-N2 (slice N4, node side): the link from the node outwards. STUB.

// LinkState is what the node knows of its link.
type LinkState string

// The states of a link.
const (
	LinkConnecting LinkState = "connecting"
	LinkLinked     LinkState = "linked"
	LinkAway       LinkState = "away"
)

// Link keeps one machine's control link to the main Cirak up, dialling again with growing pauses.
type Link struct {
	Agent   *Agent
	Addr    string
	Sleep   func(ctx context.Context, d time.Duration) error
	Now     func() time.Time
	Spread  func() float64
	OnState func(LinkState)

	serve func(ctx context.Context, addr string) error
}

// Run links until the context ends.
func (l *Link) Run(ctx context.Context) error { return errors.New("not built") }

// linkPause is the pause before dial number n (1 is the first retry): 1 s doubling to five minutes, spread by u in [0,1) to plus or minus a fifth.
func linkPause(n int, u float64) time.Duration { return 0 }
