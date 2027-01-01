package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

func claudeS3Routing(bridge *Server) {
	bridge.Routing = &RoutingConfig{ClaudeModels: []string{"sonnet", "opus"}, ClaudeDefault: "sonnet"}
}

func claudeIdle(f *fakeClaude) {
	f.mu.Lock()
	f.state = "idle"
	f.mu.Unlock()
}

func TestS3ClaudeModelSelectionAllowlistDefaultAndAudit(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	claudeS3Routing(bridge)
	f.allowedModels = bridge.Routing.ClaudeModels
	ctx := context.Background()

	// Explicit entry reaches the harness and the execution view.
	x, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "S3-SECRET-PROMPT-1", IdempotencyKey: "s3-claude-000001", Model: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	if x.Model != "opus" || len(f.models) != 1 || f.models[0] != "opus" {
		t.Fatalf("explicit model: view=%+v models=%v", x, f.models)
	}
	claudeIdle(f)
	// Omitted takes the first configured entry and sends it explicitly.
	y, err := mcpclient.Call[execution.Execution](ctx, client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "S3-SECRET-PROMPT-2", IdempotencyKey: "s3-claude-000002"})
	if err != nil {
		t.Fatal(err)
	}
	if y.Model != "sonnet" || len(f.models) != 2 || f.models[1] != "sonnet" {
		t.Fatalf("default model: view=%+v models=%v", y, f.models)
	}
	// The audit carries the effective model and never the prompt.
	var sawOpus, sawSonnet bool
	for _, l := range auditLines(t, buf) {
		if l["tool"] != "send_prompt" || l["outcome"] == "rejected" {
			continue
		}
		if l["model"] == "opus" {
			sawOpus = true
		}
		if l["model"] == "sonnet" {
			sawSonnet = true
		}
	}
	if !sawOpus || !sawSonnet {
		t.Fatalf("audit lacks the effective Claude models: %v", auditLines(t, buf))
	}
	if strings.Contains(buf.String(), "S3-SECRET-PROMPT") {
		t.Fatal("the prompt reached the audit log")
	}
}

func TestS3ClaudeUnlistedModelAndAgentRefusedAndAudited(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	claudeS3Routing(bridge)
	f.allowedModels = bridge.Routing.ClaudeModels

	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "s3-claude-000003", Model: "haiku"}); code != "MODEL_NOT_ALLOWED" {
		t.Fatalf("unlisted Claude model = %q", code)
	}
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "s3-claude-000004", Model: "opus", Agent: "build"}); code != "AGENT_NOT_ALLOWED" {
		t.Fatalf("Claude agent = %q", code)
	}
	if f.spawned != 0 {
		t.Fatalf("a refused Claude selection spawned %d children", f.spawned)
	}
	var modelLine, agentLine map[string]any
	for _, l := range auditLines(t, buf) {
		switch l["error_code"] {
		case "MODEL_NOT_ALLOWED":
			modelLine = l
		case "AGENT_NOT_ALLOWED":
			agentLine = l
		}
	}
	if modelLine == nil || modelLine["model"] != "haiku" {
		t.Fatalf("MODEL_NOT_ALLOWED line lacks the attempted model: %v", modelLine)
	}
	if agentLine == nil || agentLine["agent"] != "build" {
		t.Fatalf("AGENT_NOT_ALLOWED line lacks the attempted agent: %v", agentLine)
	}
}

func TestS3ClaudeNoListKeepsTheConfiguredSingleModel(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "s3-claude-000005", Model: "claude-opus-4-1"}); code != "MODEL_NOT_ALLOWED" {
		t.Fatalf("explicit model with no allowlist that is no alias = %q", code)
	}
	// Omitted: the configured single model is the effective value (not invented by S3).
	x, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "s3-claude-000006"})
	if err != nil {
		t.Fatal(err)
	}
	if x.Model != "claude-sonnet-5-5" || len(f.models) != 1 || f.models[0] != "claude-sonnet-5-5" {
		t.Fatalf("no-list default: view=%+v models=%v", x, f.models)
	}
	for _, l := range auditLines(t, buf) {
		if l["tool"] == "send_prompt" && l["outcome"] != "rejected" && l["model"] != "claude-sonnet-5-5" {
			t.Fatalf("audit model = %v", l["model"])
		}
	}
}

// R754 A P3-2: the Claude agent refusal records only a syntax-valid attempted value; the SDK
// schema is the first gate, but a caller that bypasses it must not put free text into the
// audit record.
func TestS3ClaudeAgentSyntaxCheckedBeforeAudit(t *testing.T) {
	_, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	record := &auditRecord{}
	_, err := bridge.claudeSessionCall(context.Background(), "send_prompt", claudeGlobal,
		args{Prompt: "p", IdempotencyKey: "agent-syntax-0001", Agent: "bad agent"}, record)
	if codeOf(err) != "AGENT_NOT_ALLOWED" || record.agent != "" {
		t.Fatalf("invalid agent: code=%q audited=%q", codeOf(err), record.agent)
	}
	if f.spawned != 0 {
		t.Fatalf("invalid agent spawned %d children", f.spawned)
	}
}

// ADR-031 S3 (ADR-023 section 1.1 amendment): the prompt_submission audit line carries the prompt's length in bytes
// (the shape of the argument) and still no prompt byte, for an accepted and for a refused call.
func TestPromptSubmissionAuditCarriesPromptBytesAndNoPromptText(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	const prompt = "héllo wörld PLANTED-PROMPT-MARKER" // multi-byte: bytes, not characters
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt",
		PromptInput{SessionID: claudeGlobal, Prompt: prompt, IdempotencyKey: "s3-pbytes-000001"}); err != nil {
		t.Fatal(err)
	}
	// a refused call (a model that is no alias) is audited with the same attribute
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: prompt + "x", IdempotencyKey: "s3-pbytes-000002", Model: "claude-opus-4-1"}); code != "MODEL_NOT_ALLOWED" {
		t.Fatalf("refused call = %q", code)
	}
	var lines []map[string]any
	for _, l := range auditLines(t, buf) {
		if l["event"] == "prompt_submission" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("prompt_submission lines = %d", len(lines))
	}
	for i, want := range []int{len(prompt), len(prompt) + 1} {
		got, _ := lines[i]["prompt_bytes"].(float64)
		if int(got) != want {
			t.Errorf("line %d prompt_bytes = %v, want %d bytes", i, lines[i]["prompt_bytes"], want)
		}
	}
	if strings.Contains(buf.String(), "PLANTED-PROMPT-MARKER") || strings.Contains(buf.String(), "llo w") {
		t.Fatal("the prompt text reached the audit log")
	}
}
