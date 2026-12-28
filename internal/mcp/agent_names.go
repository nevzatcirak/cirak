package mcp

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// D166 and D169 (tasks #2337 and #2338, rc.27): a workspace is named after its task (`login-keycloak`), an agent after a scientist by the kind of work (`nightingale` for pages, `cezeri` for
// infrastructure: internal/crafts, the one list). Chat is told to choose from the list by the work, or to give a good name of its own. When it gave none for a new agent, the Bridge picks from
// the list by the plain words of the session's title (test, docs, fix, ui, security), else the next free one, never one that is taken in the workspace, and the answer says what it chose and
// that a name from the list, or a better one, is for Chat to give. The call never fails for it. Every name that exists stays as it is.

type agentTitleKey struct{}

// WithAgentTitle carries the session's title to the workspace source, which picks the new agent's name from its plain words (the source knows which names are taken; this layer does not).
func WithAgentTitle(ctx context.Context, title string) context.Context {
	return context.WithValue(ctx, agentTitleKey{}, title)
}

// AgentWords are the plain words of the title WithAgentTitle carried, none when there was none.
func AgentWords(ctx context.Context) []string {
	t, _ := ctx.Value(agentTitleKey{}).(string)
	return crafts.Words(t)
}

// nameNote is the one sentence of the answer when the Bridge, not Chat, named a new agent.
func nameNote(agent string) string {
	return "The Bridge named this agent " + agent + " (" + crafts.Gloss(agent) + ") because no name was given: next time choose a scientist's name by the kind of work from the list in the tool's description, or give a good one of your own."
}
