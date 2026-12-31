package dashboard

import (
	"testing"
	"time"
)

// FIX-2847 on #2837 (task #2863, E's P2-1 and P3-2 of #2851): an agent that works is not one "not used lately", however old its last run; an agent without a directory of its own
// cannot be archived; the 7 days are the bound; a negative count of archived agents is never shown.
func TestTheCleanupCountLeavesOutAWorkingAgent(t *testing.T) {
	now := gpNow
	old := now.Add(-cleanupAfter)
	ws := func(a ...projAgentView) []projWSView { return []projWSView{{Agents: a}} }
	for name, c := range map[string]struct {
		ws   []projWSView
		want int
	}{
		"quiet, own directory, 7 days":   {ws(projAgentView{ownDir: true, lastRun: old}), 1},
		"working, own directory, 7 days": {ws(projAgentView{ownDir: true, lastRun: old, isRunning: true}), 0},
		"quiet, no directory of its own": {ws(projAgentView{lastRun: old}), 0},
		"quiet, a second under 7 days":   {ws(projAgentView{ownDir: true, lastRun: old.Add(time.Second)}), 0},
		"quiet, no run known":            {ws(projAgentView{ownDir: true}), 0},
		"one of each":                    {ws(projAgentView{ownDir: true, lastRun: old}, projAgentView{ownDir: true, lastRun: old, isRunning: true}, projAgentView{ownDir: true, lastRun: old.Add(-time.Hour)}), 2},
	} {
		if got := cleanupCount(c.ws, now); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
	// on the page: the two agents of the fixture's clean-up row, one of them now working, leave one
	m := gpModel()
	for i := range m.Rows[0].Workspaces[1].Agents {
		if a := &m.Rows[0].Workspaces[1].Agents[i]; a.Directory != "/work" && !a.LastRun.IsZero() && now.Sub(a.LastRun) >= cleanupAfter {
			a.Running = true
			break
		}
	}
	wantAll(t, "a working agent of the clean-up row", gpGet(t, m, ""), `<span class="sval">1 agent not used for 7 days</span>`)
}

func TestANegativeArchivedCountIsNotShown(t *testing.T) {
	m := gpModel()
	n := -1
	m.Rows[0].Archived = &n
	wantNone(t, "a negative archived count", gpGet(t, m, ""), "Archived agents")
	z := 0
	m.Rows[0].Archived = &z
	wantAll(t, "a count of none", gpGet(t, m, ""), "Archived agents")
}
