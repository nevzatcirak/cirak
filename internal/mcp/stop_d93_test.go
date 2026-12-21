package mcp

import (
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// D93 item 1 (task #1497): the console's text of a run the Bridge stopped: the closed reason and, for concurrent_writer, each tripping process.
func TestStopTextNamesTheTrippingProcesses(t *testing.T) {
	for name, c := range map[string]struct {
		in   execution.Execution
		want string
	}{
		"not stopped":       {execution.Execution{}, ""},
		"reason only":       {execution.Execution{StopReason: "concurrent_writer"}, "concurrent_writer"},
		"one process":       {execution.Execution{StopReason: "concurrent_writer", StopDetail: []execution.StopHolder{{PID: 7777, Comm: "claude", Reason: "family_exe"}}}, "concurrent_writer: pid 7777 (claude, family_exe)"},
		"no comm, two pids": {execution.Execution{StopReason: "concurrent_writer", StopDetail: []execution.StopHolder{{PID: 1, Reason: "unreadable"}, {PID: 2, Comm: "node", Reason: "node_claude"}}}, "concurrent_writer: pid 1 (unreadable); pid 2 (node, node_claude)"},
	} {
		if got := stopText(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The session detail carries the stop text into the console's execution row.
func TestDetailCarriesTheStopText(t *testing.T) {
	at := time.Date(2026, 12, 21, 17, 40, 0, 0, time.UTC)
	v := dashView{bySession: map[string][]execution.Execution{"claudecode:s": {
		{ID: "exec_2", State: "interrupted", Started: at, Updated: at, StopReason: "concurrent_writer", StopDetail: []execution.StopHolder{{PID: 7, Comm: "claude", Reason: "family_exe"}}},
		{ID: "exec_1", State: "completed", Started: at.Add(-time.Hour), Updated: at},
	}}}
	d := detail(v, dashRow("exec_2"), "claudecode:s")
	if len(d.Executions) != 2 || d.Executions[0].Stop != "concurrent_writer: pid 7 (claude, family_exe)" || d.Executions[1].Stop != "" {
		t.Errorf("%+v", d.Executions)
	}
}
