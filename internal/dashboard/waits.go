package dashboard

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// PHONE-BAR (D236): the number of what waits for the person stands on Home's icon in the bar of a phone, on every page. Counting it needs the session list, which no page but Home reads, so it
// must not be a read of the Bridge on each page, and a page that does not read the Bridge must still be served when the Bridge is slow (limits_test: /audit while four data requests are held).
// So: the count is cached for waitsTTL; one background read at a time refreshes it (bounded by waitsRead); a page answers the cached figure at once, and only when the figure is older than
// three TTLs (the first page after an idle hour, a restart) it waits for the refresh, for waitsWait at most, so that it does not show an hour-old number. Home says its own exact figure (it has
// read the sessions and the requests to merge for its page) and gives the cache both parts.
// FIX-2921 (D241): the number is what Home shows as waiting, on every page: the sessions that wait AND the requests to merge. Two parts, each read in the background; a part that cannot be read
// keeps the last number that was known (it does not drop to nothing), so a request to merge never blinks out of the bar because the Bridge was slow once.
const (
	waitsTTL  = 10 * time.Second
	waitsRead = 3 * time.Second        // the longest the background read runs
	waitsWait = 250 * time.Millisecond // the longest a page waits for a very old figure
)

// waitsRefreshKey marks the context of the bar's own background read (a Source can tell it from the read of a page).
type waitsRefreshKey struct{}

type waitsCache struct {
	mu   sync.Mutex
	at   time.Time
	n    int // the sessions that wait
	m    int // the requests to merge that wait
	ok   bool
	busy chan struct{} // closed when the running refresh ends; nil when none runs
}

// put is Home's own figure: the sessions that wait, and the requests to merge when Home could read them (mergesKnown), else that part stays as it was.
func (c *waitsCache) put(now time.Time, n, m int, mergesKnown bool) {
	c.mu.Lock()
	c.at, c.n, c.ok = now, n, true
	if mergesKnown {
		c.m = m
	}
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
	if _, none := d.src.(NullSource); none && d.projects == nil {
		return 0
	}
	c := &d.waits
	c.mu.Lock()
	now := d.now()
	age := now.Sub(c.at)
	if c.ok && age >= 0 && age < waitsTTL {
		n := c.n + c.m
		c.mu.Unlock()
		return n
	}
	if c.busy == nil {
		c.busy = make(chan struct{})
		go d.refreshWaits(context.WithValue(context.WithoutCancel(ctx), waitsRefreshKey{}, true), c.busy)
	}
	done, veryStale := c.busy, !c.ok || age < 0 || age > 3*waitsTTL
	n := c.n + c.m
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
	return c.n + c.m
}

func (d *dash) refreshWaits(ctx context.Context, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, waitsRead)
	defer cancel()
	var n, m int
	var err, merr error = nil, errors.New("no requests to merge are read")
	if _, none := d.src.(NullSource); none {
		err = errors.New("no sessions are read")
	} else {
		var rows []Session
		if rows, err = d.src.Sessions(ctx); err == nil {
			list, _ := d.listRows(rows)
			n = countWaits(list)
		}
	}
	if d.projects != nil {
		var pm ProjectPagesModel
		if pm, merr = d.projects.ProjectPages(ctx); merr == nil {
			_, m = homeMerges(i18n.EN, pm, d.now()) // the count only (LANG-2b gave homeMerges the page's language)
		}
	}
	c := &d.waits
	c.mu.Lock()
	if err == nil {
		c.n = n
	}
	if merr == nil {
		c.m = m
	}
	c.at, c.ok = d.now(), true // a failed read is not repeated at once either: the old figure stands for a TTL
	c.busy = nil
	c.mu.Unlock()
	close(done)
}
