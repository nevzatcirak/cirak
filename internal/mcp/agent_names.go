package mcp

import (
	"context"
	"strings"
	"unicode"
)

// D166 (task #2337, rc.27): workspaces and agents are named after their task, not `a`, `b`, `1`, `2`. Chat is told to give a short name made from the task (create_session's description,
// its fields and the server's instructions). When it gave none for a new agent, the Bridge makes one from the session's title (NameFromTitle), else as before (a2, a3, ...), and the
// answer says that a name would be better (WorkspaceInfo.NameNote). The call never fails for it. The first agent `main` and every name that exists stay as they are.

type agentHintKey struct{}

// WithAgentHint carries the name made from the session's title to the workspace source, which uses it for a NEW agent when no name was given and the name is free (the source knows
// the names that are taken, this layer does not). AgentHint drops anything that is not an agent's name.
func WithAgentHint(ctx context.Context, hint string) context.Context {
	return context.WithValue(ctx, agentHintKey{}, hint)
}

// AgentHint is the name WithAgentHint carried, or "".
func AgentHint(ctx context.Context) string {
	h, _ := ctx.Value(agentHintKey{}).(string)
	if !agentName.MatchString(h) {
		return ""
	}
	return h
}

// plainLetters folds the Turkish letters the way a person would write them without the marks (ş to s, ı to i, ğ to g, ç to c, ö to o, ü to u; İ is lowered to i by the lower-casing itself).
var plainLetters = map[rune]rune{'ş': 's', 'Ş': 's', 'ı': 'i', 'ğ': 'g', 'Ğ': 'g', 'ç': 'c', 'Ç': 'c', 'ö': 'o', 'Ö': 'o', 'ü': 'u', 'Ü': 'u'}

const maxAgentName = 16 // the shape of ADR-022 A2 2.1: kept at 16 (see ADR-022 A2, D166)

// NameFromTitle is the agent's name made from a title: lower case, ASCII letters, digits and dashes, the Turkish letters turned into their plain ones, every other run of characters one
// dash, a letter first, at most 16 characters, cut at a dash when the cut would fall inside a word. "" when the title has no usable word.
func NameFromTitle(title string) string {
	var b strings.Builder
	dash := true // no dash at the start
	for _, r := range title {
		if p, ok := plainLetters[r]; ok {
			r = p
		}
		r = unicode.ToLower(r)
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if b.Len() == 0 && r >= '0' && r <= '9' {
				continue // a letter first: a leading number is dropped
			}
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if len(s) > maxAgentName {
		if s[maxAgentName] == '-' {
			s = s[:maxAgentName]
		} else if i := strings.LastIndexByte(s[:maxAgentName], '-'); i >= 3 {
			s = s[:i]
		} else {
			s = s[:maxAgentName]
		}
		s = strings.TrimRight(s, "-")
	}
	if !agentName.MatchString(s) {
		return ""
	}
	return s
}

// letterAndNumber is a name that says nothing about the work: one letter, or one letter and a number (`a`, `b`, `a2`, `x7`): what the Bridge made before D166, and what a title of one letter makes.
func letterAndNumber(n string) bool {
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		return false
	}
	for _, c := range n[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// nameNote is the one sentence of the answer when the Bridge, not Chat, named a new agent a letter and a number.
func nameNote(agent string) string {
	return "The Bridge named this agent " + agent + " because no name was given: next time give agent a short name made from the task, for example login-keycloak."
}
