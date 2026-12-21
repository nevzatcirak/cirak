package mcp

import (
	"testing"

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
