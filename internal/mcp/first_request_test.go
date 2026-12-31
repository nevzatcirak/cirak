package mcp

import (
	"context"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

type recSink struct {
	mu    sync.Mutex
	dirs  []string
	texts []string
}

func (r *recSink) RecordFirstRequest(_ context.Context, dir, prompt string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dirs, r.texts = append(r.dirs, dir), append(r.texts, prompt)
}

// HOME-WORDS (#2884, D237 (3)): the Bridge hands the prompt a person's Chat sent, as it was typed (never the preamble the Bridge adds), and the session's directory, to the sink, once the
// Claude session accepted it. A replay of the same key, a refused prompt and a prompt that failed to start hand nothing over.
func TestAnAcceptedClaudePromptIsHandedToTheFirstRequestSinkAsTypedAndOnlyThen(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	sink := &recSink{}
	bridge.FirstRequests = sink
	in := PromptInput{SessionID: claudeGlobal, Prompt: "Fix the sign-in page", IdempotencyKey: "first-req-00001"}
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", in); err != nil {
		t.Fatal(err)
	}
	if len(sink.texts) != 1 || sink.texts[0] != "Fix the sign-in page" || sink.dirs[0] != "/srv/proj" {
		t.Fatalf("sink got %q in %q", sink.texts, sink.dirs)
	}
	// the same key again: a replay is not a new request
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", in); err != nil {
		t.Fatal(err)
	}
	if len(sink.texts) != 1 {
		t.Fatalf("a replay reached the sink: %q", sink.texts)
	}
	// a refused prompt (the session is busy) hands nothing over
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "Another", IdempotencyKey: "first-req-00002"}); code != "SESSION_BUSY" {
		t.Fatalf("second prompt: %q", code)
	}
	if len(sink.texts) != 1 {
		t.Fatalf("a refused prompt reached the sink: %q", sink.texts)
	}
	// a prompt refused for its model
	claudeIdle(f)
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "Third", IdempotencyKey: "first-req-00003", Model: "claude-opus-4-1"}); code != "MODEL_NOT_ALLOWED" {
		t.Fatalf("model: %q", code)
	}
	if len(sink.texts) != 1 {
		t.Fatalf("a prompt refused for its model reached the sink: %q", sink.texts)
	}
}

// no sink: nothing changes
func TestWithNoFirstRequestSinkAClaudePromptIsAcceptedAsBefore(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "first-req-00004"}); err != nil {
		t.Fatal(err)
	}
}
