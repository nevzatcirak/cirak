package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Task #1512 (S4 evidence of 2026-12-20): get_execution_result's summary and final_text views carried no final text for a Claude Code run while
// view=full held it. The fixtures below have the recorded shape of the Bridge's own Claude history (claudecode.Record as the store keeps it).

func claudeText(seq int64, id, text string) claudecode.Record {
	return claudecode.Record{Seq: seq, ExecutionID: id, Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "text", Text: text}, At: time.Unix(1700000000+seq, 0)}
}

func claudeToolUse(seq int64, id string) claudecode.Record {
	return claudecode.Record{Seq: seq, ExecutionID: id, Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", ID: "toolu_1", Name: "Bash", Input: `{"command":"ls"}`}, At: time.Unix(1700000000+seq, 0)}
}

func claudeToolResult(seq int64, id string) claudecode.Record {
	return claudecode.Record{Seq: seq, ExecutionID: id, Kind: claudecode.KindToolResult, ToolUseID: "toolu_1", Content: "a.go\nb.go", At: time.Unix(1700000000+seq, 0)}
}

func claudeTurnStart(seq int64, id string) claudecode.Record {
	return claudecode.Record{Seq: seq, ExecutionID: id, Kind: claudecode.KindTurnStart, Prompt: "list the files", At: time.Unix(1700000000+seq, 0)}
}

func claudeTurnEnd(seq int64, id, state string) claudecode.Record {
	return claudecode.Record{Seq: seq, ExecutionID: id, Kind: claudecode.KindTurnEnd, State: state, At: time.Unix(1700000000+seq, 0)}
}

func TestTheFinalTextOfAClaudeRunIsItsLastAssistantText(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	x := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "list the files", "idempotency_key": "claude-key-1512"}, false))
	id := x["execution_id"].(string)
	const other = "ffffffffffffffffffffffffffffffff"
	for name, c := range map[string]struct {
		recs   []claudecode.Record
		want   string // "" means: no assistant text
		wantID string
		absent bool
	}{
		"completed, the answer after a tool": {[]claudecode.Record{claudeTurnStart(1, id), claudeText(2, id, "Planning."), claudeToolUse(3, id), claudeToolResult(4, id),
			claudeText(5, id, "Final answer."), claudeText(6, id, "Second paragraph."), claudeTurnEnd(7, id, "completed"), claudeText(8, other, "another run")},
			"Final answer.\nSecond paragraph.", "rec_6", false},
		"the last record is a tool result": {[]claudecode.Record{claudeTurnStart(1, id), claudeText(2, id, "Working on it."), claudeToolUse(3, id), claudeToolResult(4, id)},
			"Working on it.", "rec_2", false},
		"interrupted after a text": {[]claudecode.Record{claudeTurnStart(1, id), claudeText(2, id, "Partial answer"), claudeTurnEnd(3, id, "interrupted")},
			"Partial answer", "rec_2", false},
		"a non-text block that carries text is not the answer": {[]claudecode.Record{claudeTurnStart(1, id), claudeText(2, id, "The answer."),
			{Seq: 3, ExecutionID: id, Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "thinking", Text: "not for the result"}, At: time.Unix(1700000003, 0)}},
			"The answer.", "rec_2", false},
		"no assistant text at all": {[]claudecode.Record{claudeTurnStart(1, id), claudeToolUse(2, id), claudeToolResult(3, id), claudeTurnEnd(4, id, "completed")},
			"", "", true},
	} {
		f.history = claudecode.ReadResult{Records: c.recs}
		for _, view := range []string{"final_text", "summary"} {
			res := structured(t, invoke(t, client, "get_execution_result", map[string]any{"execution_id": id, "view": view}, false))
			sum, _ := res["summary"].(map[string]any)
			if sum == nil {
				t.Fatalf("%s/%s: no summary: %v", name, view, res)
			}
			ft, _ := sum["final_text"].(map[string]any)
			if c.absent {
				if ft != nil || sum["final_text_absent"] != "no_assistant_text" {
					t.Errorf("%s/%s: want an explicit no_assistant_text, got final_text %v absent %v", name, view, ft, sum["final_text_absent"])
				}
				continue
			}
			if ft == nil || ft["text"] != c.want || ft["message_id"] != c.wantID || sum["final_text_absent"] != nil {
				t.Errorf("%s/%s: final_text %v absent %v, want %q (%s)", name, view, ft, sum["final_text_absent"], c.want, c.wantID)
			}
		}
	}
}

// The caps of ADR-034 section 3 hold: the final_text view keeps at most the summary cap, the summary at most its share, each block at most the part cap,
// and the cut is counted exactly.
func TestTheFinalTextOfAClaudeRunKeepsTheCaps(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	x := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "write", "idempotency_key": "claude-key-1512b"}, false))
	id := x["execution_id"].(string)
	big := strings.Repeat("é", 6000) // 12000 bytes: over the part cap
	f.history = claudecode.ReadResult{Records: []claudecode.Record{claudeTurnStart(1, id), claudeText(2, id, big), claudeText(3, id, big), claudeTurnEnd(4, id, "completed")}}
	for view, limit := range map[string]int{"final_text": resultSummaryCap, "summary": resultSummaryFinalText} {
		res := structured(t, invoke(t, client, "get_execution_result", map[string]any{"execution_id": id, "view": view}, false))
		ft, _ := res["summary"].(map[string]any)["final_text"].(map[string]any)
		if ft == nil {
			t.Fatalf("%s: no final text: %v", view, res)
		}
		text, _ := ft["text"].(string)
		dropped, _ := ft["dropped_bytes"].(float64)
		if len(text) > limit || ft["truncated"] != true || int(dropped) != 2*len(big)-(len(text)-strings.Count(text, "\n")) || !strings.HasPrefix(text, "é") {
			t.Errorf("%s: %d bytes (limit %d), truncated %v, dropped %v", view, len(text), limit, ft["truncated"], dropped)
		}
		if res["truncated"] != true {
			t.Errorf("%s: the response does not say it was cut", view)
		}
	}
}

// An OpenCode result is unchanged: its final text comes from the completed assistant message, and it never carries final_text_absent.
func TestAnOpenCodeResultNeverSaysFinalTextAbsent(t *testing.T) {
	for _, view := range []string{ResultViewSummary, ResultViewFinalText} {
		v, err := buildResultView(view, resultDefaultBytes, "", resExec(), nil)
		if err != nil || v.Summary == nil || v.Summary.FinalText != nil || v.Summary.FinalTextAbsent != "" {
			t.Errorf("%s: %+v %v", view, v.Summary, err)
		}
	}
	if ft, why := claudeFinalText(nil, resultSummaryCap); ft != nil || why != FinalTextNoAssistantText {
		t.Errorf("an empty Claude run: %+v %q", ft, why)
	}
}
