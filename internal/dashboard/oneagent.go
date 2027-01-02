package dashboard

import (
	"path"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// ONE-AGENT (#3213, D267 point 1): an OpenCode session that Cirak drives is an agent like a Claude Code one, with a scientist's name of the desk's list and its face, never its raw title or id.
//
// The name is the session's title when that is a name of the list and it is free; else the craft of the title's words that is free, else the next free name of the list (crafts.Pick). It is
// KEPT without a store: it is a function of the session's id alone and of who else is on the page (the names of the project agents, then the sessions in the order of their ids), so it is the
// same at every request and after a restart, and one name stands once in one place. A session older in id order never changes its name when a newer one comes.

// sessionAgentNames names the sessions, oldest id first; taken are the names already in the place (the project agents'). The result is by session id.
func sessionAgentNames(rows []sessionRow, taken map[string]bool) map[string]string {
	ids := make([]int, 0, len(rows))
	for i, r := range rows {
		if r.ID != "" {
			ids = append(ids, i)
		}
	}
	sort.SliceStable(ids, func(a, b int) bool { return rows[ids[a]].ID < rows[ids[b]].ID })
	used := map[string]bool{}
	for n := range taken {
		used[n] = true
	}
	out := map[string]string{}
	for _, i := range ids {
		r := rows[i]
		if _, done := out[r.ID]; done {
			continue
		}
		name := ""
		if t := strings.ToLower(strings.TrimSpace(r.Title)); crafts.Gloss(t) != "" && !used[t] {
			name = t
		} else {
			name = crafts.Pick(crafts.Words(r.Title), func(n string) bool { return used[n] })
		}
		used[name] = true
		out[r.ID] = name
	}
	return out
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
