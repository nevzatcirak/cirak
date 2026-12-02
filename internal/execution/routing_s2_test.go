package execution

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// noUserRunner is a 204/no-user-message fake: the prompt returns accepted but the native server
// publishes no user message and no terminal proof.
type noUserRunner struct{ *fake }

type selectedNoUser struct {
	*noUserRunner
	model, agent string
	sends        int
}

func (r *selectedNoUser) PromptRequest(context.Context, opencode.PromptRequest) error {
	r.sends++
	return nil
}

func TestS2NoUser204Path(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := &fake{status: "idle"}
		f := &selectedNoUser{noUserRunner: &noUserRunner{fake: base}}
		m := NewWithTiming(f, 300*time.Second, time.Second)
		defer m.Close()
		x, replay, err := m.SendPrompt(context.Background(), f, PromptSpec{
			Session: "ses_test", Prompt: "prompt", Key: "s2-no-user-key", Model: "p/a", Agent: "build",
		})
		if err != nil || replay {
			t.Fatalf("send: %+v %v %v", x, replay, err)
		}
		if x.Model != "p/a" || x.Agent != "build" {
			t.Fatalf("execution selection = %+v", x)
		}
		// The first observe tick finds idle/no proof: unknown/OBSERVATION_UNAVAILABLE, guard held.
		time.Sleep(time.Second)
		synctest.Wait()
		v, err := m.Snapshot(context.Background(), x.ID)
		if err != nil {
			t.Fatal(err)
		}
		if v.State != "unknown" || v.Unresolved == nil || v.Unresolved.Reason != "OBSERVATION_UNAVAILABLE" {
			t.Fatalf("first tick = %+v", v)
		}
		if held, _ := m.SessionGuard("ses_test"); !held {
			t.Fatal("guard released on unknown")
		}
		if v.Unresolved.Reason == "MONITOR_EXPIRED" {
			t.Fatal("reason expired too early")
		}
		time.Sleep(301 * time.Second)
		synctest.Wait()
		v, err = m.Snapshot(context.Background(), x.ID)
		if err != nil {
			t.Fatal(err)
		}
		if v.State != "unknown" || v.Unresolved == nil || v.Unresolved.Reason != "MONITOR_EXPIRED" {
			t.Fatalf("deadline = %+v", v)
		}
		if held, _ := m.SessionGuard("ses_test"); !held {
			t.Fatal("guard released at MONITOR_EXPIRED")
		}
	})
}

func TestS2ValidationBeforeKeyReservationAndReplayOrder(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, time.Second, 2*time.Millisecond)
	defer m.Close()
	calls := 0
	validationErr := &Error{Code: "MODEL_UNAVAILABLE", Message: "live /config/providers read failed"}
	_, _, err := m.SendPrompt(context.Background(), f, PromptSpec{
		Session: "ses_test", Prompt: "p", Key: "s2-validation-key", Model: "p/a", Agent: "build",
		Validate: func(context.Context) error { calls++; return validationErr },
	})
	if err == nil || calls != 1 {
		t.Fatalf("validation = %v calls %d", err, calls)
	}
	if f.sends != 0 {
		t.Fatalf("a failed validation submitted %d prompts", f.sends)
	}
	m.mu.Lock()
	_, reserved := m.keys["ses_test\x00s2-validation-key"]
	m.mu.Unlock()
	if reserved {
		t.Fatal("a failed validation reserved the idempotency key")
	}

	// A new key validates once, then a replay with a different effective pair conflicts without a
	// second validation or prompt.
	calls = 0
	first, replay, err := m.SendPrompt(context.Background(), f, PromptSpec{
		Session: "ses_test", Prompt: "p", Key: "s2-replay-key", Model: "p/a", Agent: "build",
		Validate: func(context.Context) error { calls++; return nil },
	})
	if err != nil || replay || calls != 1 {
		t.Fatalf("first: %+v %v %v calls %d", first, replay, err, calls)
	}
	_, _, err = m.SendPrompt(context.Background(), f, PromptSpec{
		Session: "ses_test", Prompt: "p", Key: "s2-replay-key", Model: "p/b", Agent: "build",
		Validate: func(context.Context) error { calls++; return nil },
	})
	if err == nil || err.(*Error).Code != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("different pair = %v", err)
	}
	if calls != 1 {
		t.Fatalf("replay/conflict validated again: %d", calls)
	}
}

func TestS2PromptFingerprintIsLengthPrefixed(t *testing.T) {
	if promptFingerprint("a\x00b", "c", "") == promptFingerprint("a", "b\x00c", "") {
		t.Fatal("NUL-delimited collision")
	}
	if promptFingerprint("a", "p/a", "build") == promptFingerprint("a", "p/b", "build") {
		t.Fatal("fingerprint ignores the model")
	}
	if promptFingerprint("a", "p/a", "build") == promptFingerprint("a", "p/a", "plan") {
		t.Fatal("fingerprint ignores the agent")
	}
}

func TestS2TerminalAssistantErrorReleasesGuard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		m := NewWithTiming(f, 300*time.Second, time.Second)
		defer m.Close()
		x, _, err := m.SendPrompt(context.Background(), f, PromptSpec{
			Session: "ses_test", Prompt: "prompt", Key: "s2-terminal-error", Model: "p/a", Agent: "build",
		})
		if err != nil {
			t.Fatal(err)
		}
		complete(f, x.MessageID, "", `{"name":"APIError"}`)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			v, e := m.Snapshot(context.Background(), x.ID)
			if e == nil && v.State == "failed" {
				assertReleased(t, m)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		v, _ := m.Snapshot(context.Background(), x.ID)
		t.Fatalf("not failed: %+v", v)
	})
}
