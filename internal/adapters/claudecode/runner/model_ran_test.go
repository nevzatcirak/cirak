package runner

import (
	"context"
	"sync"
	"testing"
)

func (h *harness) assistantOf(n int, model, parent string) string {
	msg := map[string]any{"content": []any{map[string]any{"type": "text", "text": "x"}}}
	if model != "" {
		msg["model"] = model
	}
	m := map[string]any{"type": "assistant", "session_id": uuidN(n), "message": msg}
	switch parent {
	case "": // the main conversation: the key is null
		m["parent_tool_use_id"] = nil
	case "-": // the key is absent: not the main thread
	default:
		m["parent_tool_use_id"] = parent
	}
	return js(m)
}

// MODEL-PER-AGENT-2: the model that really ran is the stream's (init, then the main conversation's assistant messages), shown with its short form; a subagent's message is not the run's;
// the model that was ASKED for is never shown in its place, and the Bridge is told of each new one once, outside the run's lock.
func TestTheModelThatRanIsTheStreamsNeverTheAskedOne(t *testing.T) {
	var mu sync.Mutex
	var told [][2]string
	h := newHarness(t, nil)
	h.ex.SetModelRan(func(root, model string) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, [2]string{root, model})
	})
	x, _, err := h.ex.Send(context.Background(), Request{Session: h.sessions[0].ID, Prompt: "p", Key: "key-ran-0001", Principal: "tester", Model: "opus", ModelFrom: "prompt"})
	if err != nil {
		t.Fatal(err)
	}
	if x.Model != "" && x.Model != "opus" {
		t.Fatalf("asked: %q", x.Model)
	}
	if x.ModelFrom != "prompt" {
		t.Fatalf("where the asked model came from: %q", x.ModelFrom)
	}
	c := h.next(1)
	if v, _ := h.ex.Get(x.ID); v.ModelRan != "" {
		t.Fatalf("before the stream said anything, the asked model stood in for the ran one: %q", v.ModelRan)
	}
	c.emit(js(map[string]any{"type": "system", "subtype": "init", "cwd": h.root(1), "session_id": uuidN(1), "model": "claude-opus-5-6-20261101", "permissionMode": "default",
		"apiKeySource": "none", "claude_code_version": "2.1.322", "mcp_servers": []any{}, "plugins": []any{}, "tools": []any{"Read", "Glob", "Grep"}}))
	c.emit(h.assistantOf(1, "claude-haiku-4-5", "toolu_sub1")) // a subagent's message: not the run's model
	c.emit(h.assistantOf(1, "claude-sonnet-4-5", "-"))         // the key absent: not the main thread either
	c.emit(h.assistantOf(1, "claude-opus-5-6-20261101", ""))   // unchanged: nobody is told again
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	x = h.wait(x.ID)
	if x.ModelRan != "claude-opus-5-6-20261101" || x.ModelRanShort != "Opus 5.6" {
		t.Fatalf("ran = %q (%q)", x.ModelRan, x.ModelRanShort)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 || told[0] != [2]string{h.root(1), "claude-opus-5-6-20261101"} {
		t.Fatalf("told %v", told)
	}
}

// a stream that never names a model leaves the field absent, whatever was asked
func TestAStreamThatNamesNoModelLeavesTheRanModelAbsent(t *testing.T) {
	h := newHarness(t, nil)
	x, _, err := h.ex.Send(context.Background(), Request{Session: h.sessions[0].ID, Prompt: "p", Key: "key-ran-0002", Principal: "tester", Model: "sonnet"})
	if err != nil {
		t.Fatal(err)
	}
	c := h.next(1)
	c.emit(js(map[string]any{"type": "system", "subtype": "init", "cwd": h.root(1), "session_id": uuidN(1), "permissionMode": "default",
		"apiKeySource": "none", "claude_code_version": "2.1.322", "mcp_servers": []any{}, "plugins": []any{}, "tools": []any{"Read", "Glob", "Grep"}}))
	c.emit(h.assistantOf(1, "", ""))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	x = h.wait(x.ID)
	if x.ModelRan != "" || x.ModelRanShort != "" {
		t.Fatalf("ran = %q (%q), asked sonnet", x.ModelRan, x.ModelRanShort)
	}
}
