package mcp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// memModels is an AgentModelRecord in memory: what the Bridge keeps, and what the runner's hook says ran.
type memModels struct {
	mu     sync.Mutex
	asked  map[string]string
	ran    map[string]string
	keeps  []string
	refuse bool // the record cannot keep it (a root-form session, a layout 1 workspace, a store error)
}

func newMemModels() *memModels {
	return &memModels{asked: map[string]string{}, ran: map[string]string{}}
}

func (m *memModels) AgentModel(dir string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.asked[dir]
}
func (m *memModels) RanModel(dir string) string { m.mu.Lock(); defer m.mu.Unlock(); return m.ran[dir] }
func (m *memModels) KeepAgentModel(_ context.Context, dir, model string) bool {
	if m.refuse {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked[dir] = model
	m.keeps = append(m.keeps, dir+"="+model)
	return !m.refuse
}

// MODEL-PER-AGENT-2 (#3017): a model a prompt names becomes the agent's once the prompt is accepted; the next prompt without one runs with it and says where it came from; a model the closed
// list refuses, a replay and a busy session keep nothing.
func TestAPromptsModelBecomesTheAgentsAndLaterPromptsUseItAndSayWhere(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	rec := newMemModels()
	bridge.AgentModels = rec
	call := func(key, model string) execution.Execution {
		t.Helper()
		x, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "p " + key, IdempotencyKey: key, Model: model})
		if err != nil {
			t.Fatal(err)
		}
		claudeIdle(f)
		return x
	}
	call("model-agent-0001", "") // nothing kept, nothing named: the default, no word about where
	if got := f.froms[len(f.froms)-1]; got != "" || len(rec.keeps) != 0 {
		t.Fatalf("a prompt with no model: from %q, kept %v", got, rec.keeps)
	}
	call("model-agent-0002", "opus")
	if got := f.froms[len(f.froms)-1]; got != "prompt" || rec.asked["/srv/proj"] != "opus" {
		t.Fatalf("a prompt naming a model: from %q, kept %v", got, rec.asked)
	}
	call("model-agent-0003", "") // the kept one is used
	if m, got := f.models[len(f.models)-1], f.froms[len(f.froms)-1]; m != "opus" || got != "agent" {
		t.Fatalf("a later prompt: ran with %q from %q", m, got)
	}
	// the same key again is a replay: nothing new is kept, even with another model named
	n := len(rec.keeps)
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "p model-agent-0003", IdempotencyKey: "model-agent-0003", Model: "haiku"}); err == nil {
		t.Log("replay answered")
	}
	if len(rec.keeps) != n || rec.asked["/srv/proj"] != "opus" {
		t.Fatalf("a replay changed the agent's model: %v", rec.keeps)
	}
	// a model the closed list refuses: refused, and the agent keeps the one it had
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "x", IdempotencyKey: "model-agent-0004", Model: "claude-opus-4-1"}); code != "MODEL_NOT_ALLOWED" || rec.asked["/srv/proj"] != "opus" {
		t.Fatalf("a refused model: %q, kept %v", code, rec.asked)
	}
	// a busy session refuses the prompt: its model is not kept
	call("model-agent-0005", "") // leaves the session idle again
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "y", IdempotencyKey: "model-agent-0006"}); err != nil {
		t.Fatal(err)
	}
	if code := s2Code(t, client, PromptInput{SessionID: claudeGlobal, Prompt: "z", IdempotencyKey: "model-agent-0007", Model: "sonnet"}); code != "SESSION_BUSY" || rec.asked["/srv/proj"] != "opus" {
		t.Fatalf("a busy session: %q, kept %v", code, rec.asked)
	}
}

// a kept model the closed list no longer allows is never an error of a later prompt: it runs with the default and says nothing about an agent model
func TestAKeptModelThatIsNoLongerAllowedFallsBackToTheDefault(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge)
	rec := newMemModels()
	rec.asked["/srv/proj"] = "claude-old-model-1"
	bridge.AgentModels = rec
	if _, err := mcpclient.Call[execution.Execution](context.Background(), client, "send_prompt", PromptInput{SessionID: claudeGlobal, Prompt: "p", IdempotencyKey: "model-agent-0101"}); err != nil {
		t.Fatal(err)
	}
	if got := f.froms[len(f.froms)-1]; got != "" || f.models[len(f.models)-1] == "claude-old-model-1" {
		t.Fatalf("ran with %q from %q", f.models, got)
	}
}

// get_session of a Claude session tells the model asked and the model that ran, each only when known: a record that knows only the asked one shows no ran model (and never the asked one in its place)
func TestGetSessionTellsTheAskedAndTheRanModelAndNeverOneForTheOther(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	enableClaude(t, bridge)
	rec := newMemModels()
	bridge.AgentModels = rec
	get := func() map[string]any {
		return structured(t, invoke(t, client, "get_session", map[string]any{"session_id": claudeGlobal}, false))
	}
	if c := get(); c["model"] != nil || c["model_ran"] != nil || c["model_ran_short"] != nil {
		t.Fatalf("a record with nothing: %v", c)
	}
	rec.asked["/srv/proj"] = "opus"
	c := get()
	if c["model"] != "opus" || c["model_ran"] != nil || c["model_ran_short"] != nil {
		t.Fatalf("only asked: %v", c)
	}
	rec.ran["/srv/proj"] = "claude-opus-5-6-20261101"
	c = get()
	if c["model"] != "opus" || c["model_ran"] != "claude-opus-5-6-20261101" || c["model_ran_short"] != "Opus 5.6" {
		t.Fatalf("asked and ran: %v", c)
	}
	// only what ran, when nothing was asked
	delete(rec.asked, "/srv/proj")
	if c := get(); c["model"] != nil || !strings.HasPrefix(c["model_ran"].(string), "claude-opus") {
		t.Fatalf("only ran: %v", c)
	}
}

// create_session{model} (MODEL-PER-AGENT-2): a model of the closed list is the agent's from the start and is told back; a model the list refuses, or one given for OpenCode, starts nothing; the same key with another model
// is a different request.
func TestCreateSessionKeepsTheAgentsModelAndRefusesOneOutsideTheList(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	rec := newMemModels()
	e.s.AgentModels = rec
	sub := e.mkdirs(e.rootB, "w1")
	gitAt(t, sub)
	out := e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", Model: "opus", IdempotencyKey: "key-cc-model01"})
	if out.Model != "opus" || len(rec.keeps) != 1 || !strings.HasSuffix(rec.keeps[0], "=opus") {
		t.Fatalf("out %q, kept %v", out.Model, rec.keeps)
	}
	n := f.n()
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", Model: "claude-opus-4-1", IdempotencyKey: "key-cc-model02"}); codeOf(err) != "MODEL_NOT_ALLOWED" || f.n() != n || len(rec.keeps) != 1 {
		t.Fatalf("a model outside the list: %v, %d creates, kept %v", err, f.n()-n, rec.keeps)
	}
	if _, err := e.create(args{Harness: "opencode", Root: e.rootB, Subdirectory: "w1", Model: "opus", IdempotencyKey: "key-cc-model03"}); codeOf(err) != "INVALID_INPUT" {
		t.Fatalf("a model for OpenCode: %v", err)
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", Model: "sonnet", IdempotencyKey: "key-cc-model01"}); codeOf(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("the same key with another model: %v", err)
	}
	// no model given: nothing kept, nothing told
	out = e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", IdempotencyKey: "key-cc-model04"})
	if out.Model != "" || len(rec.keeps) != 1 {
		t.Fatalf("no model: out %q, kept %v", out.Model, rec.keeps)
	}
}

// FIX-3083-2 (C's P1 of #3093, D251 (3)): nothing is held in memory for a model the record cannot keep. The answer has no `model` and says the model is not kept; the prompt uses the model it names.
// C's repro: two sessions in one directory, the second never sees the first's model.
func TestAModelTheRecordCannotKeepIsNotHeldAndNoOtherSessionSeesIt(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	rec := newMemModels()
	rec.refuse = true
	e.s.AgentModels = rec
	sub := e.mkdirs(e.rootB, "w1")
	gitAt(t, sub)
	out := e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", Model: "opus", IdempotencyKey: "key-cc-model11"})
	if out.Model != "" || !strings.Contains(out.ModelNote, "not kept") || !strings.Contains(out.ModelNote, "name model in each prompt") {
		t.Fatalf("a model the record could not keep: model %q, note %q", out.Model, out.ModelNote)
	}
	// a second session in the same directory, with no model given
	out2 := e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", IdempotencyKey: "key-cc-model12"})
	if out2.Model != "" || out2.ModelNote != "" {
		t.Fatalf("no model was given: model %q, note %q", out2.Model, out2.ModelNote)
	}
	dir := f.calls[0].Dir
	if asked, from := e.s.promptModel(dir, ""); asked != "" || from != "" {
		t.Fatalf("a prompt of ANOTHER session in the same directory got the first session's model: %q from %q", asked, from)
	}
	// a prompt that accepted does not use anything up, and a later one still names its own model
	e.s.keepPromptModel(context.Background(), dir, "", &execution.Execution{}, nil, false)
	if asked, from := e.s.promptModel(dir, "sonnet"); asked != "sonnet" || from != "prompt" {
		t.Fatalf("the prompt's own model: %q from %q", asked, from)
	}
	// kept: the answer says so and carries no note
	rec.refuse = false
	out = e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", Model: "sonnet", IdempotencyKey: "key-cc-model13"})
	if out.Model != "sonnet" || out.ModelNote != "" {
		t.Fatalf("a kept model: %q note %q", out.Model, out.ModelNote)
	}
}
