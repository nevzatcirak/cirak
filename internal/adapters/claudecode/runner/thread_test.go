package runner

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-041 T1 (review #1341 F2): the runner writes the stream's thread id on the history records it appends, for assistant blocks and tool results alike.
func TestRunnerStoresTheStreamThreadOnHistoryRecords(t *testing.T) {
	h := newHarness(t, nil)
	x := h.mustSend(1, "go", "key-0001-thr1")
	c := h.next(1)
	c.emit(h.initLine(1))
	tool := func(parent any, id string) string {
		return js(map[string]any{"type": "assistant", "session_id": uuidN(1), "parent_tool_use_id": parent,
			"message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": id, "name": "Read", "input": map[string]any{"file_path": "/r/a"}}}}})
	}
	res := func(parent any, id string) string {
		return js(map[string]any{"type": "user", "session_id": uuidN(1), "parent_tool_use_id": parent,
			"message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "out"}}}})
	}
	c.emit(tool(nil, "toolu_main"))
	c.emit(res(nil, "toolu_main"))
	c.emit(tool("toolu_parent9", "toolu_sub"))
	c.emit(res("toolu_parent9", "toolu_sub"))
	c.emit(js(map[string]any{"type": "assistant", "session_id": uuidN(1), "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "no key"}}}}))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	h.wait(x.ID)
	rs, err := h.hist.Read(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rs.Records {
		switch r.Kind {
		case claudecode.KindAssistantBlock:
			k := "block:" + r.Block.ID + r.Block.Text
			got[k] = r.Thread
		case claudecode.KindToolResult:
			got["result:"+r.ToolUseID] = r.Thread
		}
	}
	want := map[string]string{"block:toolu_main": claudecode.ThreadMain, "result:toolu_main": claudecode.ThreadMain,
		"block:toolu_sub": "sub:toolu_parent9", "result:toolu_sub": "sub:toolu_parent9", "block:no key": ""}
	for k, w := range want {
		if g, ok := got[k]; !ok || g != w {
			t.Errorf("%s thread = %q (present %v), want %q", k, g, ok, w)
		}
	}
}
