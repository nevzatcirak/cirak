package publish

import (
	"regexp"
	"strings"
)

// D168 (ADR-022 A3 section 14): a published branch has a conventional name, `<type>/cirak-<workspace>` for a workspace's only agent and `<type>/cirak-<workspace>-<agent>` for one of several, where
// type is one of a closed list. The `cirak-` part stays required: it is how a person reads that the Bridge made it. What the Bridge owns is what its RECORD lists, never a prefix: a branch made
// before D168 (`cirak/<workspace>/<agent>`) goes on under its name, and the type of a published branch never changes.

// BranchTypes is the closed list of types, in the order the tool's schema lists them.
var BranchTypes = []string{"feat", "fix", "docs", "refactor", "test", "perf", "chore"}

// DefaultType is the type of a branch whose call names none and that has no record.
const DefaultType = "feat"

// ValidType says whether t is one of the closed list (case matters: the types are lower case).
func ValidType(t string) bool {
	for _, b := range BranchTypes {
		if t == b {
			return true
		}
	}
	return false
}

var (
	newBranchShape    = regexp.MustCompile(`^(feat|fix|docs|refactor|test|perf|chore)/cirak-[a-z][a-z0-9-]{0,48}$`)
	legacyBranchShape = regexp.MustCompile(`^cirak/[a-z][a-z0-9-]{0,31}/[a-z][a-z0-9-]{0,15}$`)
)

// ValidBranch says whether b is a name the Bridge writes: the conventional shape, or the one of before D168.
func ValidBranch(b string) bool {
	return newBranchShape.MatchString(b) || legacyBranchShape.MatchString(b)
}

// NewBranchName is the conventional name of a branch that has none yet; "" when a part is not of its shape. only says the agent is the only one of its workspace that published.
func NewBranchName(typ, ws, agent string, only bool) string {
	if !ValidType(typ) || !nameShape.MatchString(ws) || !agentShape.MatchString(agent) {
		return ""
	}
	if only {
		return typ + "/cirak-" + ws
	}
	return typ + "/cirak-" + ws + "-" + agent
}

// BranchType is the type of a branch name, "" for one of before D168 (`cirak/<workspace>/<agent>`) and for anything else.
func BranchType(b string) string {
	if !newBranchShape.MatchString(b) {
		return ""
	}
	return b[:strings.Index(b, "/")]
}

// agentOf is the agent of a record key (`<workspace id>/<agent>`).
func agentOf(k string) string {
	if i := strings.LastIndex(k, "/"); i >= 0 {
		return k[i+1:]
	}
	return ""
}

// branchOf is the branch the entry under key k stands for: the one it recorded, or, for an entry of before D168, the old name.
func (r record) branchOf(k string, e entry) string {
	if e.Branch != "" {
		return e.Branch
	}
	return BranchName(e.Name, agentOf(k))
}

// entryFor is the entry of this workspace's agent, or that of the latest FORMER id of the same workspace name and agent (the workspace was removed and made again: the branch on GitHub is still the
// Bridge's).
func (r record) entryFor(id, name, agent string) (k string, e entry, ok bool) {
	k = key(id, agent)
	if e, ok = r.Entries[k]; ok {
		return k, e, true
	}
	for kk, ee := range r.Entries {
		if ee.Name == name && agentOf(kk) == agent && (!ok || ee.At > e.At) {
			k, e, ok = kk, ee, true
		}
	}
	return k, e, ok
}

// chooseBranch says which branch this publication goes to. A branch the record knows keeps its name; asking for another type is publish_type_changed (no type asked keeps the recorded one). A new one
// is `<type>/cirak-<workspace>`, or `<type>/cirak-<workspace>-<agent>` when another agent of the workspace has published, and is refused (publish_name_clash) when the record gives that name, in any case,
// to another workspace or agent: `x-y` with agent `z` and `x` with agent `y-z` would otherwise be one branch.
func (r record) chooseBranch(id, name, agent, typ string) (string, *Error) {
	if typ != "" && !ValidType(typ) {
		return "", fail(WordBadBundle)
	}
	if k, e, ok := r.entryFor(id, name, agent); ok {
		b := r.branchOf(k, e)
		if typ != "" && BranchType(b) != typ {
			return "", fail(WordTypeChanged)
		}
		return b, nil
	}
	if typ == "" {
		typ = DefaultType
	}
	only := true
	for k, e := range r.Entries {
		if e.Name == name && agentOf(k) != agent {
			only = false
		}
	}
	cand := NewBranchName(typ, name, agent, only)
	if cand == "" {
		return "", fail(WordBadBundle)
	}
	for k, e := range r.Entries {
		if e.Name == name && agentOf(k) == agent {
			continue
		}
		if strings.EqualFold(r.branchOf(k, e), cand) {
			return "", fail(WordNameClash)
		}
	}
	return cand, nil
}

// branchFits says whether a recorded branch is one the Bridge could have written for this entry (FIX-2357, P3-1 of review #2370): the name of before D168 for this workspace name and agent, or
// `<type>/cirak-<name>` or `<type>/cirak-<name>-<agent>` of a type of the closed list. A branch of the right shape for another workspace or agent is a damaged record.
func branchFits(name, agent, b string) bool {
	if !ValidBranch(b) {
		return false
	}
	if t := BranchType(b); t != "" {
		return b == NewBranchName(t, name, agent, true) || b == NewBranchName(t, name, agent, false)
	}
	return b == BranchName(name, agent)
}
