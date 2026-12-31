package mcp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/security"
)

// LIMITS-IN-CONSOLE (D228): an adapter that knows the console's value of a session's project says it for the session's own directory; a job may name less and never more, and the refusal
// says the value is the person's, set in the console.

type consoleLimitsClaude struct {
	rightsClaude
	mu    *sync.Mutex
	asked *[]string
	turns int
	mins  int
}

func (c consoleLimitsClaude) RunLimits(rights string) (int, int) { return 300, 180 } // what the adapter says without a directory

func (c consoleLimitsClaude) RunLimitsOf(dir, rights string) (int, int, bool) {
	c.mu.Lock()
	*c.asked = append(*c.asked, dir+"|"+rights)
	c.mu.Unlock()
	if rights == "work" {
		return c.turns, c.mins, true
	}
	return 20, 15, false
}

func TestTheConsolesValueIsToldForTheSessionsOwnDirectoryAndAJobNeverGoesAboveIt(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	pol, _ := security.New([]string{t.TempDir()}, []string{"ses_none"})
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	var mu sync.Mutex
	var asked []string
	e.s.Claude = consoleLimitsClaude{rightsClaude{f, map[string]string{"/srv/proj": "work"}}, &mu, &asked, 700, 600}
	ctx := context.Background()
	v, err := e.s.call(ctx, "get_session", args{SessionID: claudeGlobal})
	if err != nil || v.(Session).Limits == nil || *v.(Session).Limits != (execution.RunLimits{MaxTurns: 700, MaxMinutes: 600}) {
		t.Fatalf("get_session: %+v %v", v, err)
	}
	mu.Lock()
	got := strings.Join(asked, ",")
	mu.Unlock()
	if !strings.Contains(got, "/srv/proj|work") {
		t.Errorf("the adapter was not asked for the session's directory: %q", got)
	}
	send := func(key string, a args) error {
		f.mu.Lock()
		f.state = "idle"
		f.mu.Unlock()
		a.SessionID, a.Prompt, a.IdempotencyKey = claudeGlobal, "p", key
		_, err := e.s.call(ctx, "send_prompt", a)
		return err
	}
	if err := send("key-console-job-01", args{MaxTurns: 700, MaxMinutes: 600}); err != nil {
		t.Errorf("the console's own value is allowed: %v", err)
	}
	for name, a := range map[string]args{"steps above": {MaxTurns: 701}, "minutes above": {MaxMinutes: 601}} {
		err := send("key-console-job-"+name[:3]+"x2", a)
		if errCodeOf(err) != "INVALID_INPUT" || !strings.Contains(err.Error(), "How long agents work") {
			t.Errorf("%s: the refusal does not say the value is set in the console: %v", name, err)
		}
	}
	// the capabilities have no session directory: the adapter's own word without one
	c, err := e.s.call(ctx, "get_harness_capabilities", args{SessionID: claudeGlobal})
	if err != nil || c.(Capabilities).ClaudeCode.Limits == nil {
		t.Fatalf("capabilities: %+v %v", c, err)
	}
}
