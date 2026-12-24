package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// F1627-FIX (review #1640 P3-3, task #1618): `read_session_history` and `get_execution_result` keep their answers byte for byte. Both build their messages from the same projection of
// a history record, so a record with the new fields (outcome, dur_ms, denied_ids) and the same record without them give the same bytes, and those bytes are pinned.
func TestTheToolAnswersAreByteForByteTheSameWithOrWithoutTheOutcomeFields(t *testing.T) {
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	d := int64(1500)
	plain := []claudecode.Record{
		{Seq: 1, At: at, ExecutionID: "e1", Kind: claudecode.KindTurnStart, Prompt: "go"},
		{Seq: 2, At: at, ExecutionID: "e1", Kind: claudecode.KindAssistantBlock, Thread: claudecode.ThreadMain, Block: &claudecode.Block{Type: "tool_use", ID: "toolu_1", Name: "Bash", Input: "{}"}},
		{Seq: 3, At: at, ExecutionID: "e1", Kind: claudecode.KindToolResult, Thread: claudecode.ThreadMain, ToolUseID: "toolu_1", Content: "out"},
		{Seq: 4, At: at, ExecutionID: "e1", Kind: claudecode.KindTurnEnd, State: "completed", Subtype: "success", TerminalReason: "completed", ExitClass: "zero", Denials: 1, NumTurns: 1},
	}
	withFields := append([]claudecode.Record(nil), plain...)
	withFields[2].Outcome, withFields[2].DurMS = claudecode.OutcomeError, &d
	withFields[3].DeniedIDs = []string{"toolu_1"}
	build := func(recs []claudecode.Record) (history, result []byte) {
		var msgs []opencode.Message
		for _, r := range recs {
			msgs = append(msgs, claudeMessage("claudecode:s", r, false))
		}
		h, _ := json.Marshal(msgs)
		v, err := (&Server{}).resultView(args{View: "full"}, execution.Execution{ID: "e1", SessionID: "claudecode:s"}, msgs)
		if err != nil {
			t.Fatal(err)
		}
		r, _ := json.Marshal(v)
		return h, r
	}
	h0, r0 := build(plain)
	h1, r1 := build(withFields)
	if string(h0) != string(h1) {
		t.Errorf("the history messages changed:\n%s\n%s", h0, h1)
	}
	if string(r0) != string(r1) {
		t.Errorf("the execution result changed:\n%s\n%s", r0, r1)
	}
	const wantTool = `"tool_use_id":"toolu_1","content":"out"`
	if !strings.Contains(string(h0), wantTool) || strings.Contains(string(h0), "outcome") || strings.Contains(string(h0), "dur_ms") || strings.Contains(string(h0), "denied") {
		t.Errorf("the pinned history bytes: %s", h0)
	}
}
