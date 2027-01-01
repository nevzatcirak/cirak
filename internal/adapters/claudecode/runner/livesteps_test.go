package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// LIVE-1 (#3001, D245): while Cirak follows a run in a workspace it notes each record as a step of the agent: the kind and a file's base name, never a command, an address, a prompt or an output.

func assistantLine(uuid, thread, content string) string {
	return fmt.Sprintf(`{"type":"assistant","session_id":%q,"parent_tool_use_id":%s,"message":{"role":"assistant","content":[%s]}}`, uuid, thread, content)
}

func TestTheStepsOfARunInAWorkspaceAreNotedAndNothingMoreThanTheirKind(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	board := steps.NewBoard()
	h.ex.cfg.Steps = board
	dir, _ := w.wsSession(t, "sub", rootUUID)
	key := steps.AgentKey(wsID, "sub")
	x, _, err := h.send(rootUUID, "PROMPT-SECRET please fix", "key-steps-000001")
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := board.Snapshot(key); !ok || !s.Running || len(s.Steps) != 1 || s.Steps[0].Kind != steps.Message {
		t.Fatalf("at the start: %v %+v", ok, s)
	}
	c := h.sp.child(t, dir)
	c.emit(strings.Replace(initFor(rootUUID, "/work/sub"), `"claude_code_version"`, `"model":"claude-sonnet-4-5-20250929","claude_code_version"`, 1))
	c.emit(assistantLine(rootUUID, "null", `{"type":"text","text":"REPLY-SECRET"}`))
	c.emit(assistantLine(rootUUID, "null", `{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test ./... -token=CMD-SECRET"}}`))
	c.emit(`{"type":"user","session_id":"` + rootUUID + `","parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","is_error":true,"content":"OUTPUT-SECRET"}]}}`)
	c.emit(assistantLine(rootUUID, `"toolu_9"`, `{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"/work/sub/DIR-SECRET/main.go"}}`))
	c.emit(assistantLine(rootUUID, "null", `{"type":"tool_use","id":"toolu_3","name":"WebFetch","input":{"url":"https://example.test/?k=URL-SECRET"}}`))
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view %+v", y)
	}
	s, _ := board.Snapshot(key)
	var got []string
	for i := len(s.Steps) - 1; i >= 0; i-- {
		st := s.Steps[i]
		got = append(got, fmt.Sprintf("%s/%s/%s/%v", st.Kind, st.Name, st.Thread, st.Failed))
	}
	if want := "message//main/false think//main/false test//main/true read/main.go/helper/false net//main/false"; strings.Join(got, " ") != want {
		t.Errorf("\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	if s.Running || s.End == nil || s.End.Kind != "finished" || s.Model != "Sonnet 4.5" {
		t.Errorf("running %v end %+v model %q", s.Running, s.End, s.Model)
	}
	if s.Counts[steps.Test] != 1 || s.Counts[steps.Read] != 1 || s.Counts[steps.Net] != 1 {
		t.Errorf("counts %v", s.Counts)
	}
	for _, secret := range []string{"PROMPT-SECRET", "REPLY-SECRET", "CMD-SECRET", "OUTPUT-SECRET", "DIR-SECRET", "URL-SECRET"} {
		if strings.Contains(fmt.Sprintf("%+v", s), secret) {
			t.Errorf("%s is on the Board", secret)
		}
	}
	// the record of the Bridge now says how the run ended and with which model, for after a restart
	tl, err := TailSteps(h.ex.cfg.History, rootUUID, 1<<20)
	if err != nil || tl.End == nil || tl.End.Kind != "finished" || tl.Model != "Sonnet 4.5" || len(tl.Steps) != 5 {
		t.Errorf("tail %+v %v", tl, err)
	}
}

func TestARunLimitIsTheAgentsLastEndAndAHostRunIsNotOnTheBoard(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	board := steps.NewBoard()
	h.ex.cfg.Steps = board
	dir, _ := w.wsSession(t, "", rootUUID)
	x, _, err := h.send(rootUUID, "go", "key-steps-000002")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	c.emit(initFor(rootUUID, "/work"))
	c.emit(`{"type":"result","subtype":"error_max_turns","is_error":true,"num_turns":300,"session_id":"` + rootUUID + `","terminal_reason":"max_turns","total_cost_usd":0.01,"permission_denials":[]}`)
	c.finish(Exit{Code: 1})
	if y := h.wait(x.ID); y.State != "failed" {
		t.Fatalf("final view %+v", y)
	}
	s, ok := board.Snapshot(steps.AgentKey(wsID, "main")) // a workspace of one agent made before agents: /work is main
	if !ok || s.End == nil || s.End.Kind != "limit" || s.End.Limit != "turns" {
		t.Errorf("%v %+v", ok, s.End)
	}
	if board.Len() != 1 {
		t.Errorf("%d agents on the board", board.Len())
	}
	// the record of the Bridge says how it ended too, for after a restart
	if tl, err := TailSteps(h.ex.cfg.History, rootUUID, 1<<20); err != nil || tl.End == nil || tl.End.Kind != "limit" || tl.End.Limit != "turns" {
		t.Errorf("tail %+v %v", tl.End, err)
	}
}

func TestTailStepsReadsTheLastRunFromTheRecordAfterARestart(t *testing.T) {
	s := newTailStore(t)
	if err := s.BeginTurn(rootUUID, "exec-1", claudecode.TurnStart{Prompt: "SECRET PROMPT TEXT"}); err != nil {
		t.Fatal(err)
	}
	mustAppendTail(t, s, "exec-1", claudecode.Record{Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "text", Text: "SECRET REPLY"}})
	mustAppendTail(t, s, "exec-1", claudecode.Record{Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", ID: "toolu_1", Name: "Bash", Input: `{"command":"go test ./... --token=SECRET-TOKEN"}`}})
	mustAppendTail(t, s, "exec-1", claudecode.Record{Kind: claudecode.KindToolResult, ToolUseID: "toolu_1", Content: "SECRET OUTPUT", Outcome: "error"})
	mustAppendTail(t, s, "exec-1", claudecode.Record{Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", ID: "toolu_2", Name: "Write", Input: `{"file_path":"/SECRET-DIR/out.md"}`}})
	if err := s.EndTurn(rootUUID, "exec-1", claudecode.TurnEnd{State: "failed", Row: "3", ExitClass: "zero", Model: "claude-sonnet-4-5-20250929", StopReason: "limit_time"}); err != nil {
		t.Fatal(err)
	}
	tl, err := TailSteps(s, rootUUID, steps.TailBytes)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, st := range tl.Steps {
		got = append(got, string(st.Kind)+":"+st.Name)
		if st.Failed {
			got[len(got)-1] += "!"
		}
	}
	if strings.Join(got, " ") != "message: think: test:! write:out.md" {
		t.Errorf("steps %v", got)
	}
	if tl.End == nil || tl.End.Kind != "limit" || tl.End.Limit != "time" || tl.Model != "Sonnet 4.5" {
		t.Errorf("end %+v model %q", tl.End, tl.Model)
	}
}

func newTailStore(t *testing.T) *claudecode.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hist")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := claudecode.OpenStore(dir, claudecode.DefaultStoreConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustAppendTail(t *testing.T, s *claudecode.Store, exec string, r claudecode.Record) {
	t.Helper()
	if err := s.Append(rootUUID, exec, r); err != nil {
		t.Fatal(err)
	}
}

// LIVE-NITS (#3100 item 6), D252 (#3111): the tests station stays red while a later test runs; that test's result takes the red away unless it says is_error true: false and absent
// (the field is optional) both count as ended well. An older test's or a command's good end does not.
func TestTheRedOfTheTestsGoesOnlyWhenALaterTestEndsWell(t *testing.T) {
	h, _, w := wsHarness(t, nil)
	board := steps.NewBoard()
	h.ex.cfg.Steps = board
	dir, _ := w.wsSession(t, "sub", rootUUID)
	key := steps.AgentKey(wsID, "sub")
	x, _, err := h.send(rootUUID, "fix the tests", "key-steps-000003")
	if err != nil {
		t.Fatal(err)
	}
	c := h.sp.child(t, dir)
	red := func() bool { s, _ := board.Snapshot(key); return s.TestsFailed }
	result := func(id, isErr string) string {
		return `{"type":"user","session_id":"` + rootUUID + `","parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `"` + isErr + `,"content":"x"}]}}`
	}
	use := func(id, name, cmd string) string {
		return assistantLine(rootUUID, "null", `{"type":"tool_use","id":"`+id+`","name":"`+name+`","input":{"command":"`+cmd+`"}}`)
	}
	tests := 0
	step := func(what string, lines []string, want bool) {
		t.Helper()
		for _, l := range lines {
			c.emit(l)
		}
		for _, l := range lines {
			if strings.Contains(l, `"go test ./..."`) {
				tests++
			}
		}
		n := tests
		eventually(t, what, func() bool { s, _ := board.Snapshot(key); return s.Counts[steps.Test] == n && s.TestsFailed == want })
	}
	c.emit(initFor(rootUUID, "/work/sub"))
	step("is_error true: red", []string{use("toolu_1", "Bash", "go test ./..."), result("toolu_1", `,"is_error":true`)}, true)
	step("a later test that runs has not ended: still red", []string{use("toolu_2", "Bash", "go test ./...")}, true)
	step("a command that ends well is not a test", []string{use("toolu_c", "Bash", "ls"), result("toolu_c", ``)}, true)
	step("the test's result has no is_error: it ended well, the red goes", []string{result("toolu_2", ``)}, false)
	step("is_error true again: red", []string{use("toolu_3", "Bash", "go test ./..."), result("toolu_3", `,"is_error":true`)}, true)
	step("an older test's good end is not the newest's", []string{use("toolu_4", "Bash", "go test ./..."), use("toolu_5", "Bash", "go test ./..."), result("toolu_4", `,"is_error":false`)}, true)
	step("is_error false on the newest: the red goes", []string{result("toolu_5", `,"is_error":false`)}, false)
	c.emit(`{"type":"result","subtype":"success","is_error":false,"num_turns":1,"session_id":"` + rootUUID + `","terminal_reason":"completed","total_cost_usd":0.01,"permission_denials":[],"result":"ok"}`)
	c.finish(Exit{Code: 0})
	if y := h.wait(x.ID); y.State != "completed" {
		t.Fatalf("final view %+v", y)
	}
	if red() {
		t.Error("the newest test ended well: not red")
	}
	// the record says the same after a restart: its newest test's result had is_error false
	if tl, err := TailSteps(h.ex.cfg.History, rootUUID, 1<<20); err != nil {
		t.Fatal(err)
	} else {
		b := steps.NewBoard()
		b.Seed(key, tl)
		if s, _ := b.Snapshot(key); s.TestsFailed {
			t.Error("seeded from the record: not red")
		}
	}
}
