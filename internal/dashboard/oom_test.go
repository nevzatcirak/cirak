package dashboard

import (
	"strings"
	"testing"
	"time"
)

// OOM-SENTENCE (ADR-022 A2 5.5): the execution row of a run that ended because the workspace ran out of memory says so in the Source's plain sentence (escaped, capped), and a run without
// one says nothing.
func TestTheExecutionRowSaysTheWorkspaceRanOutOfMemory(t *testing.T) {
	const id = "0a1b2c3d-0000-4000-8000-0000000000e1"
	s := Session{Harness: "claudecode", ID: id, Title: "Docs", Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	x := Execution{ID: "exec-oom", State: "unknown", Started: v2Now.Add(-2 * time.Minute), Updated: v2Now,
		Trouble: "The workspace ran out of memory: the workspace ran out of memory while this run was going (its limit is 2048 MiB) <b>"}
	src := &fakeSource{rows: []Session{s}, details: map[string]SessionDetail{"claudecode/" + id: {Session: s, Executions: []Execution{x}}}}
	code, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/"+id+"/details")
	if code != 200 || !strings.Contains(body, `<span class="label" data-trouble>The workspace ran out of memory: the workspace ran out of memory while this run was going (its limit is 2048 MiB) &lt;b&gt;</span>`) {
		t.Fatalf("%d\n%s", code, body)
	}
	src.details["claudecode/"+id] = SessionDetail{Session: s, Executions: []Execution{{ID: "exec-plain", State: "completed", Started: v2Now.Add(-2 * time.Minute)}}}
	if _, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/"+id+"/details"); strings.Contains(body, "data-trouble") {
		t.Error("a run without trouble shows some")
	}
}
