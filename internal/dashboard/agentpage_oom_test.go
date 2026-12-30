package dashboard

import (
	"strings"
	"testing"
	"time"
)

// OUT-OF-MEMORY (task #2753, D219 (6)): the agent's page says what the daemon saw, from the newest run of the agent's session (the Source's Trouble: the out_of_memory note of a run
// that went on, or the out-of-memory end), with the way to the project's limits. An older run's note is not the agent's news; no note says nothing.
const oomNote = "It ran out of memory (2 GB): the kernel ended a process of the workspace while this run was going"

func oomSource(execs ...Execution) *trSource {
	src := fit2Source(fit2Model())
	s := src.rows[0]
	src.details = map[string]SessionDetail{s.Harness + "/" + s.ID: {Session: s, Executions: execs}}
	return src
}

func TestTheAgentPageSaysItRanOutOfMemoryWithTheWayToTheLimit(t *testing.T) {
	newer := Execution{ID: "exec_2", State: "completed", Started: v2Now.Add(-10 * time.Minute), Trouble: oomNote}
	older := Execution{ID: "exec_1", State: "completed", Started: v2Now.Add(-time.Hour)}
	b := fit2Get(t, oomSource(older, newer), fit3Model(), Options{}, "/projects/login-keycloak/main/kindi")
	if !strings.Contains(b, `<p class="agent-oom" role="status">`+oomNote+` <a href="/projects/login-keycloak#pl-limits">Limits</a></p>`) {
		t.Errorf("no note: %s", b[strings.Index(b, "<main"):])
	}
	for name, src := range map[string]*trSource{
		"an older run's note": oomSource(Execution{ID: "exec_1", State: "completed", Started: v2Now.Add(-time.Hour), Trouble: oomNote}, Execution{ID: "exec_2", State: "completed", Started: v2Now.Add(-time.Minute)}),
		"no note":             oomSource(Execution{ID: "exec_1", State: "completed", Started: v2Now.Add(-time.Hour)}),
		"no detail":           fit2Source(fit2Model()),
	} {
		if b := fit2Get(t, src, fit3Model(), Options{}, "/projects/login-keycloak/main/kindi"); strings.Contains(b, "agent-oom") {
			t.Errorf("%s: a note", name)
		}
	}
}
