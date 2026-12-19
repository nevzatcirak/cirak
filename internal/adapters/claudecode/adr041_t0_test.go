package claudecode

import (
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
			mustAppend(t, s, t0Exec, Record{Kind: KindAssistantBlock, Block: &b})
		}
		for _, r := range e.ToolResults {
			mustAppend(t, s, t0Exec, Record{Kind: KindToolResult, ToolUseID: r.ToolUseID, Content: r.Content})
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

// OBSERVED: parent_tool_use_id (headless: "Messages from the main conversation carry `null` in that field."). The assistant blocks decode the same with
// null or with a tool id; the store keeps NO thread id today (T1 adds it), which is why a pre-field record is an "unknown thread" row in ADR-041.
func TestT0ParentToolUseIDIsNotKeptToday(t *testing.T) {
	main := `{"type":"assistant","parent_tool_use_id":null,"message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/r/a"}}]}}`
	sub := `{"type":"assistant","parent_tool_use_id":"toolu_9","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"/r/a"}}]}}`
	evs, recs := t0Play(t, main, sub)
	if len(evs[0].Blocks) != 1 || len(evs[1].Blocks) != 1 || evs[0].Blocks[0].Name != "Read" || evs[1].Blocks[0].Name != "Read" {
		t.Fatalf("blocks %+v %+v", evs[0].Blocks, evs[1].Blocks)
	}
	for _, typ := range []reflect.Type{reflect.TypeOf(Record{}), reflect.TypeOf(Event{}), reflect.TypeOf(Block{})} {
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if strings.Contains(strings.ToLower(f.Name+f.Tag.Get("json")), "parent") {
				t.Fatalf("%s.%s keeps a thread id: update ADR-041 T1 and this test together", typ.Name(), f.Name)
			}
		}
	}
	if len(recs) < 4 { // begin, two blocks, end
		t.Fatalf("records %d", len(recs))
	}
}

// OBSERVED: system/init (headless: "The `system/init` event reports session metadata including the model, tools, MCP servers, and loaded plugins.").
// The decoder carries tools, MCP servers and plugins (names for D81); the MODEL is documented but not carried today (ADR-041 T4 adds it).
func TestT0InitCarriesToolsMCPAndPluginsButNotTheModel(t *testing.T) {
	evs, _ := t0Play(t, `{"type":"system","subtype":"init","session_id":"`+testUUID+`","cwd":"/r","model":"claude-x","permissionMode":"dontAsk","apiKeySource":"none","claude_code_version":"2.1.325",`+
		`"tools":["Read","Bash"],"mcp_servers":[{"name":"a","status":"pending"}],"plugins":[{"name":"p1","path":"/p/p1"}],"plugin_errors":[],"mcp_server_errors":[]}`)
	i := evs[0].Init
	if i == nil || !i.ToolsKnown || len(i.Tools) != 2 || !i.MCPNamesKnown || len(i.MCPNames) != 1 || i.MCPNames[0] != "a" || !i.PluginNamesKnown || len(i.PluginNames) != 1 || i.PluginNames[0] != "p1" {
		t.Fatalf("init %+v", i)
	}
	typ := reflect.TypeOf(InitInfo{})
	for k := 0; k < typ.NumField(); k++ {
		if strings.EqualFold(typ.Field(k).Name, "Model") {
			t.Fatalf("InitInfo carries the model: update ADR-041 T4 and this test together")
		}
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
