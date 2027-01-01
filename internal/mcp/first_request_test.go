package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/projects"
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

// P2-3 of #3023: in a trusted project session the first execution carries the Bridge's preamble after the prompt; the sink still gets exactly what the person typed, never the preamble.
func TestTheFirstRequestSinkGetsTheTypedPromptEvenWhereThePreambleIsAdded(t *testing.T) {
	_, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	cloneRoot := t.TempDir()
	dir := filepath.Join(cloneRoot, "shyntr")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f.sess[0].Root = dir
	regDir := filepath.Join(t.TempDir(), "reg")
	if err := os.Mkdir(regDir, 0o700); err != nil {
		t.Fatal(err)
	}
	reg, err := projects.Open(&projects.Config{RemoteAllow: []string{"shyntr"}, CloneRoot: cloneRoot, RegistryDir: regDir, MaxProjects: 3, OnboardPerHour: 10},
		map[string]bool{projects.HarnessClaude: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reg.Close)
	if _, err := reg.Add("shyntr", "shyntr/shyntr", []string{projects.HarnessClaude}, true); err != nil {
		t.Fatal(err)
	}
	bridge.Projects = &ProjectsConfig{Registry: reg, Max: 3, Instructions: reg}
	sink := &recSink{}
	bridge.FirstRequests = sink
	if _, err := bridge.call(context.Background(), "send_prompt", args{SessionID: claudeGlobal, Prompt: "list the files", IdempotencyKey: "first-req-0201"}); err != nil {
		t.Fatal(err)
	}
	if len(f.sends) != 1 || !strings.Contains(f.sends[0], projects.PreambleSeparator+projects.Preamble(projects.HarnessClaude)) {
		t.Fatalf("the session was not given the preamble, so this test proves nothing: %q", f.sends)
	}
	if len(sink.texts) != 1 || sink.texts[0] != "list the files" || sink.dirs[0] != dir {
		t.Fatalf("the sink got %q in %q", sink.texts, sink.dirs)
	}
}
