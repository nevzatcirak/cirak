package claudecode

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// ADR-041 slice T0 (task #1312, D86): field evidence for the transcript view. The fake below replays ONLY shapes the official pages document (quoted
// in ADR-041 section 3); it is not a capture of a real CLI and reads no file. One test per OBSERVED field, through the path the history store
// takes (DecodeLine, then the Store). An UNVERIFIED field has no decoder: the last test pins that, so a later slice must change this file on purpose.

const t0Exec = "exec-t0"

// t0Play runs lines through the decoder the way the runner does and returns the stored records of the turn.
func t0Play(t *testing.T, lines ...string) ([]Event, []Record) {
	t.Helper()
	s, _ := newStore(t, nil)
	if err := s.BeginTurn(testUUID, t0Exec, TurnStart{Prompt: "p", Principal: "operator", KeyHashPrefix: "ab12cd34"}); err != nil {
		t.Fatal(err)
	}
	var evs []Event
	end := TurnEnd{State: "completed", Row: "1"}
	for _, l := range lines {
		e := DecodeLine([]byte(l))
		evs = append(evs, e)
		for _, b := range e.Blocks {
			b := b
			mustAppend(t, s, t0Exec, Record{Kind: KindAssistantBlock, Block: &b, Thread: e.Thread})
		}
		for _, r := range e.ToolResults {
			mustAppend(t, s, t0Exec, Record{Kind: KindToolResult, ToolUseID: r.ToolUseID, Content: r.Content, Thread: e.Thread})
		}
		if r := e.Result; r != nil {
			end.Subtype, end.TerminalReason, end.CostUSD, end.Denials = r.Subtype, r.TerminalReason, r.CostUSD, len(r.Denials)
			if r.NumTurns != nil {
				end.NumTurns = *r.NumTurns
			}
		}
	}
	if err := s.EndTurn(testUUID, t0Exec, end); err != nil {
		t.Fatal(err)
	}
	res, err := s.Read(testUUID)
	if err != nil || res.Corrupt {
		t.Fatalf("read: %v corrupt=%v", err, res.Corrupt)
	}
	return evs, res.Records
}

func t0Last(recs []Record) Record { return recs[len(recs)-1] }

// OBSERVED: result.total_cost_usd (https://code.claude.com/docs/en/headless: "the response payload includes `total_cost_usd`"). `cost_usd` is NOT a documented result field.
func TestT0ResultCostIsTotalCostUSD(t *testing.T) {
	_, recs := t0Play(t, `{"type":"result","subtype":"success","is_error":false,"total_cost_usd":0.12,"cost_usd":9}`)
	if got := t0Last(recs).CostUSD; got != 0.12 {
		t.Fatalf("stored cost %v, want the total_cost_usd 0.12 (cost_usd is not documented and is ignored)", got)
	}
}

// OBSERVED: result.is_error and subtype (headless: "`is_error` is `true`. The `subtype` field is still `"success"`.").
func TestT0IsErrorIsIndependentOfSubtype(t *testing.T) {
	evs, recs := t0Play(t, `{"type":"result","subtype":"success","is_error":true}`)
	r := evs[0].Result
	if r == nil || r.IsError == nil || !*r.IsError || r.Subtype != "success" {
		t.Fatalf("result %+v", r)
	}
	if got := t0Last(recs).Subtype; got != "success" {
		t.Fatalf("stored subtype %q", got)
	}
}

// OBSERVED: result.permission_denials is an array (headless: "the final result message lists them in `permission_denials`"). Only the COUNT reaches the
// record today; the entry shape (tool_name, tool_use_id, tool_input) is documented only in an SDK type summary, so the denied tool as a row is UNVERIFIED (T1).
func TestT0PermissionDenialsReachTheRecordAsACount(t *testing.T) {
	_, recs := t0Play(t, `{"type":"result","subtype":"success","permission_denials":[{"tool_name":"Bash","tool_use_id":"toolu_1","tool_input":{"command":"x"}},{"tool_name":"Write","tool_use_id":"toolu_2","tool_input":{}}]}`)
	if got := t0Last(recs).Denials; got != 2 {
		t.Fatalf("stored denials %d, want 2", got)
	}
	_, recs = t0Play(t, `{"type":"result","subtype":"success"}`)
	if got := t0Last(recs).Denials; got != 0 {
		t.Fatalf("no array, stored denials %d", got)
	}
}

// ADR-041 T1 (was "not kept today"): the thread id is kept, on purpose. OBSERVED: null is the main conversation, a string names the parent tool call; a message that
// does not state the key (or states something else) is "" (unknown thread), never the main thread.
func TestT0ParentToolUseIDIsKeptAsAThread(t *testing.T) {
	main := `{"type":"assistant","parent_tool_use_id":null,"message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/r/a"}}]}}`
	sub := `{"type":"assistant","parent_tool_use_id":"toolu_9","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"/r/a"}}]}}`
	none := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_3","name":"Read","input":{"file_path":"/r/a"}}]}}`
	odd := `{"type":"assistant","parent_tool_use_id":7,"message":{"content":[{"type":"tool_use","id":"toolu_4","name":"Read","input":{"file_path":"/r/a"}}]}}`
	hostile := `{"type":"assistant","parent_tool_use_id":"x y\u0000<b>","message":{"content":[{"type":"tool_use","id":"toolu_5","name":"Read","input":{}}]}}`
	evs, recs := t0Play(t, main, sub, none, odd, hostile)
	want := []string{ThreadMain, "sub:toolu_9", "", "", ""}
	for i, w := range want {
		if evs[i].Thread != w && i != 4 {
			t.Errorf("event %d thread %q want %q", i, evs[i].Thread, w)
		}
	}
	var got []string
	for _, r := range recs {
		if r.Kind == KindAssistantBlock {
			got = append(got, r.Thread)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stored threads %q want %q (a thread outside the closed shape must be dropped, not stored)", got, want)
	}
	// The read_session_history projection does not carry the thread.
	for _, r := range recs {
		if b, _ := json.Marshal(r.API()); strings.Contains(string(b), "thread") {
			t.Fatalf("the API projection leaks the thread: %s", b)
		}
	}
}

// OBSERVED: system/init (headless: "The `system/init` event reports session metadata including the model, tools, MCP servers, and loaded plugins.").
// The decoder carries tools, MCP servers and plugins (names for D81) and, since LIVE-1 (#3001), the MODEL (ADR-041 T4 said it would, with this test updated on purpose): bounded ASCII, only
// to say which model a run used (the console's live view); no check, no decision and no answer of a tool reads it.
func TestT0InitCarriesToolsMCPPluginsAndTheModel(t *testing.T) {
	evs, _ := t0Play(t, `{"type":"system","subtype":"init","session_id":"`+testUUID+`","cwd":"/r","model":"claude-x","permissionMode":"dontAsk","apiKeySource":"none","claude_code_version":"2.1.325",`+
		`"tools":["Read","Bash"],"mcp_servers":[{"name":"a","status":"pending"}],"plugins":[{"name":"p1","path":"/p/p1"}],"plugin_errors":[],"mcp_server_errors":[]}`)
	i := evs[0].Init
	if i == nil || !i.ToolsKnown || len(i.Tools) != 2 || !i.MCPNamesKnown || len(i.MCPNames) != 1 || i.MCPNames[0] != "a" || !i.PluginNamesKnown || len(i.PluginNames) != 1 || i.PluginNames[0] != "p1" {
		t.Fatalf("init %+v", i)
	}
	if i.Model != "claude-x" {
		t.Errorf("the model is %q", i.Model)
	}
}

// UNVERIFIED fields get no decoder: result.usage (an SDK type; the pages do not say the CLI's stream-json is identical), the tool_result structure of Bash
// and Edit (NOT FOUND), duration_ms (an SDK type only). A line that carries them decodes exactly like one without, so no number can be guessed from them.
func TestT0UnverifiedFieldsHaveNoDecoder(t *testing.T) {
	with := `{"type":"result","subtype":"success","total_cost_usd":0.5,"usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":3,"cache_creation_input_tokens":4},"duration_ms":1234}`
	without := `{"type":"result","subtype":"success","total_cost_usd":0.5}`
	if a, b := DecodeLine([]byte(with)), DecodeLine([]byte(without)); !reflect.DeepEqual(a, b) {
		t.Fatalf("an UNVERIFIED field changed the decoding:\n%+v\n%+v", a.Result, b.Result)
	}
	for _, typ := range []reflect.Type{reflect.TypeOf(ResultInfo{}), reflect.TypeOf(Record{}), reflect.TypeOf(TurnEnd{})} {
		for i := 0; i < typ.NumField(); i++ {
			n := strings.ToLower(typ.Field(i).Name + typ.Field(i).Tag.Get("json"))
			for _, banned := range []string{"usage", "token", "durationms", "duration_ms", "exitcode", "exit_code", "stdout", "structuredpatch"} {
				if strings.Contains(n, banned) {
					t.Fatalf("%s.%s carries an UNVERIFIED field (%s): T0 must observe it first", typ.Name(), typ.Field(i).Name, banned)
				}
			}
		}
	}
	tr := DecodeLine([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"out","is_error":true,"exit_code":2,"stdout":"x","structuredPatch":[1]}]}}`))
	if len(tr.ToolResults) != 1 || tr.ToolResults[0].Content != "out" || tr.ToolResults[0].ToolUseID != "t1" {
		t.Fatalf("tool results %+v", tr.ToolResults)
	}
}
