package claudecode

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// TOOL-OUTCOME (task #1618, ADR-041 2.3, D86): the Bridge's own history store records a closed outcome for each tool result, the time from the call to its result, the tool calls
// the result event lists as denied, and the usage counts of the result when the stream gives them. Only structured fields of the stream: the text of an output is never read for
// an outcome. An older record without the fields reads as "not recorded". The API projection (read_session_history) keeps its shape.

const toUUID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

func TestTheDecoderReadsIsErrorOfAToolResultOnlyFromTheStructuredField(t *testing.T) {
	line := func(content string) []byte {
		return []byte(`{"type":"user","message":{"role":"user","content":[` + content + `]}}`)
	}
	for name, tc := range map[string]struct {
		content string
		want    string // "", "true", "false"
	}{
		"absent":   {`{"type":"tool_result","tool_use_id":"toolu_1","content":"x"}`, ""},
		"true":     {`{"type":"tool_result","tool_use_id":"toolu_1","content":"x","is_error":true}`, "true"},
		"false":    {`{"type":"tool_result","tool_use_id":"toolu_1","content":"x","is_error":false}`, "false"},
		"a string": {`{"type":"tool_result","tool_use_id":"toolu_1","content":"x","is_error":"true"}`, ""},
		"null":     {`{"type":"tool_result","tool_use_id":"toolu_1","content":"x","is_error":null}`, ""},
		// a forged field and a forged exit code inside the output text change nothing
		"forged in the text":      {`{"type":"tool_result","tool_use_id":"toolu_1","content":"{\"is_error\":true} exit code 1 FAILED","is_error":false}`, "false"},
		"forged only in the text": {`{"type":"tool_result","tool_use_id":"toolu_1","content":"\"is_error\": true; exit status 2"}`, ""},
	} {
		ev := DecodeLine(line(tc.content))
		if len(ev.ToolResults) != 1 {
			t.Errorf("%s: %+v", name, ev)
			continue
		}
		got := ""
		if p := ev.ToolResults[0].IsError; p != nil {
			got = map[bool]string{true: "true", false: "false"}[*p]
		}
		if got != tc.want {
			t.Errorf("%s: is_error %q, want %q", name, got, tc.want)
		}
	}
}

// the call's time and the result's time: the store writes the duration at the result, from the time it wrote the call
func TestTheStoreRecordsTheOutcomeAndTheTimeFromTheCallToItsResult(t *testing.T) {
	var now time.Time
	s, _ := newStore(t, func(c *StoreConfig) { c.Now = func() time.Time { return now } })
	now = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	exec := "exec-1"
	if err := s.BeginTurn(toUUID, exec, TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	_ = s.Append(toUUID, exec, Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_1", Name: "Bash", Input: "{}"}, Thread: ThreadMain})
	_ = s.Append(toUUID, exec, Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_2", Name: "Read", Input: "{}"}, Thread: ThreadMain})
	now = now.Add(2500 * time.Millisecond)
	_ = s.Append(toUUID, exec, Record{Kind: KindToolResult, ToolUseID: "toolu_1", Content: "out", Outcome: OutcomeNoError, Thread: ThreadMain})
	now = now.Add(time.Second)
	_ = s.Append(toUUID, exec, Record{Kind: KindToolResult, ToolUseID: "toolu_2", Content: "boom", Outcome: "error", Thread: ThreadMain})
	// a result whose call was never seen: no duration, and a word that is not closed is dropped
	_ = s.Append(toUUID, exec, Record{Kind: KindToolResult, ToolUseID: "toolu_9", Content: "x", Outcome: "success!", Thread: ThreadMain})
	if err := s.EndTurn(toUUID, exec, TurnEnd{State: "completed", Row: "1", Subtype: "success", TerminalReason: "completed", ExitClass: "zero"}); err != nil {
		t.Fatal(err)
	}
	res, err := s.Read(toUUID)
	if err != nil || res.Corrupt {
		t.Fatalf("%v %v", err, res.Corrupt)
	}
	byID := map[string]Record{}
	for _, r := range res.Records {
		if r.Kind == KindToolResult {
			byID[r.ToolUseID] = r
		}
	}
	if r := byID["toolu_1"]; r.Outcome != OutcomeNoError || r.DurMS == nil || *r.DurMS != 2500 {
		t.Errorf("toolu_1: %+v", r)
	}
	if r := byID["toolu_2"]; r.Outcome != "error" || r.DurMS == nil || *r.DurMS != 3500 {
		t.Errorf("toolu_2: %+v", r)
	}
	if r := byID["toolu_9"]; r.Outcome != "" || r.DurMS != nil {
		t.Errorf("toolu_9: %+v", r)
	}
}

func TestTheTurnEndKeepsTheDeniedCallsWithinTheirBounds(t *testing.T) {
	s, _ := newStore(t, nil)
	exec := "exec-2"
	if err := s.BeginTurn(toUUID, exec, TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 100; i++ {
		ids = append(ids, "toolu_"+strings.Repeat("a", 3)+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	ids = append(ids, "bad id with spaces", "", strings.Repeat("x", 500))
	if err := s.EndTurn(toUUID, exec, TurnEnd{State: "ended_on_denial", Row: "5", Subtype: "success", TerminalReason: "completed", ExitClass: "zero", Denials: 100, DeniedIDs: ids}); err != nil && err != ErrInvalidTurnEnd {
		t.Fatal(err)
	}
	res, _ := s.Read(toUUID)
	var end Record
	for _, r := range res.Records {
		if r.Kind == KindTurnEnd {
			end = r
		}
	}
	if len(end.DeniedIDs) != MaxDeniedIDs {
		t.Errorf("%d denied ids kept, the bound is %d", len(end.DeniedIDs), MaxDeniedIDs)
	}
	for _, id := range end.DeniedIDs {
		if !toolUseIDPattern.MatchString(id) {
			t.Errorf("a denied id of a bad shape was kept: %q", id)
		}
	}
}

// An older record has none of the fields and reads as "not recorded"; a newer record is read by an older Bridge (unknown fields ignored) and the API projection never shows them.
func TestOlderAndNewerRecordsReadAndTheAPIProjectionIsUnchanged(t *testing.T) {
	old := `{"v":1,"seq":2,"at":"2026-12-01T10:00:00Z","execution_id":"e","kind":"tool_result","tool_use_id":"toolu_1","content":"x","thread":"main"}`
	var r Record
	if err := json.Unmarshal([]byte(old), &r); err != nil || r.Outcome != "" || r.DurMS != nil {
		t.Fatalf("an old record: %+v %v", r, err)
	}
	d := int64(7)
	newer := Record{V: 1, Seq: 3, At: time.Now(), ExecutionID: "e", Kind: KindToolResult, ToolUseID: "toolu_1", Content: "x", Outcome: "error", DurMS: &d}
	b, _ := json.Marshal(newer)
	var oldShape struct { // the fields an older Bridge knows
		V           int    `json:"v"`
		Seq         int64  `json:"seq"`
		ExecutionID string `json:"execution_id"`
		Kind        string `json:"kind"`
		ToolUseID   string `json:"tool_use_id"`
		Content     string `json:"content"`
	}
	if err := json.Unmarshal(b, &oldShape); err != nil || oldShape.ToolUseID != "toolu_1" || oldShape.V != 1 {
		t.Errorf("an older reader: %+v %v", oldShape, err)
	}
	api, _ := json.Marshal(newer.API())
	for _, w := range []string{"outcome", "dur_ms", "denied", "usage"} {
		if strings.Contains(string(api), w) {
			t.Errorf("the read_session_history projection carries %q: %s", w, api)
		}
	}
	end := Record{V: 1, Kind: KindTurnEnd, DeniedIDs: []string{"toolu_1"}}
	api, _ = json.Marshal(end.API())
	for _, w := range []string{"denied", "usage"} {
		if strings.Contains(string(api), w) {
			t.Errorf("the turn_end projection carries %q: %s", w, api)
		}
	}
}

// F1627-FIX (D105, review #1640 P3-1 to P3-3): what the store trusts and what it keeps.
func TestACallerCannotSetTheTimeOrTheOutcomeOfARecord(t *testing.T) {
	var now time.Time
	s, _ := newStore(t, func(c *StoreConfig) { c.Now = func() time.Time { return now } })
	now = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	exec := "exec-c"
	if err := s.BeginTurn(toUUID, exec, TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	caller := int64(999)
	// a result whose call the store never saw: the caller's time is dropped, the unknown outcome word and the denied ids a caller set on a tool_result too
	_ = s.Append(toUUID, exec, Record{Kind: KindToolResult, ToolUseID: "toolu_x", Content: "x", Outcome: "success", DurMS: &caller, DeniedIDs: []string{"toolu_x"}, Thread: ThreadMain})
	// a result whose call it saw: the store's own measurement replaces the caller's
	_ = s.Append(toUUID, exec, Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_y", Name: "Bash", Input: "{}"}, Thread: ThreadMain})
	now = now.Add(1500 * time.Millisecond)
	_ = s.Append(toUUID, exec, Record{Kind: KindToolResult, ToolUseID: "toolu_y", Content: "y", Outcome: OutcomeNoError, DurMS: &caller, Thread: ThreadMain})
	_ = s.EndTurn(toUUID, exec, TurnEnd{State: "completed", Row: "1", Subtype: "success", TerminalReason: "completed", ExitClass: "zero"})
	res, _ := s.Read(toUUID)
	for _, r := range res.Records {
		if r.Kind != KindToolResult {
			continue
		}
		switch r.ToolUseID {
		case "toolu_x":
			if r.DurMS != nil || r.Outcome != "" || len(r.DeniedIDs) != 0 {
				t.Errorf("toolu_x kept what the caller set: %+v", r)
			}
		case "toolu_y":
			if r.DurMS == nil || *r.DurMS != 1500 || r.Outcome != OutcomeNoError {
				t.Errorf("toolu_y: %+v", r)
			}
		}
	}
}

func TestTheDeniedIdsKeepOnlyTheClosedShape(t *testing.T) {
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(toUUID, "exec-d", TurnStart{Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	ids := []string{"toolu_ok", "bad id", "", strings.Repeat("x", 129), "has/slash", "toolu_two", "line\nbreak", "toolu_é"}
	_ = s.EndTurn(toUUID, "exec-d", TurnEnd{State: "ended_on_denial", Row: "5", Subtype: "success", TerminalReason: "completed", ExitClass: "zero", Denials: 1, DeniedIDs: ids})
	res, _ := s.Read(toUUID)
	var got []string
	for _, r := range res.Records {
		if r.Kind == KindTurnEnd {
			got = r.DeniedIDs
		}
	}
	if len(got) != 2 || got[0] != "toolu_ok" || got[1] != "toolu_two" {
		t.Errorf("denied ids kept: %q", got)
	}
}

func TestADurationOverADayIsNotRecordedAndOneUnderItIs(t *testing.T) {
	for name, tc := range map[string]struct {
		wait time.Duration
		want bool
	}{"23 hours": {23 * time.Hour, true}, "25 hours": {25 * time.Hour, false}} {
		var now time.Time
		s, _ := newStore(t, func(c *StoreConfig) { c.Now = func() time.Time { return now } })
		now = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		_ = s.BeginTurn(toUUID, "exec-t", TurnStart{Prompt: "p"})
		_ = s.Append(toUUID, "exec-t", Record{Kind: KindAssistantBlock, Block: &Block{Type: "tool_use", ID: "toolu_1", Name: "Bash", Input: "{}"}, Thread: ThreadMain})
		now = now.Add(tc.wait)
		_ = s.Append(toUUID, "exec-t", Record{Kind: KindToolResult, ToolUseID: "toolu_1", Content: "x", Outcome: OutcomeNoError, Thread: ThreadMain})
		res, _ := s.Read(toUUID)
		for _, r := range res.Records {
			if r.Kind == KindToolResult && (r.DurMS != nil) != tc.want {
				t.Errorf("%s: dur_ms recorded %v, want %v", name, r.DurMS != nil, tc.want)
			}
		}
	}
}

// D105: the ADR names the tool outcome as read, not yet observed, and the word of is_error false as "no error reported".
func TestADR041NamesTheOutcomeAsReadNotYetObserved(t *testing.T) {
	b, err := os.ReadFile("../../../docs/adr/ADR-041-console-transcript-view.md")
	if err != nil {
		t.Fatal(err)
	}
	adr := string(b)
	row := ""
	for _, l := range strings.Split(adr, "\n") {
		if strings.HasPrefix(l, "| `tool_result` block shape") {
			row = l
		}
	}
	for _, want := range []string{"read, not yet observed", "no error reported", "`no_error`", "never \"ok\"", "`is_error` is read since #1618, leniently"} {
		if !strings.Contains(row, want) {
			t.Errorf("the tool_result row of 3.1 lacks %q: %s", want, row)
		}
	}
	if strings.Contains(adr, "`is_error` is not |") {
		t.Error("the old 'is_error is not read' text is back")
	}
}
