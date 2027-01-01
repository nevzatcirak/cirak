package dashboard

import (
	"strings"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LIVE-2 (#3002, D245): the live map on Home. The page carries an empty, hidden section; dashboard-live.js asks /api/state/live (LIVE-1) through the core's poll and draws it. Without the script the page is
// the list of today. The words the script writes are the catalogue's, in the page's language, as JSON beside the section.

// scriptLive draws the map (D245): GET only, DOM calls only, a cap of its own (15 KiB in assets/scripts.tsv) outside the D94 sum.
const scriptLive = "dashboard-live.js"

// liveWordKeys are the catalogue's words the script writes; the script reads one by the key without "live.".
var liveWordKeys = []string{
	"live.state.working", "live.state.idle", "live.state.stopped", "live.state.waiting",
	"live.end.finished", "live.end.limit", "live.end.failed", "live.end.restart", "live.end.interrupted", "live.end.unknown",
	"live.step.think", "live.step.read", "live.step.read.n", "live.step.write", "live.step.write.n", "live.step.command", "live.step.test", "live.step.test.failed", "live.step.net", "live.step.git", "live.step.helper", "live.step.message",
	"live.map.aria", "live.map.work", "live.map.more", "live.map.more.line", "live.list.all", "live.list.now", "live.old",
}

func liveWordsOf(l i18n.Lang) map[string]string {
	out := make(map[string]string, len(liveWordKeys))
	for _, k := range liveWordKeys {
		out[strings.TrimPrefix(k, "live.")] = l.T(k)
	}
	return out
}

// LiveOn says Home draws the live section: the Bridge has projects and Home lists at least one agent. The section is hidden until the script has an answer with agents in it.
func (h homeView) LiveOn() bool { return h.live }
