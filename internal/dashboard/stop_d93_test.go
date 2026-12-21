package dashboard

import (
	"strings"
	"testing"
	"time"
)

// D93 item 1 (task #1497): the execution row of a run the Bridge stopped says why and which process tripped it (the Source's text, escaped and capped).
func TestTheExecutionRowSaysWhyTheBridgeStoppedTheRun(t *testing.T) {
	const id = "0a1b2c3d-0000-4000-8000-0000000000d9"
	s := Session{Harness: "claudecode", ID: id, Title: "Docs", Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	ended := v2Now.Add(-time.Minute)
	x := Execution{ID: "exec-d93", State: "interrupted", Started: v2Now.Add(-2 * time.Minute), Updated: ended, Ended: &ended,
		Stop: "concurrent_writer: pid 7777 (claude, family_exe) <b>"}
	src := &fakeSource{rows: []Session{s}, details: map[string]SessionDetail{"claudecode/" + id: {Session: s, Executions: []Execution{x}}}}
	code, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/"+id+"/details")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	if !strings.Contains(body, `<span class="label">Stopped by the Bridge: concurrent_writer: pid 7777 (claude, family_exe) &lt;b&gt;</span>`) {
		t.Errorf("the execution row does not say why the Bridge stopped the run:\n%s", body)
	}
	long := x
	long.Stop = "concurrent_writer: " + strings.Repeat("pid 1 (claude, family_exe); ", 40)
	src.details["claudecode/"+id] = SessionDetail{Session: s, Executions: []Execution{long}}
	if _, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/"+id+"/details"); strings.Contains(body, long.Stop) || !strings.Contains(body, "Stopped by the Bridge: concurrent_writer: pid 1") {
		t.Error("the stop text is not capped")
	}
	src.details["claudecode/"+id] = SessionDetail{Session: s, Executions: []Execution{{ID: "exec-plain", State: "completed", Started: v2Now.Add(-2 * time.Minute)}}}
	if _, body, _ := v2Get(t, v2Handler(src), "/session/claudecode/"+id+"/details"); strings.Contains(body, "Stopped by the Bridge") {
		t.Error("a run the Bridge did not stop says it did")
	}
}
