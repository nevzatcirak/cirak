package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// D70 (task #1124) at the MCP layer. A Claude session the Bridge did not run (a worker started in a terminal) has an empty Bridge record; its native transcript is read, read-only
// and bounded, for read_session_history, and an unanswered question makes the session `waiting_for_input` in get_session, find_sessions and list_sessions, with the redacted
// question and its age. Cirak never answers it: nothing here sends, interrupts or spawns.

type nativeRoot struct {
	*fakeRootClaude
	mu    sync.Mutex
	tail  claudecode.Tail
	err   error
	calls []claudecode.Admitted
}

func (n *nativeRoot) NativeTail(_ context.Context, adm claudecode.Admitted, _ time.Time) (claudecode.Tail, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, adm)
	return n.tail, n.err
}

func (n *nativeRoot) callCount() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.calls) }

var asked = time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)

func nativeRig(t *testing.T) (*nativeRoot, *Server, string, func(string, map[string]any) map[string]any) {
	t.Helper()
	client, _, bridge, _ := integration(t, true)
	f, id := enableRootClaude(t, bridge)
	adm := &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Dir: f.admit[id].Root, Transcript: "/home/x/.claude/projects/p/" + rootClaudeUUID + ".jsonl", MTime: asked}
	s := f.admit[id]
	s.Admitted = adm
	f.admit[id] = s
	f.list = []claudecode.Session{{ID: id, Root: s.Root, Admitted: adm}}
	n := &nativeRoot{fakeRootClaude: f}
	bridge.Claude = n
	bridge.nativeNow = func() time.Time { return asked.Add(42 * time.Minute) }
	call := func(tool string, a map[string]any) map[string]any {
		return structured(t, invoke(t, client, tool, a, false))
	}
	return n, bridge, id, call
}

func tailOf(recs ...claudecode.TailRecord) claudecode.Tail {
	return claudecode.Tail{Records: recs, MTime: asked}
}

func rec(role, kind, text string, at time.Time) claudecode.TailRecord {
	return claudecode.TailRecord{Role: role, Kind: kind, Text: text, At: at}
}

func TestHistoryOfASessionTheBridgeDidNotRunComesFromItsNativeTranscript(t *testing.T) {
	n, _, id, call := nativeRig(t)
	n.tail = tailOf(
		rec("user", "text", "please fix the bug", asked.Add(-time.Hour)),
		rec("assistant", "text", "Looking at it.", asked.Add(-59*time.Minute)),
		claudecode.TailRecord{Role: "assistant", Kind: "tool_use", Tool: "Bash", ToolUseID: "toolu_1", At: asked.Add(-58 * time.Minute)},
		claudecode.TailRecord{Role: "tool", Kind: "tool_result", ToolUseID: "toolu_1", Text: "output with details", At: asked.Add(-57 * time.Minute)},
		rec("assistant", "text", "Done.", asked.Add(-56*time.Minute)),
	)
	n.tail.Truncated = true
	h := call("read_session_history", map[string]any{"session_id": id})
	if h["source"] != "native_transcript" || h["history_complete"] != false || h["history_truncated"] != true {
		t.Fatalf("source %v complete %v truncated %v", h["source"], h["history_complete"], h["history_truncated"])
	}
	msgs := h["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("%d messages, want the 5 records", len(msgs))
	}
	first := msgs[0].(map[string]any)
	if first["info"].(map[string]any)["role"] != "user" || !strings.Contains(string(mustJSON(t, first)), "please fix the bug") {
		t.Errorf("first message: %v", first)
	}
	// the default projection keeps text and drops the tool payload, like the Bridge's own records
	if strings.Contains(string(mustJSON(t, msgs)), "output with details") {
		t.Error("a tool result's text reached a text_only page")
	}
	all := call("read_session_history", map[string]any{"session_id": id, "parts": "all", "limit": 10})
	if !strings.Contains(string(mustJSON(t, all)), "output with details") {
		t.Error("parts=all dropped the tool result")
	}
	// the limit applies to the newest records
	two := call("read_session_history", map[string]any{"session_id": id, "limit": 2})["messages"].([]any)
	if len(two) != 2 || !strings.Contains(string(mustJSON(t, two[1])), "Done.") {
		t.Errorf("limit 2: %v", two)
	}
	if n.spawned != 0 {
		t.Error("a read started a child")
	}
}

func TestTheBridgesOwnRecordWinsWhenItHasOne(t *testing.T) {
	n, _, id, call := nativeRig(t)
	n.tail = tailOf(rec("user", "text", "from the transcript", asked))
	n.history = claudecode.ReadResult{Records: []claudecode.Record{{Seq: 1, At: asked, Kind: claudecode.KindTurnStart, ExecutionID: "e1", Prompt: "from the bridge"}}}
	h := call("read_session_history", map[string]any{"session_id": id})
	if h["source"] != "bridge_record" || n.callCount() != 0 || strings.Contains(string(mustJSON(t, h)), "from the transcript") {
		t.Fatalf("source %v, native reads %d", h["source"], n.callCount())
	}
}

func TestANativeReadThatFailsLeavesTheEmptyBridgeRecordNotAnError(t *testing.T) {
	for name, err := range map[string]error{"a refused file": claudecode.ErrTailRefused, "a changed chain": claudecode.ErrChainChanged, "an I/O error": errors.New("read: input/output error")} {
		n, _, id, call := nativeRig(t)
		n.err = err
		h := call("read_session_history", map[string]any{"session_id": id})
		if h["source"] != "bridge_record" || len(h["messages"].([]any)) != 0 {
			t.Errorf("%s: %v", name, h)
		}
		if strings.Contains(string(mustJSON(t, h)), "input/output") {
			t.Errorf("%s: the error text reached the answer", name)
		}
	}
}

func TestOnlyARootAdmittedSessionIsEverReadNatively(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	n := &nativeRoot{fakeRootClaude: &fakeRootClaude{fakeClaude: f, admit: map[string]claudecode.Session{}}}
	n.tail = tailOf(rec("user", "text", "x", asked))
	bridge.Claude = n
	h := structured(t, invoke(t, client, "read_session_history", map[string]any{"session_id": claudeGlobal}, false))
	if h["source"] != "bridge_record" || n.callCount() != 0 {
		t.Fatalf("an explicit-list session: source %v, native reads %d", h["source"], n.callCount())
	}
}

func TestAnAdapterWithoutTheNativeTailSimplyHasNoNativeHistory(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableRootClaude(t, bridge) // a fakeRootClaude has no NativeTail
	adm := &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Transcript: "/t.jsonl", MTime: asked}
	s := f.admit[id]
	s.Admitted = adm
	f.admit[id] = s
	h := structured(t, invoke(t, client, "read_session_history", map[string]any{"session_id": id}, false))
	if h["source"] != "bridge_record" || len(h["messages"].([]any)) != 0 {
		t.Fatalf("%v", h)
	}
}

func TestAnUnansweredQuestionMakesTheSessionWaitingForInput(t *testing.T) {
	n, _, id, call := nativeRig(t)
	n.tail = tailOf(rec("user", "text", "go", asked.Add(-time.Hour)))
	n.tail.Waiting = &claudecode.Waiting{Question: "Which database should I use? (options: pg | sqlite)", ToolUseID: "toolu_q1", At: asked}
	v := call("get_session", map[string]any{"session_id": id})
	if v["state"] != "waiting_for_input" {
		t.Fatalf("state %v", v["state"])
	}
	w := v["waiting_input"].(map[string]any)
	if w["question"] != "Which database should I use? (options: pg | sqlite)" || w["age_seconds"] != float64(42*60) || w["asked_at"] != "2026-12-12T09:30:00Z" || w["source"] != "native_transcript" {
		t.Fatalf("waiting_input %v", w)
	}
	if n.spawned != 0 {
		t.Error("reading a question started a child")
	}
}

func TestOnlyAnIdleSessionIsWaitingForInput(t *testing.T) {
	n, _, id, call := nativeRig(t)
	n.tail = tailOf()
	n.tail.Waiting = &claudecode.Waiting{Question: "q?", ToolUseID: "toolu_q1", At: asked}
	// the Bridge runs a prompt in it: running wins, and the transcript is not even read
	n.state = "running"
	before := n.callCount()
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "running" || v["waiting_input"] != nil {
		t.Fatalf("running: %v", v)
	}
	if n.callCount() != before {
		t.Error("the transcript was read for a session the Bridge is running")
	}
	n.state = "unknown"
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "unknown" || v["waiting_input"] != nil {
		t.Fatalf("unknown: %v", v)
	}
	// answered (no waiting): idle
	n.state = "idle"
	n.tail.Waiting = nil
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "idle" || v["waiting_input"] != nil {
		t.Fatalf("answered: %v", v)
	}
	// a failed read leaves the adapter's own state
	n.err = claudecode.ErrTailRefused
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "idle" {
		t.Fatalf("a refused read: %v", v)
	}
}

func TestTheNativeTailIsKeptForAFewSecondsPerTranscriptAndRereadWhenItChanges(t *testing.T) {
	n, bridge, id, call := nativeRig(t)
	n.tail = tailOf()
	call("get_session", map[string]any{"session_id": id})
	call("get_session", map[string]any{"session_id": id})
	call("get_session", map[string]any{"session_id": id})
	if got := n.callCount(); got != 1 {
		t.Fatalf("%d reads for three calls inside the window, want 1", got)
	}
	// a changed modification time is a changed file: read again at once
	f := n.fakeRootClaude
	s := f.admit[id]
	changed := *s.Admitted
	changed.MTime = asked.Add(time.Second)
	s.Admitted = &changed
	f.admit[id] = s
	call("get_session", map[string]any{"session_id": id})
	if got := n.callCount(); got != 2 {
		t.Fatalf("%d reads after the file changed, want 2", got)
	}
	// and after the window the same file is read again
	now := asked.Add(time.Hour)
	bridge.nativeNow = func() time.Time { return now }
	call("get_session", map[string]any{"session_id": id})
	if got := n.callCount(); got != 3 {
		t.Fatalf("%d reads after the window, want 3", got)
	}
}

func TestTheStateFilterNamesTheNewState(t *testing.T) {
	if !strings.Contains(waitingForInputWord, "waiting_for_input") {
		t.Fatal("the closed word changed")
	}
	enum := stateFilterEnum()
	var ok bool
	for _, w := range enum {
		ok = ok || w == any("waiting_for_input")
	}
	if !ok {
		t.Errorf("the state filter lacks waiting_for_input: %v", enum)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The listings carry the state and the question too: the same admission and the same single read per transcript.
func TestWaitingForInputAppearsInTheSessionListings(t *testing.T) {
	e := newDiscoveryEnv(t, false)
	f, id := enableRootClaude(t, e.s)
	adm := &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Dir: f.admit[id].Root, Transcript: "/home/x/.claude/projects/p/" + rootClaudeUUID + ".jsonl", MTime: asked}
	f.list = []claudecode.Session{{ID: id, Root: f.admit[id].Root, Admitted: adm}}
	n := &nativeRoot{fakeRootClaude: f}
	n.tail = tailOf()
	n.tail.Waiting = &claudecode.Waiting{Question: "Which one?", ToolUseID: "toolu_q1", At: asked}
	e.s.Claude = n
	e.s.nativeNow = func() time.Time { return asked.Add(90 * time.Second) }
	for _, tool := range []string{"find_sessions", "list_sessions"} {
		var row map[string]any
		for _, r := range structured(t, invoke(t, e.client, tool, map[string]any{}, false))["sessions"].([]any) {
			if r.(map[string]any)["session_id"] == id {
				row = r.(map[string]any)
			}
		}
		if row == nil {
			t.Fatalf("%s did not list the Claude session", tool)
		}
		w, _ := row["waiting_input"].(map[string]any)
		if row["state"] != "waiting_for_input" || w == nil || w["question"] != "Which one?" || w["age_seconds"] != float64(90) {
			t.Errorf("%s row: %v", tool, row)
		}
	}
	if got := n.callCount(); got != 1 {
		t.Errorf("%d transcript reads for two listings of one transcript, want 1", got)
	}
	if n.spawned != 0 {
		t.Error("a listing started a child")
	}
}
