package dashboard

import (
	"sort"
	"strconv"
)

// ADR-023 A2 S3: the sessions list is grouped by repository, the session's root (the ADR-033 project name will replace it when a source holds
// one). groupRows is a pure function of the already normalized rows: each row lands in exactly one group, a group is only built from its rows (so
// no group is empty), the counts sum to the number of rows, the groups are ordered by the newest activity of their rows (newest first, a row
// without a time is oldest, ties by the full root) and the rows keep the list's own order. The list script groups the JSON model the same way, so
// the two renderings agree (a test compares them).

// unrootedLabel is the heading of the group of sessions that have no root.
const unrootedLabel = "No repository path"

// sessionGroup is one group of the list: its heading, the count line, and its rows.
type sessionGroup struct {
	Anchor   string // grp-1, grp-2, ...: the id of the heading, by position
	Root     string // the full root, the heading's title ("" for the group without one)
	Label    string // the shortened root of the group's rows, or unrootedLabel
	CountTxt string // "1 session" or "N sessions"
	Rows     []sessionRow
	newest   string // the largest LastISO of the rows ("" when none has a time)
}

func sessionsCount(n int) string {
	if n == 1 {
		return "1 session"
	}
	return strconv.Itoa(n) + " sessions"
}

func groupRows(rows []sessionRow) []sessionGroup {
	byRoot := map[string]*sessionGroup{}
	var order []*sessionGroup
	for _, r := range rows {
		g := byRoot[r.Root]
		if g == nil {
			g = &sessionGroup{Root: r.Root, Label: r.PathShort}
			if r.Root == "" {
				g.Label = unrootedLabel
			}
			byRoot[r.Root] = g
			order = append(order, g)
		}
		g.Rows = append(g.Rows, r)
		if r.LastISO > g.newest {
			g.newest = r.LastISO
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].newest != order[j].newest {
			return order[i].newest > order[j].newest
		}
		return order[i].Root < order[j].Root
	})
	out := make([]sessionGroup, len(order))
	for i, g := range order {
		g.Anchor = "grp-" + strconv.Itoa(i+1)
		g.CountTxt = sessionsCount(len(g.Rows))
		out[i] = *g
	}
	return out
}
