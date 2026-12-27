package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// ADR-034 S3 (D53): read_session_history defaults to the newest 5 messages and parts=text_only. These tests pin the defaults, the
// text_only projection for both harnesses, the 16 KiB bound of the default page on the planner's incident shape, the opt-ins and the
// descriptions.

const s3ToolOutput = "TOOL-OUTPUT-MUST-NOT-LEAK"

// s3Messages builds n native messages of the existing fixture session: a user prompt, then assistant messages each holding a text part,
// a reasoning part, a tool part whose output is outputBytes long (and carries s3ToolOutput), a step-finish part and a file part.
func s3Messages(n, outputBytes int) []opencode.Message {
	out := make([]opencode.Message, 0, n)
	for i := 0; i < n; i++ {
		var m opencode.Message
		m.Info.ID = fmt.Sprintf("msg_s3_%03d", i)
		m.Info.SessionID = "ses_existing"
		m.Info.Time.Created = int64(1_700_000_000_000 + i)
		if i == 0 {
			m.Info.Role = "user"
			m.Parts = []json.RawMessage{json.RawMessage(`{"id":"prt_u","type":"text","text":"the prompt"}`)}
			out = append(out, m)
			continue
		}
		m.Info.Role = "assistant"
		m.Info.Time.Completed = m.Info.Time.Created + 1
		m.Info.Finish = "tool-calls"
		if i == n-1 {
			m.Info.Finish = "stop"
			m.Info.Error = json.RawMessage(`{"name":"ProviderError","data":{"message":"rate limited"}}`)
		}
		output := s3ToolOutput + strings.Repeat("x", max(outputBytes-len(s3ToolOutput), 0))
		tool, _ := json.Marshal(map[string]any{"id": fmt.Sprintf("prt_t%d", i), "type": "tool", "tool": "bash", "callID": "call_1",
			"state": map[string]any{"status": "completed", "input": map[string]any{"command": "cat " + s3ToolOutput}, "output": output,
				"title": "cat " + s3ToolOutput, "metadata": map[string]any{"exit": 0, "description": s3ToolOutput}, "time": map[string]any{"start": 1, "end": 2}}})
		m.Parts = []json.RawMessage{
			json.RawMessage(fmt.Sprintf(`{"id":"prt_x%d","type":"text","text":"step %d done"}`, i, i)),
			json.RawMessage(fmt.Sprintf(`{"id":"prt_r%d","type":"reasoning","text":"thinking %d"}`, i, i)),
			tool,
			json.RawMessage(`{"id":"prt_s","type":"step-finish","reason":"tool-calls","tokens":{"input":1,"output":2},"cost":0.1,"snapshot":"` + s3ToolOutput + `"}`),
			json.RawMessage(`{"id":"prt_f","type":"file","mime":"text/plain","url":"data:text/plain;base64,` + s3ToolOutput + `"}`),
			// hostile or future shapes: a non-string type and no type at all
			json.RawMessage(`{"type":5,"output":"` + s3ToolOutput + `"}`),
			json.RawMessage(`{"output":"` + s3ToolOutput + `"}`),
		}
		out = append(out, m)
	}
	return out
}

func s3Call(t *testing.T, args map[string]any, msgs []opencode.Message) (map[string]any, []map[string]any, int) {
	t.Helper()
	return s3CallWithin(t, args, msgs, 0)
}

// s3LargeCallDeadline is the call deadline of the large-history test only: the 1.5 MB and 5 MB native reads and their projection are slow under a
// loaded -race run, and the 2 s of invoke made that test flaky (R940-FIX-1). The size assertion is unchanged; only the time allowed to answer is.
const s3LargeCallDeadline = 60 * time.Second

// s3CallWithin is s3Call with an explicit call deadline (0: the 2 s of invoke).
func s3CallWithin(t *testing.T, args map[string]any, msgs []opencode.Message, deadline time.Duration) (map[string]any, []map[string]any, int) {
	t.Helper()
	client, f, _, _ := integration(t, true)
	f.mu.Lock()
	f.messages = msgs
	f.mu.Unlock()
	if args == nil {
		args = map[string]any{}
	}
	args["session_id"] = "opencode:ses_existing"
	var r *sdk.CallToolResult
	if deadline == 0 {
		r = invoke(t, client, "read_session_history", args, false)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()
		var err error
		if r, err = client.CallTool(ctx, &sdk.CallToolParams{Name: "read_session_history", Arguments: args}); err != nil {
			t.Fatal(err)
		}
		if r.IsError {
			t.Fatalf("read_session_history error: %v", r.Content)
		}
	}
	h := structured(t, r)
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, m := range h["messages"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return h, out, len(raw)
}

func partsOf(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, p := range m["parts"].([]any) {
		out = append(out, p.(map[string]any))
	}
	return out
}

func TestS3HistoryDefaultIsTheNewestFiveTextOnly(t *testing.T) {
	h, msgs, _ := s3Call(t, nil, s3Messages(12, 4096))
	if len(msgs) != 5 {
		t.Fatalf("the default page has %d messages, want 5", len(msgs))
	}
	if id := msgs[4]["info"].(map[string]any)["id"]; id != "msg_s3_011" {
		t.Fatalf("the default page does not end at the newest message: %v", id)
	}
	if h["next_cursor"] == nil || h["next_cursor"] == "" {
		t.Fatalf("older messages remain but no next_cursor: %v", h["next_cursor"])
	}
	raw, _ := json.Marshal(msgs)
	if strings.Contains(string(raw), s3ToolOutput) {
		t.Fatalf("text_only leaked a tool payload: %s", raw)
	}
	for _, m := range msgs {
		parts := partsOf(m)
		if len(parts) != 7 {
			t.Fatalf("text_only dropped a part instead of its payload: %v", parts)
		}
		types := map[string]map[string]any{}
		unknown := 0
		for _, p := range parts {
			types[p["type"].(string)] = p
			if p["type"] == "unknown" {
				unknown++
				if len(p) != 1 {
					t.Errorf("an undecodable part keeps more than its type: %v", p)
				}
			}
		}
		if unknown != 2 {
			t.Errorf("%d undecodable parts reported as unknown, want 2", unknown)
		}
		if types["text"]["text"] == nil || types["reasoning"]["text"] == nil {
			t.Errorf("text or reasoning text dropped: %v", parts)
		}
		tool := types["tool"]
		if tool["tool"] != "bash" || tool["status"] != "completed" || tool["id"] == nil {
			t.Errorf("the tool metadata is not kept: %v", tool)
		}
		for k := range tool {
			if k != "id" && k != "type" && k != "tool" && k != "status" {
				t.Errorf("the tool part keeps %q", k)
			}
		}
		for _, other := range []string{"step-finish", "file"} {
			for k := range types[other] {
				if k != "id" && k != "type" {
					t.Errorf("the %s part keeps %q", other, k)
				}
			}
		}
	}
	last := msgs[4]["info"].(map[string]any)
	if last["finish"] != "stop" || last["error"] == nil {
		t.Errorf("message-level finish/error must stay in the default: %v", last)
	}
}

func TestS3IncidentHistoryPageIsUnderSixteenKiB(t *testing.T) {
	// the planner's live shape: 79 messages, about 1.5 MB of tool outputs
	_, msgs, size := s3CallWithin(t, nil, s3Messages(79, 19*1024), s3LargeCallDeadline)
	if len(msgs) != 5 || size >= 16*1024 {
		t.Fatalf("default page: %d messages, %d bytes (want 5 and < 16 KiB)", len(msgs), size)
	}
	// one 5 MB tool output in the page (inside the 8 MiB native read bound)
	big := s3Messages(2, 5<<20)
	_, msgs, size = s3CallWithin(t, nil, big, s3LargeCallDeadline)
	if len(msgs) != 2 || size >= 16*1024 {
		t.Fatalf("5 MB page: %d messages, %d bytes (want < 16 KiB)", len(msgs), size)
	}
}

func TestS3PartsAllIsTheRawShape(t *testing.T) {
	_, msgs, _ := s3Call(t, map[string]any{"parts": "all"}, s3Messages(8, 64))
	if len(msgs) != 5 {
		t.Fatalf("parts=all keeps the default limit: %d messages", len(msgs))
	}
	raw, _ := json.Marshal(msgs)
	if !strings.Contains(string(raw), `"output":"`+s3ToolOutput) || !strings.Contains(string(raw), `"input"`) {
		t.Fatalf("parts=all must return the tool output and input: %s", raw)
	}
}

func TestS3LimitAndCursorStillPage(t *testing.T) {
	all := s3Messages(9, 64)
	h, msgs, _ := s3Call(t, map[string]any{"limit": 2}, all)
	if len(msgs) != 2 || msgs[1]["info"].(map[string]any)["id"] != "msg_s3_008" {
		t.Fatalf("limit 2: %v", msgs)
	}
	cursor, _ := h["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("no cursor")
	}
	_, older, _ := s3Call(t, map[string]any{"limit": 2, "before": cursor}, all)
	if len(older) != 2 || older[1]["info"].(map[string]any)["id"] != "msg_s3_006" {
		t.Fatalf("the cursor does not page: %v", older)
	}
	_, big, _ := s3Call(t, map[string]any{"limit": 200}, all)
	if len(big) != 9 {
		t.Fatalf("limit 200 on 9 messages: %d", len(big))
	}
}

func TestS3PartsAndLimitAreValidated(t *testing.T) {
	client, _, _, _ := integration(t, true)
	for _, args := range []map[string]any{
		{"session_id": "opencode:ses_existing", "parts": "everything"},
		{"session_id": "opencode:ses_existing", "limit": 201},
		{"session_id": "opencode:ses_existing", "limit": -1},
	} {
		if txt := toolText(invoke(t, client, "read_session_history", args, true)); txt == "" {
			t.Errorf("%v accepted", args)
		}
	}
	if e := validateArgs("read_session_history", args{SessionID: "opencode:ses_existing", Parts: "raw"}); e == nil {
		t.Error("validateArgs accepts an unknown parts value")
	}
	if e := validateArgs("get_session", args{SessionID: "opencode:ses_existing", Parts: "all"}); e == nil {
		t.Error("parts is accepted on another tool")
	}
}

func s3ClaudeRecords(n int) []claudecode.Record {
	var out []claudecode.Record
	at := time.Unix(1_700_000_000, 0)
	seq := int64(0)
	next := func(r claudecode.Record) {
		seq++
		r.Seq, r.ExecutionID, r.At = seq, "exe", at.Add(time.Duration(seq)*time.Second)
		out = append(out, r)
	}
	next(claudecode.Record{Kind: claudecode.KindTurnStart, Prompt: "the prompt"})
	for len(out) < n-1 {
		next(claudecode.Record{Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "text", Text: "working"}})
		next(claudecode.Record{Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", ID: "toolu_1", Name: "Read", Input: `{"file_path":"` + s3ToolOutput + `"}`}})
		next(claudecode.Record{Kind: claudecode.KindToolResult, ToolUseID: "toolu_1", Content: s3ToolOutput + " file contents"})
	}
	next(claudecode.Record{Kind: claudecode.KindTurnEnd, State: "completed"})
	return out
}

func TestS3ClaudeHistoryDefaultIsTheNewestFiveTextOnly(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = claudecode.ReadResult{Records: s3ClaudeRecords(12)}
	h := structured(t, invoke(t, client, "read_session_history", map[string]any{"session_id": claudeGlobal}, false))
	msgs := h["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("Claude default page: %d records, want 5", len(msgs))
	}
	raw, _ := json.Marshal(msgs)
	if strings.Contains(string(raw), s3ToolOutput) {
		t.Fatalf("Claude text_only leaked a tool payload: %s", raw)
	}
	if !strings.Contains(string(raw), `"name":"Read"`) || !strings.Contains(string(raw), `"tool_use_id":"toolu_1"`) || !strings.Contains(string(raw), `"text":"working"`) {
		t.Fatalf("Claude text_only must keep the tool name, the tool_use_id and the text: %s", raw)
	}
	all := structured(t, invoke(t, client, "read_session_history", map[string]any{"session_id": claudeGlobal, "parts": "all"}, false))
	raw, _ = json.Marshal(all["messages"])
	if len(all["messages"].([]any)) != 5 || !strings.Contains(string(raw), s3ToolOutput+" file contents") || !strings.Contains(string(raw), `"input"`) {
		t.Fatalf("Claude parts=all must keep the record form: %s", raw)
	}
	// the execution result is not a history page: every record of the execution, in the record form
	res, err := bridge.claudeHistory(context.Background(), nil, claudeUUID, args{}, "exe")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(res.Messages)
	if len(res.Messages) != 14 || !strings.Contains(string(raw), s3ToolOutput+" file contents") {
		t.Fatalf("the execution result lost records or payloads: %d records", len(res.Messages))
	}
}

func TestS3DescriptionsAndInstructionsCarryTheSequence(t *testing.T) {
	client, _, _, _ := integration(t, true)
	tools, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var desc string
	var schemaRaw []byte
	for _, tool := range tools.Tools {
		if tool.Name == "read_session_history" {
			desc = tool.Description
			schemaRaw, _ = json.Marshal(tool.InputSchema)
		}
	}
	for _, want := range []string{"5", "text_only", "parts=all", "get_execution_result"} {
		if !strings.Contains(desc, want) {
			t.Errorf("read_session_history description lacks %q: %s", want, desc)
		}
	}
	if strings.Contains(desc, "omit pagination") || strings.Contains(desc, "20–50") {
		t.Errorf("the description keeps the removed full-list path: %s", desc)
	}
	var sch struct {
		Properties map[string]struct {
			Enum    []any           `json:"enum"`
			Default json.RawMessage `json:"default"`
			Minimum *float64        `json:"minimum"`
			Maximum *float64        `json:"maximum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schemaRaw, &sch); err != nil {
		t.Fatal(err)
	}
	p, l := sch.Properties["parts"], sch.Properties["limit"]
	if fmt.Sprint(p.Enum) != "[text_only all]" || string(p.Default) != `"text_only"` {
		t.Errorf("parts schema: %+v", p)
	}
	if string(l.Default) != "5" || l.Minimum == nil || *l.Minimum != 1 || l.Maximum == nil || *l.Maximum != 200 {
		t.Errorf("limit schema: default %s min %v max %v", l.Default, l.Minimum, l.Maximum)
	}
	instr := client.InitializeResult().Instructions
	for _, want := range []string{"get_execution_status", "get_execution_result", "summary", "read_session_history", "limit 5", "text_only", "never request a whole transcript"} {
		if !strings.Contains(instr, want) {
			t.Errorf("the server instructions lack %q", want)
		}
	}
	if strings.Contains(instr, "20–50") {
		t.Error("the server instructions still prefer 20–50 message pages")
	}
}

// The server applies the defaults itself, not only through the schema defaults the SDK fills in: a caller that reaches the
// handler without them still gets the bounded, projected page.
func TestS3ServerSideDefaultsWithoutTheSchema(t *testing.T) {
	if historyLimit(args{}) != 5 || historyLimit(args{Limit: 9}) != 9 {
		t.Fatalf("historyLimit default %d", historyLimit(args{}))
	}
	if !historyTextOnly(args{}) || !historyTextOnly(args{Parts: "text_only"}) || historyTextOnly(args{Parts: "all"}) {
		t.Fatal("historyTextOnly default")
	}
	_, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = claudecode.ReadResult{Records: s3ClaudeRecords(12)}
	h, err := bridge.claudeHistory(context.Background(), nil, claudeUUID, args{}, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(h.Messages)
	if len(h.Messages) != 5 || strings.Contains(string(raw), s3ToolOutput) {
		t.Fatalf("the Claude page without schema defaults: %d records, leak %v", len(h.Messages), strings.Contains(string(raw), s3ToolOutput))
	}
}

// R940-FIX-2 (#958 P3-1): the server instructions carry the S1, S2 and S3 sentences together; a merge or an edit that drops one of them fails here.
func TestInstructionsKeepTheS1S2AndS3Sentences(t *testing.T) {
	client, _, _, _ := integration(t, true)
	instr := client.InitializeResult().Instructions
	for name, want := range map[string]string{
		"S1 wait_execution":      "To supervise a running execution, call wait_execution (at most 25 s per call, until=attention by default)",
		"S1 level-triggered":     "its attention result is level-triggered",
		"S2 bounded summary":     "Read execution results through the default bounded summary (get_execution_result, at most 16 KiB, no messages)",
		"S2 view=full pages":     "use view=full pages only when the transcript itself is needed, following next_cursor with the same max_bytes",
		"S3 history sequence":    "read_session_history (limit 5, text_only by default) only for what the summary cannot answer",
		"S3 no whole transcript": "never request a whole transcript",
	} {
		if !strings.Contains(instr, want) {
			t.Errorf("the server instructions lost the %s sentence (%q)", name, want)
		}
	}
}

// D142 (task #2033): the instructions say what a create without an agent does, so that a Chat that wants to go on with an agent knows how.
func TestInstructionsSayThatACreateWithoutAnAgentMakesANewOne(t *testing.T) {
	client, _, _, _ := integration(t, true)
	instr := client.InitializeResult().Instructions
	for _, want := range []string{"create_session with a project and no agent makes a new agent", "to go on with an agent, name it or continue its session"} {
		if !strings.Contains(instr, want) {
			t.Errorf("the server instructions lack %q", want)
		}
	}
}

// R940-FIX-2 (#958 P3-2): max_bytes reaches the full view over MCP. A cursor is bound to the max_bytes it was issued for, so a cursor for 9000 is
// accepted with max_bytes 9000 and refused with the default; a server that dropped max_bytes from the registration would see the default for both.
func TestResultMaxBytesReachesTheFullViewOverMCP(t *testing.T) {
	c, _, _, _ := integration(t, true)
	x := startResultRun(t, c)
	awaitExecution(t, c, x.ID, "completed")
	page := decode[ResultView](t, invoke(t, c, "get_execution_result", ResultInput{ExecutionID: x.ID, View: "full", MaxBytes: 9000}, false))
	if page.View != ResultViewFull || len(page.Messages) == 0 || page.Bytes > 9000 {
		t.Fatalf("full view with max_bytes 9000 = %+v", page)
	}
	cursor := encodeResultCursor(x.ID, 1, 9000)
	ok := decode[ResultView](t, invoke(t, c, "get_execution_result", ResultInput{ExecutionID: x.ID, View: "full", MaxBytes: 9000, Cursor: cursor}, false))
	if ok.View != ResultViewFull || len(ok.Messages) != 1 {
		t.Fatalf("the 9000 cursor with max_bytes 9000 = %+v", ok)
	}
	r, err := callResultRaw(t, c, ResultInput{ExecutionID: x.ID, View: "full", Cursor: cursor})
	if err == nil && (r == nil || !r.IsError) {
		t.Fatal("a cursor issued for max_bytes 9000 was accepted with the default max_bytes: max_bytes did not reach the view")
	}
}
