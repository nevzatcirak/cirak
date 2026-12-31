package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-030 S3: the per-run Claude model is allowlisted at the runner choke point, reaches the
// exact --model argv slot, and is part of the idempotency fingerprint.

func (h *harness) sendModel(n int, prompt, key, model string) (execution.Execution, bool, error) {
	return h.ex.Send(context.Background(), Request{Session: h.sessions[n-1].ID, Prompt: prompt, Key: key, Principal: "tester", Model: model})
}

func withClaudeModels(c *Config, _ *claudecode.StoreConfig) {
	c.AllowedModels = []string{"sonnet", "opus"}
}

func argvModel(t *testing.T, argv []string) string {
	t.Helper()
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--model" {
			return argv[i+1]
		}
	}
	t.Fatalf("argv has no --model: %q", argv)
	return ""
}

func TestS3ModelReachesArgvAndNeverFallback(t *testing.T) {
	h := newHarness(t, withClaudeModels)
	x, _, err := h.sendModel(1, "p", "key-s3-model-01", "opus")
	if err != nil {
		t.Fatal(err)
	}
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	x = h.wait(x.ID)
	if x.State != "completed" || x.Model != "opus" {
		t.Fatalf("view = %+v", x)
	}
	spec := h.sp.specs[0]
	if spec.Path != wrapperPath {
		t.Fatalf("the run bypassed the validated wrapper: %q", spec.Path)
	}
	argv := spec.Argv
	if got := argvModel(t, argv); got != "opus" {
		t.Fatalf("argv model = %q", got)
	}
	for _, a := range argv {
		if a == "--fallback-model" || strings.HasPrefix(a, "--fallback-model=") {
			t.Fatalf("--fallback-model must never be passed: %q", argv)
		}
	}
	if err := claudecode.CheckArgv(argv); err != nil {
		t.Fatalf("argv fails the pinned allow-pattern: %v", err)
	}
}

func TestS3OmittedModelUsesTheFirstListEntry(t *testing.T) {
	h := newHarness(t, withClaudeModels)
	x, _, err := h.sendModel(1, "p", "key-s3-model-02", "")
	if err != nil {
		t.Fatal(err)
	}
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	x = h.wait(x.ID)
	if x.Model != "sonnet" {
		t.Fatalf("default model = %q", x.Model)
	}
	if got := argvModel(t, h.sp.specs[0].Argv); got != "sonnet" {
		t.Fatalf("argv model = %q", got)
	}
}

func TestS3UnlistedModelRefusedAtTheChokePoint(t *testing.T) {
	h := newHarness(t, withClaudeModels)
	_, _, err := h.sendModel(1, "p", "key-s3-model-03", "haiku")
	if errCode(err) != "MODEL_NOT_ALLOWED" {
		t.Fatalf("unlisted model = %v", err)
	}
	if h.sp.count() != 0 {
		t.Fatalf("an unlisted model started %d children", h.sp.count())
	}
	if held, _ := h.ex.SessionGuard(h.sessions[0].ID); held {
		t.Fatal("a refused model must release the guard")
	}
	// No list at all is not a free-form pass either.
	h2 := newHarness(t, nil)
	if _, _, err := h2.sendModel(1, "p", "key-s3-model-04", "claude-opus-4-1"); errCode(err) != "MODEL_NOT_ALLOWED" {
		t.Fatalf("no allowlist, a model that is no alias: %v", err)
	}
	if h2.sp.count() != 0 {
		t.Fatalf("no-allowlist model started %d children", h2.sp.count())
	}
}

func TestS3SameKeyDifferentModelConflicts(t *testing.T) {
	h := newHarness(t, withClaudeModels)
	x, _, err := h.sendModel(1, "same", "key-s3-idem-01", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.sendModel(1, "same", "key-s3-idem-01", "opus"); errCode(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("different model = %v", err)
	}
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
	h.wait(x.ID)
	if h.sp.count() != 1 {
		t.Fatalf("conflict started %d children", h.sp.count())
	}
	// The original pair still replays.
	if y, replay, err := h.sendModel(1, "same", "key-s3-idem-01", "sonnet"); err != nil || !replay || y.ID != x.ID {
		t.Fatalf("replay = %+v %v %v", y, replay, err)
	}
}

// A wrong model is not refused up front: the CLI starts and reports a terminal error. The
// existing machine maps that to failed and releases the guard; nothing is invented.
func TestS3WrongModelOutcomeIsFailed(t *testing.T) {
	h := newHarness(t, withClaudeModels)
	x, _, err := h.sendModel(1, "p", "key-s3-model-05", "opus")
	if err != nil {
		t.Fatal(err)
	}
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, map[string]any{"subtype": "error_during_execution", "is_error": true, "terminal_reason": "completed", "num_turns": 0,
		"errors": []any{"Model not found: opus"}}))
	c.finish(Exit{Code: 1})
	x = h.wait(x.ID)
	v := h.verdict(x.ID)
	if x.State != "failed" || v.Row != "4" || !v.GuardReleased {
		t.Fatalf("state %s verdict %+v", x.State, v)
	}
	if held, _ := h.ex.SessionGuard(h.sessions[0].ID); held {
		t.Fatal("the guard must be released after a terminal error")
	}
}

// The executor's model syntax check is defense in depth behind Open's list validation. A
// hand-built executor (bypassing Open) with a bad entry in the list must still refuse the bad
// value, or the branch is dead (R754 A P3-1).
func TestS3ModelSyntaxCheckedAtExecutor(t *testing.T) {
	e := &Executor{cfg: Config{AllowedModels: []string{"bad model"}, Model: "bad model"}}
	if _, err := e.effectiveModel("bad model"); errCode(err) != "MODEL_NOT_ALLOWED" {
		t.Fatalf("a syntactically invalid model = %v", err)
	}
}
