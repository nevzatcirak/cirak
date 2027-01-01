package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-021 wiring (default off): routing of the claudecode: IDs to the adapter when enabled, and
// the proof that OpenCode behaviour and the tool set are unchanged either way.

const (
	claudeUUID   = "4e59c1bd-4333-4a71-875d-cba9301bd4a9"
	claudeGlobal = "claudecode:" + claudeUUID
	claudeOther  = "claudecode:00000000-0000-4000-8000-000000000009"
)

// fakeClaude is an in-memory ClaudeHarness.
type fakeClaude struct {
	mu              sync.Mutex
	sess            []claudecode.Session
	state           string
	sends           []string
	froms           []string // where each send's model came from (MODEL-PER-AGENT-2)
	execs           map[string]execution.Execution
	keys            map[string]string
	interrupted     []string
	history         claudecode.ReadResult
	historyErr      error        // what History returns besides the records (a damaged history: claudecode.ErrHistoryCorrupt)
	reads           atomic.Int32 // calls of History
	finds           int          // calls of FindExecution
	findMore        bool
	findDamaged     bool
	spawned         int
	sendCalls       int // every call of Send, refused or not (MSG-1)
	models          []string
	allowedModels   []string
	anyModel        bool // the fake accepts any model, so the MCP layer's own refusal is what a test sees (MODEL-PER-AGENT)
	configuredModel string
	sendCtxAdmitted *claudecode.Admitted // the chain the Send call's context carried (root admission)
	lastJob         claudecode.JobLimits // the job limits the last Send call's context carried (RUN-LIMITS)
	sendOK          func(string) bool    // a session the explicit list does not hold but the adapter admits (root admission)
}

func newFakeClaude() *fakeClaude {
	return &fakeClaude{sess: []claudecode.Session{{ID: claudeGlobal, Root: "/srv/proj", Label: "demo"}}, state: "idle", execs: map[string]execution.Execution{}, keys: map[string]string{},
		configuredModel: "claude-sonnet-5-5"}
}

func (f *fakeClaude) Sessions() []claudecode.Session { return f.sess }
func (f *fakeClaude) Session(id string) (claudecode.Session, bool) {
	for _, s := range f.sess {
		if s.ID == id {
			return s, true
		}
	}
	return claudecode.Session{}, false
}
func (f *fakeClaude) State(string) string { f.mu.Lock(); defer f.mu.Unlock(); return f.state }
func (f *fakeClaude) Version() string     { return "2.1.322" }
func (f *fakeClaude) Model() string       { return "claude-sonnet-5-5" }
func (f *fakeClaude) Send(ctx context.Context, session, prompt, key, principal, model string) (execution.Execution, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendCalls++
	f.sendCtxAdmitted = claudecode.AdmittedFrom(ctx)
	f.lastJob = claudecode.JobLimitsFrom(ctx)
	f.froms = append(f.froms, claudecode.ModelFromOf(ctx))
	if _, ok := f.Session(session); !ok && !(f.sendOK != nil && f.sendOK(session)) {
		return execution.Execution{}, false, execution.Fail("NOT_FOUND", "session is not in the Claude allowlist")
	}
	// Mirror the executor's rule, so the MCP tests cannot hide a layer mismatch (R754 P1-1):
	// no list means only the configured single model; a list means exactly its entries.
	if model == "" {
		model = f.configuredModel
	}
	if f.anyModel {
	} else if len(f.allowedModels) > 0 {
		if !containsString(f.allowedModels, model) {
			return execution.Execution{}, false, execution.Fail("MODEL_NOT_ALLOWED", "model is not in harness.claude.models")
		}
	} else if model != f.configuredModel && !claudecode.IsModelAlias(model) { // MODEL-PER-AGENT: without a list, Claude Code's own aliases may be named too
		return execution.Execution{}, false, execution.Fail("MODEL_NOT_ALLOWED", "model is not the configured single Claude model")
	}
	if id, ok := f.keys[key]; ok {
		return f.execs[id], true, nil
	}
	if f.state == "running" {
		return execution.Execution{}, false, execution.Fail("SESSION_BUSY", "session has an active or uncertain execution")
	}
	f.spawned++
	id := fmt.Sprintf("%032x", f.spawned)
	x := execution.Execution{ID: id, SessionID: session, MessageID: "msg_" + id[:16], Model: model, State: "running", Started: time.Unix(1700000000, 0).UTC(), Updated: time.Unix(1700000000, 0).UTC(), ChildUnconfirmed: false}
	f.execs[id], f.keys[key], f.state = x, id, "running"
	f.sends = append(f.sends, principal+"|"+prompt)
	f.models = append(f.models, model)
	return x, false, nil
}

// ActiveExecution is the execution that holds the session's guard: the running one (MSG-1).
func (f *fakeClaude) ActiveExecution(session string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, x := range f.execs {
		if x.SessionID == session && x.State == "running" {
			return id
		}
	}
	return ""
}

// endExec ends an execution with a state and frees the session (MSG-1).
func (f *fakeClaude) endExec(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.execs[id]
	x.State = state
	f.execs[id] = x
	f.state = "idle"
}

func (f *fakeClaude) Owns(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.execs[id]
	return ok
}
func (f *fakeClaude) Get(id string) (execution.Execution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.execs[id]
	if !ok {
		return execution.Execution{}, execution.Fail("NOT_FOUND", "unknown execution")
	}
	return x, nil
}
func (f *fakeClaude) Interrupt(id string) (execution.Execution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.interrupted = append(f.interrupted, id)
	return f.execs[id], nil
}
func (f *fakeClaude) History(string) (claudecode.ReadResult, error) {
	f.reads.Add(1)
	return f.history, f.historyErr
}

// FindExecution is the fake's index: the first of the sessions whose history (the one fake history) holds the id; finds counts the questions.
func (f *fakeClaude) FindExecution(exec string, sessions []string) claudecode.FoundExecution {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finds++
	out := claudecode.FoundExecution{More: f.findMore, Damaged: f.findDamaged}
	for _, r := range f.history.Records {
		if r.ExecutionID == exec && len(sessions) > 0 {
			out.Session, out.Found = sessions[0], true
			break
		}
	}
	return out
}

func enableClaude(t *testing.T, bridge *Server) *fakeClaude {
	t.Helper()
	f := newFakeClaude()
	bridge.Policy.Sessions[claudeGlobal] = true
	bridge.Claude = f
	return f
}

func structured(t *testing.T, r *sdk.CallToolResult) map[string]any {
	t.Helper()
	b, _ := json.Marshal(r.StructuredContent)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return m
}

// Disabled (the default): the 11-tool set and every OpenCode answer carry none of the Claude
// fields, and every claudecode: ID is refused "not enabled".
func TestClaudeDisabledChangesNothing(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	if bridge.Claude != nil {
		t.Fatal("the adapter is on by default")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tools, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 12 {
		t.Fatalf("%d tools, want the deployed 11 plus wait_execution", len(tools.Tools))
	}
	for _, tool := range []string{"get_session", "read_session_history", "get_harness_capabilities"} {
		if txt := toolText(invoke(t, client, tool, map[string]any{"session_id": claudeGlobal}, true)); !strings.Contains(txt, "not enabled") {
			t.Errorf("%s: %q", tool, txt)
		}
	}
	if txt := toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "p", "idempotency_key": "claude-key-0001"}, true)); !strings.Contains(txt, "not enabled") {
		t.Errorf("send_prompt: %q", txt)
	}
	// OpenCode answers carry no Claude-only key.
	banned := []string{"child_unconfirmed", "permission_denials", "cost_usd_reported", `"exit"`, "claudecode", "bridge_record", "history_complete", "first_recorded_at", "history_truncated"}
	sess := toolText(invoke(t, client, "get_session", map[string]any{"session_id": "opencode:ses_existing"}, false))
	hist := toolText(invoke(t, client, "read_session_history", map[string]any{"session_id": "opencode:ses_existing"}, false))
	caps := toolText(invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": "opencode:ses_existing"}, false))
	send := invoke(t, client, "send_prompt", map[string]any{"session_id": "opencode:ses_existing", "prompt": "p", "idempotency_key": "oc-key-0000001"}, false)
	id := structured(t, send)["execution_id"].(string)
	status := toolText(invoke(t, client, "get_execution_status", map[string]any{"execution_id": id}, false))
	for name, body := range map[string]string{"get_session": sess, "history": hist, "capabilities": caps, "send_prompt": toolText(send), "status": status} {
		for _, b := range banned {
			if strings.Contains(body, b) {
				t.Errorf("%s carries %q while the adapter is off: %s", name, b, body)
			}
		}
	}
}

func TestClaudeEnabledRoutesTheSessionTools(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	// The merge step on its own (the real list_sessions / find_sessions handlers run end to end
	// in claude_discovery_test.go, with an OpenCode session and a Claude one in the ACL).
	merged := bridge.mergeClaude(context.Background(), []Session{{SessionID: "opencode:ses_b", Harness: "opencode"}, {SessionID: "opencode:ses_a", Harness: "opencode"}})
	var ids []string
	for _, s := range merged {
		ids = append(ids, s.SessionID)
	}
	if len(ids) != 3 || ids[0] != claudeGlobal || !sortedStrings(ids) || merged[0].Harness != "claudecode" || merged[0].Directory != "/srv/proj" || merged[0].Title != "demo" {
		t.Fatalf("merged = %v", merged)
	}
	delete(bridge.Policy.Sessions, claudeGlobal)
	if v := bridge.claudeViews(context.Background()); len(v) != 0 {
		t.Fatalf("a session outside the ACL is listed: %v", v)
	}
	bridge.Policy.Sessions[claudeGlobal] = true
	g := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false))
	if g["harness"] != "claudecode" || g["native_id"] != claudeUUID || g["directory"] != "/srv/proj" || g["title"] != "demo" || g["state"] != "idle" {
		t.Fatalf("get_session = %v", g)
	}
	// an ID outside the allowlist: NOT_FOUND, no send
	if txt := toolText(invoke(t, client, "get_session", map[string]any{"session_id": claudeOther}, true)); !strings.Contains(txt, "NOT_FOUND") {
		t.Errorf("unlisted get_session: %q", txt)
	}
	if txt := toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": claudeOther, "prompt": "p", "idempotency_key": "claude-key-0002"}, true)); !strings.Contains(txt, "NOT_FOUND") || f.spawned != 0 {
		t.Errorf("unlisted send_prompt: %q (spawned %d)", txt, f.spawned)
	}
	// an ID in the allowlist but not in the ACL: FORBIDDEN
	delete(bridge.Policy.Sessions, claudeGlobal)
	if txt := toolText(invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, true)); !strings.Contains(txt, "FORBIDDEN") {
		t.Errorf("get_session outside the ACL: %q", txt)
	}
	bridge.Policy.Sessions[claudeGlobal] = true
	// capabilities
	c := structured(t, invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": claudeGlobal}, false))
	blk, _ := c["claudecode"].(map[string]any)
	if blk == nil || blk["harness"] != "claudecode" || blk["version"] != "2.1.322" || blk["resume_exact_id"] != true || blk["native_lock"] != false || blk["history_source"] != "bridge_record" ||
		blk["permission_relay"] != false || blk["interrupt"] != "sigint_then_sigterm" || blk["active_terminal_control"] != false || blk["session_creation"] != false || blk["read_only_tools"] != true ||
		!strings.Contains(fmt.Sprint(blk["session_creation_reason"]), "create_session") {
		t.Fatalf("capabilities = %v", c)
	}
}

func sortedStrings(s []string) bool {
	for i := 1; i < len(s); i++ {
		if s[i-1] > s[i] {
			return false
		}
	}
	return true
}

func TestClaudeEnabledSendStatusResultInterrupt(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	r := invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "list the files", "idempotency_key": "claude-key-0003"}, false)
	x := structured(t, r)
	id := x["execution_id"].(string)
	if x["session_id"] != claudeGlobal || x["state"] != "running" || len(f.sends) != 1 || f.sends[0] != "local|list the files" {
		t.Fatalf("send_prompt = %v sends %v", x, f.sends)
	}
	// a second send while busy: SESSION_BUSY, still one child
	if txt := toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "again", "idempotency_key": "claude-key-0004"}, true)); !strings.Contains(txt, "SESSION_BUSY") || f.spawned != 1 {
		t.Errorf("second send: %q (spawned %d)", txt, f.spawned)
	}
	// the same key replays
	if y := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "list the files", "idempotency_key": "claude-key-0003"}, false)); y["execution_id"] != id {
		t.Errorf("replay = %v", y)
	}
	if s := structured(t, invoke(t, client, "get_execution_status", map[string]any{"execution_id": id}, false)); s["execution_id"] != id {
		t.Errorf("status = %v", s)
	}
	// interrupt_execution reaches the adapter and is audited
	if i := structured(t, invoke(t, client, "interrupt_execution", map[string]any{"execution_id": id}, false)); i["execution_id"] != id || len(f.interrupted) != 1 || f.interrupted[0] != id {
		t.Errorf("interrupt = %v (%v)", i, f.interrupted)
	}
	// get_execution_result: the execution plus the messages recorded for it
	f.history = claudecode.ReadResult{Records: []claudecode.Record{
		{Seq: 1, ExecutionID: id, Kind: claudecode.KindTurnStart, Prompt: "list the files", At: time.Unix(1700000001, 0)},
		{Seq: 2, ExecutionID: "ffffffffffffffffffffffffffffffff", Kind: claudecode.KindTurnStart, Prompt: "other", At: time.Unix(1700000002, 0)},
	}}
	res := structured(t, invoke(t, client, "get_execution_result", map[string]any{"execution_id": id, "view": "full"}, false))
	msgs, _ := res["messages"].([]any)
	if len(msgs) != 1 || res["execution"].(map[string]any)["execution_id"] != id {
		t.Fatalf("result = %v", res)
	}
	// one audit line per mutating call, with the harness and the Claude session ID
	lines := auditLines(t, buf)
	var mut []map[string]any
	for _, l := range lines {
		if l["event"] == "prompt_submission" || l["event"] == "interrupt" {
			mut = append(mut, l)
		}
	}
	// calls: send ok, send busy, send replay, interrupt = 4 mutating calls
	if len(mut) != 4 {
		t.Fatalf("%d audit lines for 4 mutating calls: %v", len(mut), mut)
	}
	for _, l := range mut {
		if l["harness"] != "claudecode" || l["session_id"] != claudeGlobal || l["principal"] != "local" {
			t.Errorf("audit line %v", l)
		}
	}
	if mut[0]["outcome"] != "new" || mut[1]["outcome"] != "rejected" || mut[1]["error_code"] != "SESSION_BUSY" || mut[2]["outcome"] != "replay" || mut[3]["event"] != "interrupt" {
		t.Errorf("audit outcomes %v", mut)
	}
	if strings.Contains(buf.String(), "list the files") || strings.Contains(buf.String(), "claude-key-0003") {
		t.Error("the prompt or the raw key reached the audit log")
	}
}

func TestClaudeHistoryIsTheBridgeRecord(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	f.history = claudecode.ReadResult{Partial: true, Records: []claudecode.Record{
		{Seq: 1, ExecutionID: "a", Kind: claudecode.KindTurnStart, Prompt: "hello", At: time.Unix(1700000001, 0)},
		{Seq: 2, ExecutionID: "a", Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "text", Text: "hi"}, At: time.Unix(1700000002, 0)},
		{Seq: 3, ExecutionID: "a", Kind: claudecode.KindTurnEnd, State: "completed", At: time.Unix(1700000003, 0)},
	}}
	h := structured(t, invoke(t, client, "read_session_history", map[string]any{"session_id": claudeGlobal}, false))
	msgs, _ := h["messages"].([]any)
	if h["source"] != "bridge_record" || len(msgs) != 3 || h["history_complete"] != false || h["history_truncated"] != true || h["first_recorded_at"] == nil {
		t.Fatalf("history = %v", h)
	}
	roles := []string{}
	for _, m := range msgs {
		roles = append(roles, m.(map[string]any)["info"].(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "user,assistant,system" {
		t.Errorf("roles %v", roles)
	}
	// limit takes the newest; a cursor is not supported
	l := structured(t, invoke(t, client, "read_session_history", map[string]any{"session_id": claudeGlobal, "limit": 1}, false))
	if len(l["messages"].([]any)) != 1 {
		t.Errorf("limit: %v", l)
	}
	if txt := toolText(invoke(t, client, "read_session_history", map[string]any{"session_id": claudeGlobal, "before": "abc"}, true)); !strings.Contains(txt, "INVALID_INPUT") {
		t.Errorf("cursor: %q", txt)
	}
}

// With the adapter on, OpenCode sessions behave as before and Claude executions never shadow them.
func TestClaudeEnabledLeavesOpenCodeAlone(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	g := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": "opencode:ses_existing"}, false))
	if g["harness"] != "opencode" {
		t.Fatalf("get_session = %v", g)
	}
	x := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": "opencode:ses_existing", "prompt": "p", "idempotency_key": "oc-key-0000002"}, false))
	id := x["execution_id"].(string)
	if s := structured(t, invoke(t, client, "get_execution_status", map[string]any{"execution_id": id}, false)); s["session_id"] != "opencode:ses_existing" {
		t.Fatalf("status = %v", s)
	}
	for _, b := range []string{"child_unconfirmed", "permission_denials", "claudecode"} {
		if _, ok := x[b]; ok {
			t.Errorf("an OpenCode execution carries %q", b)
		}
	}
}

// #266/#267 P3-1: the Claude execution tools authorize the execution's session like the session
// tools do: a session that left the ACL or the allowlist after the execution started is refused,
// and an interrupt is not delivered.
func TestClaudeExecutionToolsRecheckTheSession(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	x := structured(t, invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "p", "idempotency_key": "claude-key-0010"}, false))
	id := x["execution_id"].(string)
	for _, tc := range []struct {
		name, code string
		mod        func()
		undo       func()
	}{
		{"left the ACL", "FORBIDDEN", func() { delete(bridge.Policy.Sessions, claudeGlobal) }, func() { bridge.Policy.Sessions[claudeGlobal] = true }},
		{"left the allowlist", "NOT_FOUND", func() { f.mu.Lock(); f.sess = nil; f.mu.Unlock() }, func() { f.mu.Lock(); f.sess = newFakeClaude().sess; f.mu.Unlock() }},
	} {
		tc.mod()
		for _, tool := range []string{"get_execution_status", "get_execution_result", "interrupt_execution"} {
			if txt := toolText(invoke(t, client, tool, map[string]any{"execution_id": id}, true)); !strings.Contains(txt, tc.code) {
				t.Errorf("%s (%s): %q", tool, tc.name, txt)
			}
		}
		if len(f.interrupted) != 0 {
			t.Fatalf("%s: an interrupt reached the adapter: %v", tc.name, f.interrupted)
		}
		tc.undo()
	}
	// authorized again: all three work
	for _, tool := range []string{"get_execution_status", "get_execution_result", "interrupt_execution"} {
		invoke(t, client, tool, map[string]any{"execution_id": id}, false)
	}
	if len(f.interrupted) != 1 {
		t.Fatalf("interrupted %v", f.interrupted)
	}
}

// ADR-030 S3: the Claude path never accepts an agent, and a per-prompt model needs the
// harness.claude.models allowlist; with none configured the explicit value is refused.
// Both refusals happen before any spawn.
func TestClaudePerPromptAgentAndModelGate(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	base := map[string]any{"session_id": claudeGlobal, "prompt": "p"}
	set := func(k, v string) map[string]any {
		m := map[string]any{}
		for key, val := range base {
			m[key] = val
		}
		m[k] = v
		return m
	}
	m := set("agent", "build")
	m["idempotency_key"] = "claude-key-agent-01"
	if txt := toolText(invoke(t, client, "send_prompt", m, true)); !strings.Contains(txt, "AGENT_NOT_ALLOWED") || f.spawned != 0 {
		t.Fatalf("Claude agent: %q (spawned %d)", txt, f.spawned)
	}
	m = set("model", "best") // not one of the four aliases that may be named without a list
	m["idempotency_key"] = "claude-key-model-01"
	if txt := toolText(invoke(t, client, "send_prompt", m, true)); !strings.Contains(txt, "MODEL_NOT_ALLOWED") || f.spawned != 0 {
		t.Fatalf("Claude model without an allowlist: %q (spawned %d)", txt, f.spawned)
	}
}

// MODEL-PER-AGENT (D225), the two-user block too: with no harness.claude.models it names the four aliases and says so; with a list there is no reason and models is the list.
func TestTwoUserClaudeCapabilitiesNameTheAliasesWithNoListAndTheListWithOne(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	c := structured(t, invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": claudeGlobal}, false))
	blk, _ := c["claudecode"].(map[string]any)
	if r, _ := blk["models_reason"].(string); blk == nil || r == "" || strings.Join(anyStrings(blk["models"]), ",") != "default,opus,sonnet,haiku" || blk["default_model"] != "default" {
		t.Fatalf("two-user capabilities with no list: %v", blk)
	}
	bridge.Routing = &RoutingConfig{ClaudeModels: []string{"claude-sonnet-5-5", "claude-opus-4-1"}, ClaudeDefault: "claude-sonnet-5-5"}
	c = structured(t, invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": claudeGlobal}, false))
	blk, _ = c["claudecode"].(map[string]any)
	if _, has := blk["models_reason"]; has || strings.Join(anyStrings(blk["models"]), ",") != "claude-sonnet-5-5,claude-opus-4-1" || blk["default_model"] != "claude-sonnet-5-5" {
		t.Fatalf("two-user capabilities with a list: %v", blk)
	}
}
