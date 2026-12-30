package mcp

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/security"
)

// RUN-LIMITS (#2773, D224 (1) item 2): create_session, send_prompt, get_session and get_harness_capabilities say the limits of THIS session: turns and minutes, by its rights.

type limitsClaude struct {
	rightsClaude
}

func (limitsClaude) RunLimits(rights string) (int, int) {
	if rights == "work" {
		return 300, 180
	}
	return 20, 15
}

func TestTheLimitsOfASessionAreToldByTheFourCalls(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	pol, err := security.New([]string{t.TempDir()}, []string{"ses_none"})
	if err != nil {
		t.Fatal(err)
	}
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	ctx := context.Background()
	for _, tc := range []struct {
		rights    string
		turns, mn int
	}{{"work", 300, 180}, {"read", 20, 15}, {"", 20, 15}} {
		e.s.Claude = limitsClaude{rightsClaude{f, map[string]string{"/srv/proj": tc.rights}}}
		want := execution.RunLimits{MaxTurns: tc.turns, MaxMinutes: tc.mn}
		v, err := e.s.call(ctx, "get_session", args{SessionID: claudeGlobal})
		if err != nil || v.(Session).Limits == nil || *v.(Session).Limits != want {
			t.Errorf("get_session %q: %+v %v", tc.rights, v, err)
		}
		c, err := e.s.call(ctx, "get_harness_capabilities", args{SessionID: claudeGlobal})
		if err != nil || c.(Capabilities).ClaudeCode.Limits == nil || *c.(Capabilities).ClaudeCode.Limits != want {
			t.Errorf("capabilities %q: %+v %v", tc.rights, c, err)
		}
		f.mu.Lock()
		f.state = "idle" // the fake holds the session busy after a send
		f.mu.Unlock()
		x, err := e.s.call(ctx, "send_prompt", args{SessionID: claudeGlobal, Prompt: "p", IdempotencyKey: "key-limits-" + tc.rights + "-0001"})
		if err != nil || x.(execution.Execution).Limits == nil || *x.(execution.Execution).Limits != want {
			t.Errorf("send_prompt %q: %+v %v", tc.rights, x, err)
		}
	}
	// an adapter that cannot say tells nothing
	e.s.Claude = rightsClaude{f, map[string]string{"/srv/proj": "work"}}
	if v, err := e.s.call(ctx, "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Limits != nil {
		t.Errorf("an adapter with no limits: %+v %v", v, err)
	}
	// create_session
	e.s.Policy = nil
	e.s.Claude = limitsClaude{rightsClaude{f, map[string]string{}}}
	f.res.Rights = "work"
	out, err := e.s.call(ctx, "create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-limits-1"})
	if err != nil {
		t.Fatal(err)
	}
	if l := out.(CreateOutput).Limits; l == nil || l.MaxTurns != 300 || l.MaxMinutes != 180 {
		t.Errorf("create_session limits %+v", l)
	}
}

type zeroLimitsClaude struct{ rightsClaude }

func (zeroLimitsClaude) RunLimits(string) (int, int) { return 0, 15 }

func TestAnAdapterThatSaysAZeroLimitTellsNone(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	pol, _ := security.New([]string{t.TempDir()}, []string{"ses_none"})
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	e.s.Claude = zeroLimitsClaude{rightsClaude{f, map[string]string{}}}
	if v, err := e.s.call(context.Background(), "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Limits != nil {
		t.Errorf("%+v %v", v, err)
	}
}
