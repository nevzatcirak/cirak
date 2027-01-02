package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/crafts"
)

// ONE-AGENT (#3213, D267 point 1): an OpenCode session that Cirak drives is an agent like a Claude Code one, with a scientist's name of the desk's list and its face, never its raw title or id.
//
// The name is the session's title when that is a name of the list and it is free; else a name of the list chosen by the hash of the session's id (startName). It is
// KEPT without a store: it is a function of the pool of sessions and of the project agents' names, taken in the order the sessions BEGAN (oldest first; the id is only the tie-breaker: OpenCode's
// ids are made in descending order and Claude Code's are random, so the id's order is no order of age). So a session that is new comes after every older one and takes no name of theirs, and the
// name is the same at every request and after a restart. What cannot be kept without a store: a session that is ARCHIVED or DELETED frees its name for a younger session whose start name was the same (a collision: one pair in the list's length).
//
// FIX-3245 (#3255): every page reads these names from one place (dash.sessionNames): the same pool, the same order.

// errPoolUnread is the build of the names that found no list: nothing is named and nothing is cached.
var errPoolUnread = errors.New("the list of sessions was not read")

// nameIn is what a session gives to its naming.
type nameIn struct {
	ID, Title string
	Created   time.Time // zero when not known: such a session comes after every session of a known time
}

// sessionAgentNames names the sessions; taken are the names already in the place (the project agents'). The result is by session id.
func sessionAgentNames(pool []nameIn, taken map[string]bool) map[string]string {
	rows := make([]nameIn, 0, len(pool))
	for _, r := range pool {
		if r.ID != "" {
			rows = append(rows, r)
		}
	}
	sort.SliceStable(rows, func(a, b int) bool {
		x, y := rows[a], rows[b]
		if x.Created.IsZero() != y.Created.IsZero() {
			return !x.Created.IsZero()
		}
		if !x.Created.Equal(y.Created) {
			return x.Created.Before(y.Created)
		}
		return x.ID < y.ID
	})
	used := map[string]bool{}
	for n := range taken {
		used[n] = true
	}
	out := map[string]string{}
	for _, r := range rows {
		if _, done := out[r.ID]; done {
			continue
		}
		name := ""
		if t := strings.ToLower(strings.TrimSpace(r.Title)); crafts.Gloss(t) != "" && !used[t] {
			name = t
		} else {
			name = startName(r.ID, used)
		}
		used[name] = true
		out[r.ID] = name
	}
	return out
}

// sessionNames is the one place the names of the sessions are made: the pool is the Bridge's whole list of sessions for the person (both harnesses, as the page lists them: archived ones are not asked for), read once and bounded
// and kept for a second as every model is; taken are the raw names of the project agents. Home and the map read this map and no other.
func (d *dash) sessionNames(ctx context.Context, taken []string) map[string]string {
	ts := make([]string, 0, len(taken))
	for _, n := range taken {
		ts = append(ts, strings.ToLower(n))
	}
	sort.Strings(ts)
	build := func(c context.Context) ([]byte, error) {
		var pool []nameIn
		if d.src != nil {
			rows, ok := d.liveSessionRowsRead(c)
			if !ok { // FIX-3245-2 (B's P3-2 of #3261): a list that could not be read names nobody and is not kept, not even for a second
				return nil, errPoolUnread
			}
			for _, r := range rows {
				pool = append(pool, nameIn{ID: r.ID, Title: r.Title, Created: r.Created})
			}
		}
		tk := map[string]bool{}
		for _, n := range ts {
			tk[n] = true
		}
		return json.Marshal(d.names.names(pool, tk, d.nowOrReal()))
	}
	var body []byte
	var err error
	if d.models == nil { // a bare page has no cache
		body, err = build(ctx)
	} else {
		var m modelResult
		key := "names\x00" + strings.Join(ts, ",")
		m, err = d.model(ctx, key, build)
		body = m.body
		if errors.Is(err, errPoolUnread) { // a list that was not read is not kept, not even for a second (B's P3-2 of #3261)
			person, _ := access.PersonFrom(ctx)
			d.models.forget(person + "\x01" + key)
		}
	}
	out := map[string]string{}
	if err == nil {
		_ = json.Unmarshal(body, &out)
	}
	return out
}

// startName is the name a session starts from: the list's name at the hash of its id, or the next free one after it. Two sessions share a start name only by chance (one in the list's length), so
// a session that leaves frees a name for a younger session only when that one had to move on because of it.
func startName(id string, used map[string]bool) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	n := len(crafts.List)
	for i := 0; i < n; i++ {
		if name := crafts.List[(int(h.Sum32())%n+i)%n].Name; !used[name] {
			return name
		}
	}
	for i := 2; ; i++ { // every name is taken: a numbered one, as the project agents' are
		if name := crafts.List[int(h.Sum32())%n].Name + "-" + strconv.Itoa(i); !used[name] {
			return name
		}
	}
}

// nameOf is the session's name from the one map; a session the pool did not hold (the list could not be read in time) gets the next free name of the list, so that a row is never nameless.
func nameOf(given map[string]string, id, title string) string {
	if n := given[id]; n != "" {
		return n
	}
	used := map[string]bool{}
	for _, n := range given {
		used[n] = true
	}
	return sessionAgentNames([]nameIn{{ID: id, Title: title}}, used)[id]
}

// sessionPlace is where a session works: the folder's name, or "" when it has none (the row says "no project").
func sessionPlace(root string) string {
	if root == "" || !strings.HasPrefix(root, "/") {
		return ""
	}
	if b := path.Base(path.Clean(root)); b != "/" && b != "." {
		return b
	}
	return ""
}

// nowOrReal is the page's clock; a bare page (a test's) has none.
func (d *dash) nowOrReal() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}
