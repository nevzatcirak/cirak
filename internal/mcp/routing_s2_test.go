package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

func s2Call(t *testing.T, client *mcp.ClientSession, input PromptInput) (execution.Execution, string) {
	t.Helper()
	r, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "send_prompt", Arguments: input})
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		var e execution.Error
		b, _ := json.Marshal(r.StructuredContent)
		_ = json.Unmarshal(b, &e)
		return execution.Execution{}, e.Code
	}
	var x execution.Execution
	b, _ := json.Marshal(r.StructuredContent)
	if err := json.Unmarshal(b, &x); err != nil {
		t.Fatal(err)
	}
	return x, ""
}

func s2Code(t *testing.T, client *mcp.ClientSession, input PromptInput) string {
	t.Helper()
	r := invoke(t, client, "send_prompt", input, true)
	var e execution.Error
	b, _ := json.Marshal(r.StructuredContent)
	_ = json.Unmarshal(b, &e)
	return e.Code
}

func s2Routing(s *Server) {
	s.Routing = &RoutingConfig{
		AllowedModels: []string{"p/a", "p/b"}, AllowedAgents: []string{"build"},
		DefaultModel: "p/a", DefaultAgent: "build",
	}
	s.Selection = NewSelectionCache(time.Minute)
}

func bodyMap(t *testing.T, f *nativeFixture, i int) (provider, model, agent string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.bodies) {
		t.Fatalf("prompt body %d missing (%d bodies)", i, len(f.bodies))
	}
	b := f.bodies[i]
	if m, ok := b["model"].(map[string]any); ok {
		provider, _ = m["providerID"].(string)
		model, _ = m["modelID"].(string)
	}
	agent, _ = b["agent"].(string)
	return
}

func TestS2PromptBodyDefaultExplicitAndValidation(t *testing.T) {
	buf := captureLog(t)
	client, f, s, _ := integration(t, true)
	s2Routing(s)
	ctx := context.Background()

	x, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: "opencode:ses_existing", Prompt: "s2 default", IdempotencyKey: "s2-key-default", Model: "", Agent: ""})
	if err != nil {
		t.Fatal(err)
	}
	awaitExecution(t, client, x.ID, "completed")
	if err != nil {
		t.Fatal(err)
	}
	if x.Model != "p/a" || x.Agent != "build" {
		t.Fatalf("execution view = %+v", x)
	}
	if p, m, a := bodyMap(t, f, 0); p != "p" || m != "a" || a != "build" {
		t.Fatalf("default body = %s/%s/%s", p, m, a)
	}
	// Explicit values are sent verbatim.
	if y, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: "opencode:ses_existing", Prompt: "s2 explicit", IdempotencyKey: "s2-key-explicit", Model: "p/b", Agent: "build"}); err != nil {
		t.Fatal(err)
	} else {
		awaitExecution(t, client, y.ID, "completed")
	}
	if p, m, a := bodyMap(t, f, 1); p != "p" || m != "b" || a != "build" {
		t.Fatalf("explicit body = %s/%s/%s", p, m, a)
	}
	// Effective audit values, and never the prompt.
	lines := auditLines(t, buf)
	var found map[string]any
	for _, l := range lines {
		if l["model"] == "p/b" && l["agent"] == "build" {
			found = l
		}
	}
	if found == nil {
		t.Fatalf("audit lacks effective model/agent: %v", lines)
	}
	if strings.Contains(buf.String(), "s2 explicit") {
		t.Fatal("the prompt reached the audit log")
	}
	if strings.Contains(buf.String(), "DECOY") {
		t.Fatal("a provider decoy reached the audit log")
	}
}

func TestS2UnlistedNotLiveAndNoReservation(t *testing.T) {
	client, f, s, _ := integration(t, true)
	s2Routing(s)
	ctx := context.Background()
	posts := func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.posts }

	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-unlisted", Model: "p/x", Agent: "build"}); code != "MODEL_NOT_ALLOWED" {
		t.Fatalf("unlisted model = %q", code)
	}
	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-unlisted-agent", Model: "p/a", Agent: "general"}); code != "AGENT_NOT_ALLOWED" {
		t.Fatalf("unlisted agent = %q", code)
	}
	s.Routing.AllowedAgents = append(s.Routing.AllowedAgents, "plan")
	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-not-live-agent", Model: "p/a", Agent: "plan"}); code != "AGENT_UNAVAILABLE" {
		t.Fatalf("not-live agent = %q", code)
	}
	s.Routing.AllowedModels = append(s.Routing.AllowedModels, "p/missing")
	before := posts()
	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-not-live", Model: "p/missing", Agent: "build"}); code != "MODEL_UNAVAILABLE" {
		t.Fatalf("not-live model = %q", code)
	}
	if before != posts() {
		t.Fatal("a not-live model submitted a prompt")
	}
	// The failed validation did not reserve the key: the same key with a live model works.
	if y, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-not-live", Model: "p/a", Agent: "build"}); err != nil {
		t.Fatalf("the failed validation reserved the key: %v", err)
	} else {
		awaitExecution(t, client, y.ID, "completed")
	}
	f.mu.Lock()
	f.providersErr = true
	f.mu.Unlock()
	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-read-fail", Model: "p/b", Agent: "build"}); code != "MODEL_UNAVAILABLE" {
		t.Fatalf("failed providers read = %q", code)
	}
}

func TestS2IdempotencyWithModelAndAgent(t *testing.T) {
	client, f, s, _ := integration(t, true)
	s2Routing(s)
	first, code := s2Call(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "same", IdempotencyKey: "s2-idem-key", Model: "p/a", Agent: "build"})
	if code != "" {
		t.Fatalf("first idempotency call error code = %q", code)
	}
	awaitExecution(t, client, first.ID, "completed")
	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "same", IdempotencyKey: "s2-idem-key", Model: "p/b", Agent: "build"}); code != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("different model = %q", code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.posts != 1 {
		t.Fatalf("prompts = %d", f.posts)
	}
}

func TestS2H6ExplicitSelectionRefused(t *testing.T) {
	client, _, _, _ := integration(t, true)
	if code := s2Code(t, client, PromptInput{SessionID: "opencode:ses_existing", Prompt: "x", IdempotencyKey: "s2-h6-key", Model: "p/a", Agent: "build"}); code != "INVALID_INPUT" {
		t.Fatalf("H6 explicit selection = %q", code)
	}
}

func TestS2ValidationCacheShortTTL(t *testing.T) {
	c := NewSelectionCache(time.Second)
	now := time.Unix(100, 0)
	c.now = func() time.Time { return now }
	key := selectionKey("/d", "p/a", "build")
	c.store(key)
	if !c.fresh(key) {
		t.Fatal("fresh")
	}
	now = now.Add(2 * time.Second)
	if c.fresh(key) {
		t.Fatal("expired")
	}
	if c.fresh(selectionKey("/other", "p/a", "build")) {
		t.Fatal("a different directory or pair reused the cache entry")
	}
}

func TestS2ProviderProjectionHidesDecoyKey(t *testing.T) {
	client, f, s, _ := integration(t, true)
	s2Routing(s)
	if y, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: "opencode:ses_existing", Prompt: "decoy", IdempotencyKey: "s2-decoy", Model: "p/a", Agent: "build"}); err != nil {
		t.Fatal(err)
	} else {
		awaitExecution(t, client, y.ID, "completed")
	}
	raw, _ := json.Marshal(f.bodies)
	if strings.Contains(string(raw), "DECOY") {
		t.Fatalf("provider decoy reached the prompt body: %s", raw)
	}
}

func TestS2PromptInputSchemaBounds(t *testing.T) {
	b := fullToolSurface(t)
	var tools []struct {
		Name        string `json:"name"`
		InputSchema struct {
			Properties map[string]struct {
				Pattern   string `json:"pattern"`
				MaxLength *int   `json:"maxLength"`
			} `json:"properties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(b, &tools); err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.Name != "send_prompt" {
			continue
		}
		for key, want := range map[string]struct {
			pattern string
			max     int
		}{
			"model": {"^[A-Za-z0-9][A-Za-z0-9._:@+-]*/[A-Za-z0-9][A-Za-z0-9._:@+/-]*$", 128},
			"agent": {"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$", 64},
		} {
			p := tool.InputSchema.Properties[key]
			if p.Pattern != want.pattern || p.MaxLength == nil || *p.MaxLength != want.max {
				t.Errorf("%s schema = %+v", key, p)
			}
		}
		return
	}
	t.Fatal("send_prompt missing")
}
