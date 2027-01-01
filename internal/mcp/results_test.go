package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-034 S2 (D53): compact execution results. The planner's incident shape is 79 messages with about 1.5 MB of tool outputs; the default summary of it
// must stay under 16 KiB, and every size below is the marshaled size of the response.

const toolOutputCanary = "TOOLOUTPUT-CANARY-"

func msg(id, role, parent string, completed int64, parts ...string) opencode.Message {
	m := opencode.Message{}
	m.Info.ID, m.Info.Role, m.Info.SessionID, m.Info.ParentID = id, role, "ses_x", parent
	m.Info.Time.Created, m.Info.Time.Completed = 1_700_000_000_000, completed
	for _, p := range parts {
		m.Parts = append(m.Parts, json.RawMessage(p))
	}
	return m
}

func textPartJSON(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "text", "text": text})
	return string(b)
}

func toolPartJSON(tool, status string, outputBytes int) string {
	b, _ := json.Marshal(map[string]any{"type": "tool", "tool": tool, "callID": "call_1", "state": map[string]any{"status": status, "title": "t", "input": map[string]any{"path": "/secret/path"},
		"output": toolOutputCanary + strings.Repeat("x", outputBytes)}})
	return string(b)
}

const stepFinish = `{"type":"step-finish","reason":"stop","cost":0.01,"tokens":{"input":100,"output":20,"reasoning":5,"cache":{"read":7,"write":3}}}`

func resExec() execution.Execution {
	return execution.Execution{ID: "exe_one", SessionID: "opencode:ses_x", MessageID: "msg_user", State: "completed", Started: time.Unix(1_700_000_000, 0).UTC(), Updated: time.Unix(1_700_000_100, 0).UTC()}
}

// incident is the planner's shape: a user prompt with a diff summary, 77 tool-heavy assistant messages of about 19.5 KB each and a final assistant message.
func incident() []opencode.Message {
	user := msg("msg_user", "user", "", 0, textPartJSON("PROMPT-TEXT-CANARY please do the work"))
	user.Info.Summary = json.RawMessage(`{"diffs":[{"file":"a.go","additions":6,"deletions":1},{"file":"b.go","additions":4,"deletions":2}]}`)
	msgs := []opencode.Message{user}
	for i := 0; i < 77; i++ {
		tool := "bash"
		if i%2 == 1 {
			tool = "edit"
		}
		msgs = append(msgs, msg(fmt.Sprintf("msg_a%02d", i), "assistant", "msg_user", 1_700_000_001_000+int64(i), toolPartJSON(tool, "completed", 19_000), stepFinish))
	}
	msgs = append(msgs, msg("msg_final", "assistant", "msg_user", 1_700_000_090_000, textPartJSON("FINAL-ANSWER: the change is done and the tests pass."), toolPartJSON("bash", "error", 100), stepFinish))
	return msgs
}

func rawSize(msgs []opencode.Message) int {
	b, _ := json.Marshal(msgs)
	return len(b)
}

func marshaled(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSummaryOfTheIncidentIsUnderTheCapAndComplete(t *testing.T) {
	msgs := incident()
	if len(msgs) != 79 || rawSize(msgs) < 1_400_000 {
		t.Fatalf("the fixture is not the incident shape: %d messages, %d bytes", len(msgs), rawSize(msgs))
	}
	v, err := buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), msgs)
	if err != nil {
		t.Fatal(err)
	}
	body := marshaled(t, v)
	if len(body) >= 16*1024 || v.Bytes != len(body) {
		t.Fatalf("summary = %d bytes (bytes field %d), want under 16 KiB and measured", len(body), v.Bytes)
	}
	s := v.Summary
	if s == nil || s.FinalText == nil || !strings.HasPrefix(s.FinalText.Text, "FINAL-ANSWER") || s.FinalText.MessageID != "msg_final" || s.MessageCount != 79 {
		t.Fatalf("summary = %+v", s)
	}
	if s.DiffStat == nil || !s.DiffStat.Computed || s.DiffStat.Files != 2 || s.DiffStat.Additions != 10 || s.DiffStat.Deletions != 3 {
		t.Fatalf("diff stat = %+v", s.DiffStat)
	}
	counts := map[string]int{}
	for _, c := range s.ToolCalls {
		counts[c.Tool+"/"+c.Status] = c.Count
	}
	if counts["bash/completed"] != 39 || counts["edit/completed"] != 38 || counts["bash/error"] != 1 || len(s.ToolCalls) != 3 {
		t.Fatalf("tool calls = %+v", s.ToolCalls)
	}
	if s.Cost == nil || s.Cost.Tokens == nil || s.Cost.Tokens.Input != 7800 || s.Cost.Tokens.Output != 1560 || s.Cost.Tokens.CacheRead != 546 {
		t.Fatalf("tokens = %+v", s.Cost)
	}
	if len(v.Messages) != 0 || !v.MessagesOmitted || !v.Untrusted || v.View != ResultViewSummary {
		t.Fatalf("envelope = %+v", v)
	}
	for _, banned := range []string{toolOutputCanary, "PROMPT-TEXT-CANARY", "/secret/path", `"output":"`, `"input":{`, `"title"`} {
		if strings.Contains(body, banned) {
			t.Fatalf("the summary carries %q", banned)
		}
	}
}

func TestSummaryNeverInventsTokensOrCost(t *testing.T) {
	msgs := []opencode.Message{msg("msg_user", "user", "", 0), msg("msg_a", "assistant", "msg_user", 1, textPartJSON("done"), toolPartJSON("bash", "completed", 10))}
	v, _ := buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), msgs)
	if v.Summary.Cost != nil {
		t.Fatalf("no declared step-finish and no reported cost, yet cost = %+v", v.Summary.Cost)
	}
	x := resExec()
	x.CostUSDReported = 0.25
	v, _ = buildResultView(ResultViewSummary, resultDefaultBytes, "", x, msgs)
	if v.Summary.Cost == nil || v.Summary.Cost.CostUSDReported != 0.25 || v.Summary.Cost.Tokens != nil {
		t.Fatalf("reported cost only: %+v", v.Summary.Cost)
	}
}

func TestDiffStatComesFromTheUserPromptNotTheAssistant(t *testing.T) {
	user := msg("msg_user", "user", "", 0)
	assistant := msg("msg_a", "assistant", "msg_user", 1, textPartJSON("done"))
	assistant.Info.Summary = json.RawMessage(`{"diffs":[{"file":"evil.go","additions":99,"deletions":99}]}`)
	v, _ := buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), []opencode.Message{user, assistant})
	if d := v.Summary.DiffStat; d == nil || d.Computed || d.Files != 0 || d.Additions != 0 {
		t.Fatalf("an absent user summary is 'not computed', never the assistant's: %+v", d)
	}
	user.Info.Summary = json.RawMessage(`{"diffs":[]}`)
	v, _ = buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), []opencode.Message{user, assistant})
	if d := v.Summary.DiffStat; d == nil || !d.Computed || d.Files != 0 {
		t.Fatalf("an empty array is computed with no changes: %+v", d)
	}
}

func TestSummaryStaysUnderTheCapWithEveryFieldFull(t *testing.T) {
	user := msg("msg_user", "user", "", 0)
	user.Info.Summary = json.RawMessage(`{"diffs":[{"file":"a.go","additions":1,"deletions":1}]}`)
	parts := []string{}
	for i := 0; i < 200; i++ {
		parts = append(parts, toolPartJSON(fmt.Sprintf("tool_%03d", i), "completed", 1), stepFinish)
	}
	parts = append(parts, textPartJSON(strings.Repeat("a", 6000)), textPartJSON(strings.Repeat("b", 6000)))
	final := msg("msg_final", "assistant", "msg_user", 5, parts...)
	final.Info.Finish = "stop"
	final.Info.Error = json.RawMessage(`{"name":"MessageAbortedError","data":{"message":"PROVIDER-FREE-TEXT-CANARY"}}`)
	x := resExec()
	x.Error = "UNKNOWN_OUTCOME: " + strings.Repeat("e", 100_000)
	x.CostUSDReported = 1.5
	x.Unresolved = &execution.Unresolved{Reason: "MONITOR_EXPIRED"}
	x.LocalFailure = &execution.LocalFailure{Code: "PRE_SUBMISSION_UNAVAILABLE"}
	x.Exit = &execution.ExitInfo{Class: "signaled"}
	for _, max := range []int{resultDefaultBytes, resultMaxBytes, resultMinBytes} {
		v, err := buildResultView(ResultViewSummary, max, "", x, []opencode.Message{user, final})
		if err != nil {
			t.Fatal(err)
		}
		body := marshaled(t, v)
		limit := minInt(resultSummaryCap, max)
		if len(body) > limit || v.Bytes != len(body) || !v.Truncated {
			t.Fatalf("max_bytes %d: %d bytes (field %d, truncated %v), want at most %d", max, len(body), v.Bytes, v.Truncated, limit)
		}
		if strings.Contains(body, "PROVIDER-FREE-TEXT-CANARY") {
			t.Fatal("the assistant error's message reached the summary")
		}
	}
	// the drop order: tool_calls shrink before the final text does
	v, _ := buildResultView(ResultViewSummary, resultDefaultBytes, "", x, []opencode.Message{user, final})
	if v.Summary.ToolCallMore == 0 || v.Summary.Errors == nil || v.Summary.Errors.AssistantErrorName != "MessageAbortedError" || v.Summary.Errors.AssistantFinish != "stop" {
		t.Fatalf("summary = %+v", v.Summary)
	}
}

func fatMessages() []opencode.Message {
	user := msg("msg_user", "user", "", 0)
	parts := []string{}
	for i := 0; i < 100; i++ {
		parts = append(parts, toolPartJSON(fmt.Sprintf("tool_%03d", i), "completed", 1))
	}
	parts = append(parts, textPartJSON(strings.Repeat("a", 6000)), textPartJSON(strings.Repeat("b", 6000)))
	return []opencode.Message{user, msg("msg_final", "assistant", "msg_user", 5, parts...)}
}

func TestMaxBytesBoundsTheSummaryButNeverRaisesIt(t *testing.T) {
	msgs := fatMessages()
	big, _ := buildResultView(ResultViewSummary, resultMaxBytes, "", resExec(), msgs)
	def, _ := buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), msgs)
	small, _ := buildResultView(ResultViewSummary, resultMinBytes, "", resExec(), msgs)
	if big.Bytes > resultSummaryCap || big.Bytes != def.Bytes {
		t.Fatalf("max_bytes raised the summary cap: %d vs %d", big.Bytes, def.Bytes)
	}
	if small.Bytes > resultMinBytes {
		t.Fatalf("max_bytes 8192 ignored: %d bytes", small.Bytes)
	}
	if small.Bytes >= big.Bytes {
		t.Fatalf("a smaller max_bytes must shrink the summary: %d vs %d", small.Bytes, big.Bytes)
	}
}

func TestFinalTextViewIsBoundedAndCountsWhatItDropped(t *testing.T) {
	huge := strings.Repeat("é", 1_000_000) // 2 MB per part, multi-byte on purpose
	parts := []string{textPartJSON(huge), textPartJSON(huge), textPartJSON(huge)}
	msgs := []opencode.Message{msg("msg_user", "user", "", 0), msg("msg_final", "assistant", "msg_user", 1, parts...)}
	v, err := buildResultView(ResultViewFinalText, resultDefaultBytes, "", resExec(), msgs)
	if err != nil {
		t.Fatal(err)
	}
	body := marshaled(t, v)
	ft := v.Summary.FinalText
	if len(body) > resultSummaryCap || ft == nil || !ft.Truncated || v.Bytes != len(body) {
		t.Fatalf("final_text view: %d bytes %+v", len(body), ft)
	}
	if !strings.HasPrefix(body, "{") || strings.Contains(body, `"tool_calls"`) || strings.Contains(body, `"diff_stat"`) || len(v.Messages) != 0 || !v.MessagesOmitted {
		t.Fatalf("final_text must carry only the final text and the identity: %s", body[:200])
	}
	if ft.DroppedBytes != 3*len(huge)-len(ft.Text)+strings.Count(ft.Text, "\n") {
		t.Fatalf("dropped = %d, want %d", ft.DroppedBytes, 3*len(huge)-len(ft.Text)+strings.Count(ft.Text, "\n"))
	}
	// a 5 MB single part is cut at the part bound and counted
	five := strings.Repeat("x", 5_000_000)
	v, _ = buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), []opencode.Message{msg("msg_final", "assistant", "msg_user", 1, textPartJSON(five))})
	if f := v.Summary.FinalText; f == nil || len(f.Text) != resultPartCap || f.DroppedBytes != 5_000_000-resultPartCap || !f.Truncated || v.Bytes > resultSummaryCap {
		t.Fatalf("5 MB text: %+v bytes %d", v.Summary.FinalText, v.Bytes)
	}
}

func fullPage(t *testing.T, x execution.Execution, msgs []opencode.Message, maxBytes int, cursor string) ResultView {
	t.Helper()
	v, err := buildResultView(ResultViewFull, maxBytes, cursor, x, msgs)
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	return v
}

func TestFullPagesAreBoundedAndResumeExactly(t *testing.T) {
	msgs := incident()
	for _, max := range []int{resultMaxBytes, 40_000} {
		var ids []string
		cursor, pages := "", 0
		for {
			v := fullPage(t, resExec(), msgs, max, cursor)
			if body := marshaled(t, v); len(body) > max || v.Bytes != len(body) || v.View != ResultViewFull || v.MessagesOmitted || !v.Untrusted || v.Summary != nil {
				t.Fatalf("max_bytes %d page %d: %d bytes, %+v", max, pages, len(body), v.View)
			}
			for _, m := range v.Messages {
				ids = append(ids, m.Info.ID)
			}
			if pages == 0 && max == resultMaxBytes && (len(v.Messages) < 3 || v.Bytes <= resultDefaultBytes) {
				t.Fatalf("max_bytes %d was not honoured: the first page holds %d messages in %d bytes", max, len(v.Messages), v.Bytes)
			}
			pages++
			if v.NextCursor == "" {
				break
			}
			cursor = v.NextCursor
			if pages > 100 {
				t.Fatal("the cursor does not advance")
			}
		}
		for i, m := range msgs {
			if ids[i] != m.Info.ID {
				t.Fatalf("max_bytes %d: message %d is %q, want %q (skipped or repeated)", max, i, ids[i], m.Info.ID)
			}
		}
		if len(ids) != len(msgs) || pages < 2 {
			t.Fatalf("max_bytes %d: %d messages in %d pages", max, len(ids), pages)
		}
	}
}

// A message is atomic: one that fits no page is replaced by a marker naming its size, and the cursor still advances past it.
func TestFullOversizedMessageIsAMarkerAndTheCursorAdvances(t *testing.T) {
	msgs := incident() // 19.5 KB messages against 16 KiB pages
	cursor, markers, total := "", 0, 0
	for i := 0; i < 200; i++ {
		v := fullPage(t, resExec(), msgs, resultDefaultBytes, cursor)
		if body := marshaled(t, v); len(body) > resultDefaultBytes {
			t.Fatalf("page of %d bytes over max_bytes", len(body))
		}
		for _, m := range v.Messages {
			total++
			if len(m.Parts) == 1 && strings.Contains(string(m.Parts[0]), `"omitted"`) {
				markers++
				if !strings.Contains(string(m.Parts[0]), "message_too_large") || m.Info.ID == "" {
					t.Fatalf("marker = %+v", m)
				}
			}
		}
		if cursor = v.NextCursor; cursor == "" {
			break
		}
	}
	if total != len(msgs) || markers != 77 {
		t.Fatalf("%d messages seen, %d markers", total, markers)
	}
}

func TestFullCursorResumesAtTheMessageOffsetAfterTheListGrew(t *testing.T) {
	var msgs []opencode.Message
	for i := 0; i < 40; i++ {
		msgs = append(msgs, msg(fmt.Sprintf("msg_%02d", i), "assistant", "msg_user", 1, textPartJSON(strings.Repeat("y", 1200))))
	}
	first := fullPage(t, resExec(), msgs, resultMinBytes, "")
	if first.NextCursor == "" || len(first.Messages) == 0 {
		t.Fatalf("page 1: %+v", first)
	}
	next := len(first.Messages)
	msgs = append(msgs, msg("msg_new", "assistant", "msg_user", 1, textPartJSON("late")))
	second := fullPage(t, resExec(), msgs, resultMinBytes, first.NextCursor)
	if len(second.Messages) == 0 || second.Messages[0].Info.ID != fmt.Sprintf("msg_%02d", next) {
		t.Fatalf("the second page must start at offset %d: %+v", next, second.Messages[0].Info.ID)
	}
}

func TestResultCursorIsBoundToExecutionProcessMaxBytesAndShape(t *testing.T) {
	msgs := incident()
	first := fullPage(t, resExec(), msgs, resultMaxBytes, "")
	if first.NextCursor == "" || len(first.NextCursor) > resultCursorMax {
		t.Fatalf("cursor %q", first.NextCursor)
	}
	other := resExec()
	other.ID = "exe_two"
	forged := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	for name, c := range map[string]struct {
		x      execution.Execution
		max    int
		cursor string
	}{
		"another execution":      {other, resultMaxBytes, first.NextCursor},
		"a changed max_bytes":    {resExec(), 32_768, first.NextCursor},
		"not base64":             {resExec(), resultMaxBytes, "!!!"},
		"too long":               {resExec(), resultMaxBytes, strings.Repeat("A", resultCursorMax+1)},
		"another process":        {resExec(), resultMaxBytes, forged("r1.0000000000000000." + execDigest("exe_one") + ".5." + fmt.Sprint(resultMaxBytes))},
		"an index only":          {resExec(), resultMaxBytes, forged("5")},
		"a negative offset":      {resExec(), resultMaxBytes, forged("r1." + resultGeneration() + "." + execDigest("exe_one") + ".-1." + fmt.Sprint(resultMaxBytes))},
		"beyond the stored list": {resExec(), resultMaxBytes, forged("r1." + resultGeneration() + "." + execDigest("exe_one") + ".500." + fmt.Sprint(resultMaxBytes))},
		"an unknown version":     {resExec(), resultMaxBytes, forged("r9." + resultGeneration() + "." + execDigest("exe_one") + ".1." + fmt.Sprint(resultMaxBytes))},
		"non-numeric offset":     {resExec(), resultMaxBytes, forged("r1." + resultGeneration() + "." + execDigest("exe_one") + ".x." + fmt.Sprint(resultMaxBytes))},
		"too many fields":        {resExec(), resultMaxBytes, forged("r1." + resultGeneration() + "." + execDigest("exe_one") + ".1.2.3")},
	} {
		_, err := buildResultView(ResultViewFull, c.max, c.cursor, c.x, msgs)
		if e := asExecError(err); e == nil || e.Code != "INVALID_INPUT" {
			t.Errorf("%s: %v, want INVALID_INPUT", name, err)
		}
	}
	// and the genuine cursor is accepted for the same execution and max_bytes
	if _, err := buildResultView(ResultViewFull, resultMaxBytes, first.NextCursor, resExec(), msgs); err != nil {
		t.Fatalf("genuine cursor refused: %v", err)
	}
}

func asExecError(err error) *execution.Error {
	if e, ok := err.(*execution.Error); ok {
		return e
	}
	return nil
}

func TestResultInputIsNormalizedAndRefused(t *testing.T) {
	if v, m, err := normalizeResultInput(args{}); err != nil || v != ResultViewSummary || m != resultDefaultBytes {
		t.Fatalf("defaults: %q %d %v", v, m, err)
	}
	for name, a := range map[string]args{
		"unknown view":          {View: "everything"},
		"max_bytes too small":   {MaxBytes: 100},
		"max_bytes too large":   {MaxBytes: resultMaxBytes + 1},
		"negative max_bytes":    {MaxBytes: -1},
		"cursor with summary":   {Cursor: "abc"},
		"cursor with the final": {View: ResultViewFinalText, Cursor: "abc"},
		"cursor too long":       {View: ResultViewFull, Cursor: strings.Repeat("A", resultCursorMax+1)},
	} {
		if _, _, err := normalizeResultInput(a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, _, err := normalizeResultInput(args{View: ResultViewFull, MaxBytes: resultMaxBytes, Cursor: "abc"}); err != nil {
		t.Fatalf("valid full input: %v", err)
	}
	if err := validateArgs("get_execution_result", args{ExecutionID: "exe_x", View: "everything"}); err == nil {
		t.Fatal("validateArgs let a bad view through")
	}
}

// ---- over a real MCP session ----

func startResultRun(t *testing.T, c *sdk.ClientSession) execution.Execution {
	t.Helper()
	return decode[execution.Execution](t, invoke(t, c, "send_prompt", map[string]any{"session_id": "opencode:ses_existing", "prompt": "do work", "idempotency_key": "result-key-0001"}, false))
}

func callResultRaw(t *testing.T, c *sdk.ClientSession, args any) (*sdk.CallToolResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return c.CallTool(ctx, &sdk.CallToolParams{Name: "get_execution_result", Arguments: args})
}

func TestResultDefaultsToTheSummaryOverMCPAndFullStillServesTheMessages(t *testing.T) {
	c, _, _, _ := integration(t, true)
	x := startResultRun(t, c)
	awaitExecution(t, c, x.ID, "completed")
	def := decode[ResultView](t, invoke(t, c, "get_execution_result", ExecutionInput{x.ID}, false))
	if def.View != ResultViewSummary || def.Summary == nil || len(def.Messages) != 0 || !def.MessagesOmitted || !def.Untrusted || def.Bytes == 0 {
		t.Fatalf("default view = %+v", def)
	}
	if def.Summary.FinalText == nil || def.Summary.FinalText.Text != "fixture response" || def.Summary.MessageCount != 2 {
		t.Fatalf("summary = %+v", def.Summary)
	}
	full := decode[ResultView](t, invoke(t, c, "get_execution_result", ResultInput{ExecutionID: x.ID, View: "full"}, false))
	if full.View != ResultViewFull || len(full.Messages) != 2 || full.MessagesOmitted || full.Summary != nil || full.NextCursor != "" {
		t.Fatalf("full view = %+v", full)
	}
	ft := decode[ResultView](t, invoke(t, c, "get_execution_result", ResultInput{ExecutionID: x.ID, View: "final_text"}, false))
	if ft.Summary == nil || ft.Summary.FinalText == nil || ft.Summary.FinalText.Text != "fixture response" || ft.Summary.ToolCalls != nil {
		t.Fatalf("final_text view = %+v", ft)
	}
	for name, args := range map[string]any{
		"a bad view":          ResultInput{ExecutionID: x.ID, View: "all"},
		"a cursor on summary": ResultInput{ExecutionID: x.ID, Cursor: "abc"},
		"a foreign cursor":    ResultInput{ExecutionID: x.ID, View: "full", Cursor: encodeResultCursor("exe_other", 1, resultDefaultBytes)},
		"a tiny max_bytes":    ResultInput{ExecutionID: x.ID, MaxBytes: 10},
	} {
		r, err := callResultRaw(t, c, args)
		if err == nil && (r == nil || !r.IsError) {
			t.Errorf("%s accepted over MCP", name)
		}
	}
}

func TestResultViewSchemaIsAdvertised(t *testing.T) {
	c, _, _, _ := integration(t, true)
	tools, err := c.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name != "get_execution_result" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		var in struct {
			Required   []string `json:"required"`
			Properties map[string]struct {
				Type    string   `json:"type"`
				Enum    []string `json:"enum"`
				Min     *float64 `json:"minimum"`
				Max     *float64 `json:"maximum"`
				Default any      `json:"default"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		v, m := in.Properties["view"], in.Properties["max_bytes"]
		if len(in.Required) != 1 || in.Required[0] != "execution_id" || len(v.Enum) != 3 || v.Default != "summary" ||
			m.Min == nil || *m.Min != resultMinBytes || m.Max == nil || *m.Max != resultMaxBytes || m.Default != float64(resultDefaultBytes) || in.Properties["cursor"].Type != "string" {
			t.Fatalf("input schema = %s", raw)
		}
		for _, want := range []string{"16 KiB", "untrusted", "view=full", "next_cursor"} {
			if !strings.Contains(tl.Description, want) {
				t.Errorf("description lacks %q", want)
			}
		}
		if instr := c.InitializeResult().Instructions; !strings.Contains(instr, "view=full") || !strings.Contains(instr, "summary") {
			t.Errorf("server instructions do not describe the result views: %q", instr)
		}
		return
	}
	t.Fatal("get_execution_result is not listed")
}

func TestFinalTextKeepsEachPartUnderThePartBound(t *testing.T) {
	parts := []string{textPartJSON(strings.Repeat("a", 50_000)), textPartJSON(strings.Repeat("b", 50_000)), textPartJSON(strings.Repeat("c", 50_000))}
	msgs := []opencode.Message{msg("msg_final", "assistant", "msg_user", 1, parts...)}
	v, _ := buildResultView(ResultViewFinalText, resultDefaultBytes, "", resExec(), msgs)
	text := v.Summary.FinalText.Text
	if strings.Count(text, "a") != resultPartCap || strings.Count(text, "b") == 0 {
		t.Fatalf("each text part is cut at 8 KiB so a later part still gets room: a=%d b=%d c=%d", strings.Count(text, "a"), strings.Count(text, "b"), strings.Count(text, "c"))
	}
	if want := 150_000 - (strings.Count(text, "a") + strings.Count(text, "b") + strings.Count(text, "c")); v.Summary.FinalText.DroppedBytes != want {
		t.Fatalf("dropped = %d, want %d", v.Summary.FinalText.DroppedBytes, want)
	}
}

func TestToolCallsAreCappedAtThirtyTwoWithAMoreCount(t *testing.T) {
	var parts []string
	for i := 0; i < 200; i++ {
		parts = append(parts, toolPartJSON(fmt.Sprintf("t%03d", i), "completed", 1))
	}
	msgs := []opencode.Message{msg("msg_user", "user", "", 0), msg("msg_a", "assistant", "msg_user", 1, parts...)}
	v, _ := buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), msgs)
	if len(v.Summary.ToolCalls) != resultMaxToolCalls || v.Summary.ToolCallMore != 200-resultMaxToolCalls || !v.Truncated {
		t.Fatalf("tool calls: %d listed, %d more, truncated %v", len(v.Summary.ToolCalls), v.Summary.ToolCallMore, v.Truncated)
	}
}

// the shrink loop always ends, even when something outside the summary is what is too big
func TestShrinkTerminatesWhenTheExecutionAloneIsOverTheLimit(t *testing.T) {
	x := resExec()
	x.Liveness = &execution.Liveness{StallReason: strings.Repeat("s", 20_000)}
	done := make(chan ResultView, 1)
	go func() { v, _ := buildResultView(ResultViewSummary, resultMinBytes, "", x, incident()); done <- v }()
	select {
	case v := <-done:
		if v.Summary == nil || v.Summary.MessageCount != 79 {
			t.Fatalf("minimal summary = %+v", v.Summary)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the shrink loop does not terminate")
	}
}

// OC-RUN (#3177 point 3): the work was in a repository inside the session's directory: the diff of the session shows 1 file, the tool calls made 24 edits in 9 files; the summary says so, counts only.
func TestTheSummarySaysWhatTheToolsEditedWhenTheSessionDiffShowsLess(t *testing.T) {
	user := msg("msg_user", "user", "", 0)
	user.Info.Summary = json.RawMessage(`{"diffs":[{"file":"x.go","additions":1,"deletions":0}]}`)
	var parts []string
	for i := 0; i < 24; i++ {
		parts = append(parts, fmt.Sprintf(`{"type":"tool","tool":"edit","state":{"status":"completed","input":{"filePath":"/work/repo/f%d.go"}}}`, i%9))
	}
	parts = append(parts, `{"type":"tool","tool":"edit","state":{"status":"error","input":{"filePath":"/work/repo/never.go"}}}`, `{"type":"tool","tool":"bash","state":{"status":"completed","input":{"command":"ls"}}}`)
	a := msg("msg_a", "assistant", "msg_user", 1, parts...)
	v, err := buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), []opencode.Message{user, a})
	if err != nil {
		t.Fatal(err)
	}
	s := v.Summary
	if s.ToolEdits == nil || s.ToolEdits.Edits != 24 || s.ToolEdits.Files != 9 || s.EditsNote != "edits by tools: 24 in 9 files; the repository of the session shows 1" {
		t.Fatalf("%+v %q", s.ToolEdits, s.EditsNote)
	}
	if strings.Contains(marshaled(t, v), "/work/repo") {
		t.Error("a path leaked into the summary")
	}
	// equal or more in the diff: no note
	user.Info.Summary = json.RawMessage(`{"diffs":[{"file":"a","additions":1},{"file":"b","additions":1},{"file":"c","additions":1},{"file":"d","additions":1},{"file":"e","additions":1},{"file":"f","additions":1},{"file":"g","additions":1},{"file":"h","additions":1},{"file":"i","additions":1}]}`)
	v, _ = buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), []opencode.Message{user, a})
	if v.Summary.EditsNote != "" || v.Summary.ToolEdits == nil {
		t.Errorf("a diff that shows the files needs no note: %+v %q", v.Summary.ToolEdits, v.Summary.EditsNote)
	}
	// no edit calls at all: nothing
	v, _ = buildResultView(ResultViewSummary, resultDefaultBytes, "", resExec(), []opencode.Message{user, msg("msg_b", "assistant", "msg_user", 1, textPartJSON("hi"))})
	if v.Summary.ToolEdits != nil || v.Summary.EditsNote != "" {
		t.Error("edits invented")
	}
}
