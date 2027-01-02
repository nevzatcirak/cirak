package dashboard

import (
	"strings"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LIVE-2 (#3002, D245): the live map on Home. The page carries an empty, hidden section; dashboard-live.js asks /api/state/live (LIVE-1) through the core's poll and draws it. Without the script the page is
// the list of today. The words the script writes are the catalogue's, in the page's language, as JSON beside the section.

// scriptLive draws the map (D245): GET only, DOM calls only, a cap of its own (16 KiB in assets/scripts.tsv, the most one script may have) outside the D94 sum. It is also the drawing code of
// the agent's own map (LIVE-3): it gives its drawing to scriptAgentLive as window.cirakLive before it looks for Home's section.
const scriptLive = "dashboard-live.js"

// scriptAgentLive (LIVE-3, #3003) draws one agent's own map on its page with the drawing of scriptLive, which loads before it; a cap of its own, outside the D94 sum.
const scriptAgentLive = "dashboard-agent-live.js"

// liveWordKeys are the catalogue's words the script writes; the script reads one by the key without "live.".
var liveWordKeys = []string{
	"live.state.working", "live.state.idle", "live.state.stopped",
	"live.end.finished", "live.end.limit", "live.end.failed", "live.end.restart", "live.end.interrupted", "live.end.unknown",
	"live.step.think", "live.step.read", "live.step.read.n", "live.step.write", "live.step.write.n", "live.step.command", "live.step.test", "live.step.test.failed", "live.step.net", "live.step.git", "live.step.helper", "live.step.message",
	"live.past.think", "live.past.read", "live.past.read.n", "live.past.write", "live.past.write.n", "live.past.command", "live.past.test", "live.past.test.failed", "live.past.net", "live.past.git", "live.past.helper", "live.past.message", // V6-1: a step that is done is told in the past tense
	"live.map.aria", "live.map.work", "live.map.more", "live.map.more.line", "live.list.all", "live.list.now", "live.old",
	// LIVE-3: the stations of an agent's own map, its counters in words, the red of the tests
	"live.st.message", "live.st.think", "live.st.files", "live.st.command", "live.st.test", "live.st.net", "live.st.git", "live.st.helper",
	"live.agent.aria", "live.count.now", "live.count.last", "live.tests.red",
}

func liveWordsOf(l i18n.Lang) map[string]string {
	out := make(map[string]string, len(liveWordKeys))
	for _, k := range liveWordKeys {
		out[strings.TrimPrefix(k, "live.")] = l.T(k)
	}
	out["state.waiting"] = l.T("state.waiting") // LIVE-NITS (#3100 item 4): one word for who waits, the agent's page's and the list's
	return out
}

// LiveOn says Home draws the live section: the Bridge has projects and Home lists at least one agent. The section is hidden until the script has an answer with agents in it.
func (h homeView) LiveOn() bool { return h.live }
