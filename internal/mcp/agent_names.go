package mcp

import (
	"context"
	"github.com/nevzatcirak/cirak/internal/steps"
	"strings"
	"unicode"
	"unicode/utf8"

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

type shortJobKey struct{}

// WithShortJob carries create_session's short_job to the workspace source, which keeps it with the agent (LIVE-1, #3001, D245 item 8).
func WithShortJob(ctx context.Context, job string) context.Context {
	return context.WithValue(ctx, shortJobKey{}, job)
}

// ShortJobFrom is the short job WithShortJob carried, "" when none was.
func ShortJobFrom(ctx context.Context) string {
	j, _ := ctx.Value(shortJobKey{}).(string)
	return j
}

// MaxShortJob is the most characters of a short job: one or two words under the agent's name on the live map.
const MaxShortJob = 18

// validShortJob says a short job is empty (none), or one line of 1 to MaxShortJob characters (not bytes) that is not blank and holds no control, format or line-break character. A longer one is refused, never cut.
func validShortJob(j string) bool {
	if j == "" {
		return true
	}
	if !utf8.ValidString(j) || utf8.RuneCountInString(j) > MaxShortJob || strings.TrimSpace(j) == "" {
		return false
	}
	for _, r := range j {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return steps.SafeName(j) == j // FIX-3035 P2-3: the live address shows a job only as its own clean text (no separator, no space around it): a job it would not show is refused here, so the caller learns
}

// ValidShortJob is the rule of create_session's short_job, for the one place that keeps it (cmd/cirak) to use the same one: "" is no job and is valid.
func ValidShortJob(j string) bool { return validShortJob(j) }
