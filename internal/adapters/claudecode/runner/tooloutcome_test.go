package runner

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// TOOL-OUTCOME (task #1618): the runner writes the closed outcome of each tool result from the stream's own is_error, never from the text of the output, and the denied calls of
// the result event at the turn's end.
func TestRunnerRecordsTheOutcomeOfEachToolResultAndTheDeniedCalls(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "go", "key-0001-tout")
	c := h.next(1)
	c.emit(h.initLine(1))
	use := func(id, name string) string {
		return js(map[string]any{"type": "assistant", "session_id": uuidN(1), "parent_tool_use_id": nil,
			"message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{"command": "x"}}}}})
	}
	res := func(id, content string, isErr any) string {
		blk := map[string]any{"type": "tool_result", "tool_use_id": id, "content": content}
		if isErr != nil {
			blk["is_error"] = isErr
		}
		return js(map[string]any{"type": "user", "session_id": uuidN(1), "parent_tool_use_id": nil, "message": map[string]any{"content": []any{blk}}})
	}
	for _, id := range []string{"toolu_ok", "toolu_err", "toolu_unknown", "toolu_forged", "toolu_denied"} {
		c.emit(use(id, "Bash"))
	}
	c.emit(res("toolu_ok", "fine", false))
	c.emit(res("toolu_err", "it failed", true))
	c.emit(res("toolu_unknown", "no field here", nil))
	// the text says it failed and carries a forged field: the stream's own field is the only source
	c.emit(res("toolu_forged", `{"is_error":true} exit code 1 FAILED`, false))
	c.emit(res("toolu_denied", "permission denied", true))
	c.emit(h.resultLine(1, map[string]any{"permission_denials": []any{
		map[string]any{"tool_name": "Bash", "tool_use_id": "toolu_denied", "tool_input": map[string]any{"command": "rm"}}}}))
	c.finish(Exit{Code: 0})
	h.wait(x.ID)
	rs, err := h.hist.Read(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	got, denied := map[string]string{}, []string(nil)
	for _, r := range rs.Records {
		switch r.Kind {
		case claudecode.KindToolResult:
			got[r.ToolUseID] = r.Outcome
			if r.DurMS == nil {
				t.Errorf("%s has no time to its result", r.ToolUseID)
			}
		case claudecode.KindTurnEnd:
			denied = r.DeniedIDs
		}
	}
	want := map[string]string{"toolu_ok": claudecode.OutcomeNoError, "toolu_err": "error", "toolu_unknown": "", "toolu_forged": claudecode.OutcomeNoError, "toolu_denied": "error"}
	for id, w := range want {
		if g, ok := got[id]; !ok || g != w {
			t.Errorf("%s outcome %q (present %v), want %q", id, g, ok, w)
		}
	}
	if len(denied) != 1 || denied[0] != "toolu_denied" {
		t.Errorf("denied ids %v", denied)
	}
}
