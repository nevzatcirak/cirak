package dashboard

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
)

// The Sessions page filters (rc.6 hotfix, D68): the Overview's repository names, state chips and legend are plain GET links to
// /sessions?repo=<key>&state=<word>. Both values are closed shapes (a 12-hex repository key and one state word), so the console
// gate can allowlist them as it does "archived=1" (ADR-031 stays GET-only) and a link the Overview draws is never refused.

const (
	queryRepo  = "repo"
	queryState = "state"
)

var repoKeyPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)

// RepoKey is the stable, URL-safe key of one repository: the first 12 hex characters of the SHA-256 of its root. The root itself
// never travels in a URL.
func RepoKey(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:])[:12]
}

// ValidRepoKey reports whether v has the shape of a RepoKey.
func ValidRepoKey(v string) bool { return repoKeyPattern.MatchString(v) }

// stateFilterWords are the accepted values of the state filter and the closed word each one stands for: the four session states,
// "waiting" as the short spelling of waiting_for_permission, and "stalled" (a running session whose current execution has a liveness stall reason).
var stateFilterWords = map[string]string{
	"idle": "idle", "running": "running", "waiting": "waiting_for_permission", "waiting_for_permission": "waiting_for_permission",
	"waiting_for_input": "waiting_for_input", "active": "active", "unknown": "unknown", "stalled": "stalled",
}

// CanonicalStateFilter returns the closed word of a state filter value, or false for any other value.
func CanonicalStateFilter(v string) (string, bool) {
	w, ok := stateFilterWords[v]
	return w, ok
}

// sessionFilter is the parsed filter of one request; the zero value shows every session.
type sessionFilter struct {
	repo  string // a RepoKey, or ""
	state string // a canonical word, or ""
}

func (f sessionFilter) active() bool { return f.repo != "" || f.state != "" }

// parseSessionFilter reads the two values of a request query; a value outside its closed shape is ignored, never an error.
func parseSessionFilter(q url.Values) sessionFilter {
	var f sessionFilter
	if v := q.Get(queryRepo); ValidRepoKey(v) {
		f.repo = v
	}
	if w, ok := CanonicalStateFilter(q.Get(queryState)); ok {
		f.state = w
	}
	return f
}

func (f sessionFilter) match(r sessionRow) bool {
	if f.repo != "" && RepoKey(r.Root) != f.repo {
		return false
	}
	switch f.state {
	case "":
	case "stalled":
		if r.State != "running" || r.Liveness == nil || r.Liveness.StallReason == "" {
			return false
		}
	default:
		if r.State != f.state {
			return false
		}
	}
	return true
}

// sessionsHref is the /sessions link of a filter, the values in the one sorted order the gate forwards them in. An empty repo or
// state leaves that value out.
func sessionsHref(repo, state string, archived bool) string {
	var parts []string
	if archived {
		parts = append(parts, "archived=1")
	}
	if ValidRepoKey(repo) {
		parts = append(parts, queryRepo+"="+repo)
	}
	if _, ok := CanonicalStateFilter(state); ok {
		parts = append(parts, queryState+"="+state)
	}
	if len(parts) == 0 {
		return "/sessions"
	}
	return "/sessions?" + strings.Join(parts, "&")
}

// sessionsHrefArchived is the link of the same filter with the archived flag on or off.
func sessionsHrefArchived(f sessionFilter, archived bool) string {
	return sessionsHref(f.repo, f.state, archived)
}

// apply keeps the rows that match and words the filter for the page: the repository label (of the first matching row, or the
// unrooted label) and the state label. clear is the link back to the unfiltered list.
func (f sessionFilter) apply(rows []sessionRow, clear string) ([]sessionRow, *filterNote) {
	out := make([]sessionRow, 0, len(rows))
	for _, r := range rows {
		if f.match(r) {
			out = append(out, r)
		}
	}
	var parts []string
	if f.repo != "" {
		label := "no matching repository"
		if len(out) > 0 {
			label = out[0].RootLabel
			if out[0].Root == "" {
				label = unrootedLabel
			}
		}
		parts = append(parts, "repository "+label)
	}
	if f.state != "" {
		parts = append(parts, "state "+stateFilterLabel(f.state))
	}
	return out, &filterNote{Text: strings.Join(parts, ", "), ClearHref: clear}
}

// stateFilterLabel is the sentence-case label of a canonical state filter word.
func stateFilterLabel(w string) string {
	if w == "stalled" {
		return "Stalled"
	}
	return stateChip(w).Label
}
