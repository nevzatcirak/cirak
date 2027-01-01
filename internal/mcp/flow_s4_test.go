package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/security"
)

// s4Flow is the S4 worker-session fake: a create result (ses_new1) plus the native reads and
// the prompt endpoint a first send needs. It is the same shape as the S2 fixture, but for the
// created session.
type s4Flow struct {
	mu       sync.Mutex
	root     string
	messages []opencode.Message
	bodies   []map[string]any
	posts    int
	title    string // the session title the native read returns; "" is the fixture title
}

func (f *s4Flow) ServeHTTP(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/session/ses_new1":
		title := "created fixture"
		if f.title != "" {
			title = f.title
		}
		_ = json.NewEncoder(w).Encode(opencode.Session{ID: "ses_new1", Directory: f.root, Title: title})
	case r.URL.Path == "/doc":
		_, _ = w.Write([]byte(`{"paths":{"/session":{"post":{}},"/session/{sessionID}/children":{"get":{}}}}`))
	case r.URL.Path == "/config/providers":
		_, _ = w.Write([]byte(`{"providers":[{"id":"p","name":"P","models":{"a":{"id":"a"},"b":{"id":"b"}}}]}`))
	case r.URL.Path == "/agent":
		_, _ = w.Write([]byte(`[{"name":"build","mode":"primary","permission":{"*":"allow"}},{"name":"plan","mode":"primary","permission":{"edit":"ask","bash":"deny"}},{"name":"general","mode":"subagent"}]`))
	case r.URL.Path == "/session/status":
		_ = json.NewEncoder(w).Encode(map[string]opencode.Status{"ses_new1": {Type: "idle"}})
	case r.URL.Path == "/permission":
		_, _ = w.Write([]byte(`[]`))
	case r.URL.Path == "/session/ses_new1/message":
		_ = json.NewEncoder(w).Encode(f.messages)
	case r.Method == http.MethodPost && r.URL.Path == "/session/ses_new1/prompt_async":
		raw, err := io.ReadAll(r.Body)
		var in struct {
			MessageID string `json:"messageID"`
		}
		var body map[string]any
		if err != nil || json.Unmarshal(raw, &in) != nil || json.Unmarshal(raw, &body) != nil {
			http.Error(w, "bad prompt", 400)
			return true
		}
		f.bodies = append(f.bodies, body)
		f.posts++
		user := opencode.Message{Parts: []json.RawMessage{json.RawMessage(`{"type":"text","text":"flow prompt"}`)}}
		user.Info.ID = in.MessageID
		user.Info.SessionID = "ses_new1"
		user.Info.Role = "user"
		assistant := opencode.Message{Parts: []json.RawMessage{json.RawMessage(`{"type":"text","text":"flow response"}`)}}
		assistant.Info.ID = "msg_assistant_flow"
		assistant.Info.ParentID = in.MessageID
		assistant.Info.SessionID = "ses_new1"
		assistant.Info.Role = "assistant"
		assistant.Info.Path.Cwd = f.root
		assistant.Info.Time.Completed = 1
		assistant.Info.Finish = "stop"
		f.messages = append(f.messages, user, assistant)
		w.WriteHeader(204)
	default:
		return false
	}
	return true
}

func (f *s4Flow) firstBody(t *testing.T, i int) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.bodies) {
		t.Fatalf("prompt body %d missing (%d)", i, len(f.bodies))
	}
	return f.bodies[i]
}

// TestS4WorkerSessionFlow is the ADR-030 section 5 flow at the MCP layer: create -> capabilities
// (permission summary) -> send with the selected model/agent -> result/history with the effective
// pair, then an existing-session continuation with a different pair; an unlisted pair is still
// refused before any native call, so the flow cannot bypass the live validation or the list.
func TestS4WorkerSessionFlow(t *testing.T) {
	buf := captureLog(t)
	e := newCreateEnv(t, nil)
	flow := &s4Flow{root: e.rootA}
	e.setFlowHook(flow.ServeHTTP)
	pol, err := security.New([]string{e.rootA}, []string{"ses_new1"})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Policy = pol
	e.s.Token = strings.Repeat("t", 32)
	e.s.Runs = execution.NewWithTiming(e.s.Client, 3*time.Second, 5*time.Millisecond)
	t.Cleanup(e.s.Runs.Close)
	e.s.Routing = &RoutingConfig{
		AllowedModels: []string{"p/a", "p/b"}, AllowedAgents: []string{"build", "plan"},
		DefaultModel: "p/a", DefaultAgent: "build",
	}
	e.s.Selection = NewSelectionCache(time.Minute)
	ts := httptest.NewServer(e.s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mcpclient.Connect(ctx, ts.URL, e.s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	created := decode[CreateOutput](t, invoke(t, client, "create_session", map[string]any{"root": e.rootA, "idempotency_key": "s4-flow-create-01"}, false))
	if created.SessionID != "opencode:ses_new1" || !created.Created || created.Directory != e.rootA {
		t.Fatalf("create = %+v", created)
	}
	caps := decode[Capabilities](t, invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": created.SessionID}, false))
	if strings.Join(caps.AllowedModels, ",") != "p/a,p/b" || caps.DefaultModel != "p/a" || strings.Join(agentNames(caps.AllowedAgents), ",") != "build,plan" {
		t.Fatalf("capabilities = %+v", caps)
	}
	var plan *AllowedAgent
	for i := range caps.AllowedAgents {
		if caps.AllowedAgents[i].Name == "plan" {
			plan = &caps.AllowedAgents[i]
		}
	}
	if plan == nil || plan.Permission["edit"] != "ask" || plan.Permission["bash"] != "deny" || plan.PermissionSource != "live" {
		t.Fatalf("plan permission summary = %+v", plan)
	}

	first, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: created.SessionID, Prompt: "first task", IdempotencyKey: "s4-flow-send-001", Model: "p/a", Agent: "build"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Model != "p/a" || first.Agent != "build" {
		t.Fatalf("first execution = %+v", first)
	}
	awaitExecution(t, client, first.ID, "completed")
	if b := flow.firstBody(t, 0); modelPart(b) != "p/a" || agentPart(b) != "build" {
		t.Fatalf("first body = %v", b)
	}

	second, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: created.SessionID, Prompt: "second task", IdempotencyKey: "s4-flow-send-002", Model: "p/b", Agent: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Model != "p/b" || second.Agent != "plan" {
		t.Fatalf("second execution = %+v", second)
	}
	awaitExecution(t, client, second.ID, "completed")
	if b := flow.firstBody(t, 1); modelPart(b) != "p/b" || agentPart(b) != "plan" {
		t.Fatalf("second body = %v", b)
	}

	// The flow cannot bypass the list/validation: an unlisted pair is refused before the POST.
	if code := s2Code(t, client, PromptInput{SessionID: created.SessionID, Prompt: "x", IdempotencyKey: "s4-flow-send-003", Model: "p/x", Agent: "build"}); code != "MODEL_NOT_ALLOWED" {
		t.Fatalf("unlisted model through the flow = %q", code)
	}
	flow.mu.Lock()
	posts := flow.posts
	flow.mu.Unlock()
	if posts != 2 {
		t.Fatalf("an unlisted model reached the native server (%d POSTs)", posts)
	}

	// Audit covers both sides of the flow: the create line (its message is not in the
	// prompt-only helper's filter) and the two prompt lines with the effective pair.
	var createdLine, firstLine, secondLine map[string]any
	for _, l := range allLogLines(t, buf) {
		switch {
		case l["event"] == "session_create":
			createdLine = l
		case l["event"] == "prompt_submission" && l["model"] == "p/a" && l["agent"] == "build":
			firstLine = l
		case l["event"] == "prompt_submission" && l["model"] == "p/b" && l["agent"] == "plan":
			secondLine = l
		}
	}
	if createdLine == nil || firstLine == nil || secondLine == nil {
		t.Fatalf("audit misses a flow line: create=%v first=%v second=%v", createdLine, firstLine, secondLine)
	}
	if strings.Contains(buf.String(), "first task") || strings.Contains(buf.String(), "second task") {
		t.Fatal("a prompt reached the audit log")
	}
}

func allLogLines(t *testing.T, buf *syncBuffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		m := map[string]any{}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("non-JSON log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func agentNames(list []AllowedAgent) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		out = append(out, a.Name)
	}
	return out
}

func modelPart(body map[string]any) string {
	m, _ := body["model"].(map[string]any)
	if m == nil {
		return ""
	}
	p, _ := m["providerID"].(string)
	id, _ := m["modelID"].(string)
	return p + "/" + id
}

func agentPart(body map[string]any) string {
	a, _ := body["agent"].(string)
	return a
}

// ADR-030 S4: create_session's contract is deliberately bare. The schema (not just the
// handler) must reject model, agent and prompt, so a future Chat cannot smuggle a selection
// into the create and bypass the first-prompt validation.
func TestS4CreateSessionContractIsBare(t *testing.T) {
	b := fullToolSurface(t)
	var tools []struct {
		Name        string `json:"name"`
		InputSchema struct {
			Properties           map[string]json.RawMessage `json:"properties"`
			AdditionalProperties *bool                      `json:"additionalProperties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(b, &tools); err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.Name != "create_session" {
			continue
		}
		for _, forbidden := range []string{"prompt", "permission", "parentID", "workspaceID"} { // agent is SHARE-1's: an agent of a project's workspace, a directory name (A2 3.2, D139) ; model is MODEL-PER-AGENT-2 (#3017): the agent's model, from the same closed list as a prompt's
			if _, ok := tool.InputSchema.Properties[forbidden]; ok {
				t.Errorf("create_session accepts %q", forbidden)
			}
		}
		for _, required := range []string{"root", "subdirectory", "title", "idempotency_key"} {
			if _, ok := tool.InputSchema.Properties[required]; !ok {
				t.Errorf("create_session lacks %q", required)
			}
		}
		if tool.InputSchema.AdditionalProperties == nil || *tool.InputSchema.AdditionalProperties {
			t.Errorf("create_session does not set additionalProperties:false")
		}
		return
	}
	t.Fatal("create_session is not registered in the lifecycle tool set")
}
