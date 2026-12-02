package claudewire

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// ADR-030 S3 / R754 P1-1: the MCP layer resolves a model and the executor enforces the
// allowlist one layer down. This composition test uses the real Harness (fake spawner), so a
// no-list configuration keeps today's behaviour and a list still bounds the value.

func s3ResultLine(session string) string {
	b, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "is_error": false, "num_turns": 1,
		"session_id": session, "terminal_reason": "completed", "total_cost_usd": 0.01, "permission_denials": []any{}, "result": "ok"})
	return string(b)
}

func s3ArgvModel(argv []string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--model" {
			return argv[i+1]
		}
	}
	return ""
}

func s3Complete(t *testing.T, e *env, h *Harness, x, session string) {
	t.Helper()
	c := e.sp.last()
	c.emit(e.initLine(session, e.root(t)))
	c.emit(s3ResultLine(session))
	c.finish(runner.Exit{Code: 0})
	waitFor(t, func() bool {
		y, err := h.Get(x)
		return err == nil && y.State == "completed"
	})
}

func TestS3ClaudeModelComposition(t *testing.T) {
	t.Run("no list, omitted", func(t *testing.T) {
		e := newEnv(t)
		h := e.open(t)
		id := "claudecode:" + uuid1
		x, _, err := h.Send(context.Background(), id, "p", "key-s3-comp-0001", "local", "")
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return e.sp.count() == 1 })
		if got := s3ArgvModel(e.sp.specs[0].Argv); got != e.cfg.Model {
			t.Fatalf("--model = %q, want the configured %q", got, e.cfg.Model)
		}
		s3Complete(t, e, h, x.ID, uuid1)
	})
	t.Run("no list, explicit configured", func(t *testing.T) {
		e := newEnv(t)
		h := e.open(t)
		id := "claudecode:" + uuid1
		x, _, err := h.Send(context.Background(), id, "p", "key-s3-comp-0002", "local", e.cfg.Model)
		if err != nil {
			t.Fatalf("the configured model must be its own one-entry allowlist: %v", err)
		}
		waitFor(t, func() bool { return e.sp.count() == 1 })
		if got := s3ArgvModel(e.sp.specs[0].Argv); got != e.cfg.Model {
			t.Fatalf("--model = %q, want %q", got, e.cfg.Model)
		}
		s3Complete(t, e, h, x.ID, uuid1)
	})
	t.Run("list, omitted", func(t *testing.T) {
		e := newEnv(t)
		e.cfg.Model = ""
		e.cfg.AllowedModels = []string{"sonnet", "opus"}
		h := e.open(t)
		id := "claudecode:" + uuid1
		x, _, err := h.Send(context.Background(), id, "p", "key-s3-comp-0003", "local", "")
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return e.sp.count() == 1 })
		if got := s3ArgvModel(e.sp.specs[0].Argv); got != "sonnet" {
			t.Fatalf("--model = %q, want the first list entry", got)
		}
		s3Complete(t, e, h, x.ID, uuid1)
	})
	t.Run("no list, different explicit refused", func(t *testing.T) {
		e := newEnv(t)
		h := e.open(t)
		id := "claudecode:" + uuid1
		for _, bad := range []string{e.cfg.Model + "x", e.cfg.Model + "-evil"} {
			if _, _, err := h.Send(context.Background(), id, "p", "key-s3-comp-0005", "local", bad); errCode(err) != "MODEL_NOT_ALLOWED" {
				t.Fatalf("a prefix-extended configured model %q = %v", bad, err)
			}
		}
		if e.sp.count() != 0 {
			t.Fatalf("a prefix-extended model started %d children", e.sp.count())
		}
	})
	t.Run("list, unlisted refused", func(t *testing.T) {
		e := newEnv(t)
		e.cfg.Model = ""
		e.cfg.AllowedModels = []string{"sonnet", "opus"}
		h := e.open(t)
		id := "claudecode:" + uuid1
		if _, _, err := h.Send(context.Background(), id, "p", "key-s3-comp-0004", "local", "haiku"); errCode(err) != "MODEL_NOT_ALLOWED" {
			t.Fatalf("unlisted model = %v", err)
		}
		if e.sp.count() != 0 {
			t.Fatalf("an unlisted model started %d children", e.sp.count())
		}
	})
}
