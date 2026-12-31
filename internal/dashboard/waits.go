package dashboard

import (
	"context"
	"sync"
	"time"
)

// PHONE-BAR (D236): the number of what waits for the person stands on Home's icon in the bar of a phone, on every page. Counting it needs the session list, which no page but Home reads, so it
// must not be a read of the Bridge on each page, and a page that does not read the Bridge must still be served when the Bridge is slow (limits_test: /audit while four data requests are held).
// So: the count is cached for waitsTTL; one background read at a time refreshes it (bounded by waitsRead); a page answers the cached figure at once, and only when the figure is older than
// three TTLs (the first page after an idle hour, a restart) it waits for the refresh, for waitsWait at most, so that it does not show an hour-old number. Home says its own exact figure (it has
// read the sessions for its page; a request to merge counts there) and gives the cache the sessions' part.
const (
	waitsTTL  = 10 * time.Second
	waitsRead = 3 * time.Second        // the longest the background read runs
	waitsWait = 250 * time.Millisecond // the longest a page waits for a very old figure
)

type waitsCache struct {
	mu   sync.Mutex
	at   time.Time
	n    int
	ok   bool
	busy chan struct{} // closed when the running refresh ends; nil when none runs
}

func (c *waitsCache) put(now time.Time, n int) {
	c.mu.Lock()
	c.at, c.n, c.ok = now, n, true
	c.mu.Unlock()
}

// countWaits is how many of the rows wait for a person (the two states Home's first block lists, archived sessions left out).
func countWaits(rows []sessionRow) (n int) {
	for _, r := range rows {
		if waitsForYou(r) {
			n++
		}
	}
	return n
}

// waitsFor is the cached number for a page that is not Home. A source that cannot answer, or none at all, leaves the figure as it was (0 at first): the bar never fails or delays a page.
func (d *dash) waitsFor(ctx context.Context) int {
	if _, none := d.src.(NullSource); none {
		return 0
	}
	c := &d.waits
	c.mu.Lock()
	now := d.now()
	age := now.Sub(c.at)
	if c.ok && age >= 0 && age < waitsTTL {
		n := c.n
		c.mu.Unlock()
		return n
	}
	if c.busy == nil {
		c.busy = make(chan struct{})
		go d.refreshWaits(context.WithoutCancel(ctx), c.busy)
	}
	done, veryStale := c.busy, !c.ok || age < 0 || age > 3*waitsTTL
	n := c.n
	c.mu.Unlock()
	if !veryStale {
		return n
	}
	t := time.NewTimer(waitsWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func (d *dash) refreshWaits(ctx context.Context, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, waitsRead)
	defer cancel()
	rows, err := d.src.Sessions(ctx)
	var n int
	if err == nil {
		list, _ := d.listRows(rows)
		n = countWaits(list)
	}
	c := &d.waits
	c.mu.Lock()
	if err == nil {
		c.n = n
	}
	c.at, c.ok = d.now(), true // a failed read is not repeated at once either: the old figure stands for a TTL
	c.busy = nil
	c.mu.Unlock()
	close(done)
}
