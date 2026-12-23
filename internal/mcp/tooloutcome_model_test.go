package mcp

import (
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// TOOL-OUTCOME: the model joins each tool_result to its call by tool_use_id, and the turn_end's denied ids to their calls (a denial wins). An old record without the fields is
// "not recorded"; a result of another execution or a subagent thread never lands on a main-thread row.
func TestTranscriptModelJoinsOutcomesAndDenials(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	d := int64(1500)
	call := func(seq int64, exec, id, name, thread string) claudecode.Record {
		return claudecode.Record{Seq: seq, At: at, ExecutionID: exec, Kind: claudecode.KindAssistantBlock, Thread: thread, Block: &claudecode.Block{Type: "tool_use", ID: id, Name: name, Input: "{}"}}
	}
	recs := []claudecode.Record{
		{Seq: 1, At: at, ExecutionID: "e1", Kind: claudecode.KindTurnStart, Prompt: "p"},
		call(2, "e1", "t_ok", "Bash", claudecode.ThreadMain), call(3, "e1", "t_err", "Bash", claudecode.ThreadMain), call(4, "e1", "t_den", "Write", claudecode.ThreadMain),
		call(5, "e1", "t_old", "Read", claudecode.ThreadMain), call(6, "e1", "t_sub", "Bash", "sub:x"),
		{Seq: 7, At: at, ExecutionID: "e1", Kind: claudecode.KindToolResult, ToolUseID: "t_ok", Outcome: claudecode.OutcomeNoError, DurMS: &d, Thread: claudecode.ThreadMain},
		{Seq: 8, At: at, ExecutionID: "e1", Kind: claudecode.KindToolResult, ToolUseID: "t_err", Outcome: "error", Thread: claudecode.ThreadMain},
		{Seq: 9, At: at, ExecutionID: "e1", Kind: claudecode.KindToolResult, ToolUseID: "t_den", Outcome: "error", Thread: claudecode.ThreadMain},
		{Seq: 10, At: at, ExecutionID: "e1", Kind: claudecode.KindToolResult, ToolUseID: "t_old", Thread: claudecode.ThreadMain},
		{Seq: 11, At: at, ExecutionID: "e1", Kind: claudecode.KindToolResult, ToolUseID: "t_sub", Outcome: "error", Thread: "sub:x"},
		{Seq: 12, At: at, ExecutionID: "e1", Kind: claudecode.KindTurnEnd, State: "completed", Denials: 1, DeniedIDs: []string{"t_den", "t_unknown"}},
		// a second run that reuses an id: it must not touch the first run's rows
		{Seq: 13, At: at, ExecutionID: "e2", Kind: claudecode.KindTurnStart, Prompt: "q"},
		{Seq: 14, At: at, ExecutionID: "e2", Kind: claudecode.KindToolResult, ToolUseID: "t_ok", Outcome: "error"},
	}
	m := buildTranscriptModel(recs)
	items := m.Runs[0].Items
	want := []string{dashboard.OutcomeNoError, dashboard.OutcomeError, dashboard.OutcomeDenied, ""}
	for i, w := range want {
		if items[i].Outcome != w {
			t.Errorf("item %d outcome %q, want %q", i, items[i].Outcome, w)
		}
	}
	if !items[0].HasDur || items[0].DurMS != 1500 || items[1].HasDur {
		t.Errorf("durations: %+v %+v", items[0], items[1])
	}
	if len(items) != 5 || items[4].Kind != dashboard.ItemSubagent {
		t.Errorf("items %+v", items)
	}
	if len(m.Runs[1].Items) != 0 {
		t.Errorf("run 2 items %+v", m.Runs[1].Items)
	}
}
