package mcp

import (
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"strings"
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

// A job may name lower limits for one prompt; above the session's own the refusal says where they are set; OpenCode takes neither.
func TestAJobMayNameLowerLimitsAndNeverHigher(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	pol, _ := security.New([]string{t.TempDir()}, []string{"ses_none"})
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	e.s.Claude = limitsClaude{rightsClaude{f, map[string]string{"/srv/proj": "work"}}}
	ctx := context.Background()
	send := func(key string, a args) error {
		f.mu.Lock()
		f.state = "idle"
		f.mu.Unlock()
		a.SessionID, a.Prompt, a.IdempotencyKey = claudeGlobal, "p", key
		_, err := e.s.call(ctx, "send_prompt", a)
		return err
	}
	if err := send("key-job-limits-01", args{MaxTurns: 40, MaxMinutes: 30}); err != nil {
		t.Fatalf("lower limits refused: %v", err)
	}
	f.mu.Lock()
	got := f.lastJob
	f.mu.Unlock()
	if got != (claudecode.JobLimits{MaxTurns: 40, MaxMinutes: 30}) {
		t.Errorf("the executor got %+v", got)
	}
	if err := send("key-job-limits-02", args{MaxTurns: 300, MaxMinutes: 180}); err != nil {
		t.Errorf("the session's own limits are allowed: %v", err)
	}
	for name, a := range map[string]args{
		"turns above":   {MaxTurns: 301},
		"minutes above": {MaxMinutes: 181},
		"negative":      {MaxTurns: -1},
	} {
		err := send("key-job-limits-"+name[:3]+"x1", a)
		if errCodeOf(err) != "INVALID_INPUT" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := send("key-job-limits-03", args{MaxTurns: 301}); err == nil || !strings.Contains(err.Error(), "limits.claude_worker_max_turns") {
		t.Errorf("the refusal does not say where the limit is set: %v", err)
	}
	e.s.Claude = limitsClaude{rightsClaude{f, map[string]string{}}}
	if err := send("key-job-limits-04", args{MaxMinutes: 16}); err == nil || !strings.Contains(err.Error(), "limits.claude_run_max") {
		t.Errorf("a read session: %v", err)
	}
	e.s.Claude = rightsClaude{f, map[string]string{}} // an adapter that says no limits takes none
	if err := send("key-job-limits-05", args{MaxTurns: 3}); errCodeOf(err) != "INVALID_INPUT" {
		t.Errorf("no limits to lower: %v", err)
	}
}

func errCodeOf(err error) string {
	var x *execution.Error
	if errors.As(err, &x) {
		return x.Code
	}
	return ""
}

// RUN-ANSWERS (#3019): the answer of send_prompt names the limits of THIS run: the session's own where nothing is named, the lower ones where the job names them (the maintainer's rc.30: max_minutes 20 was
// answered with the session's 180).
func TestTheAnswerOfASendNamesTheLimitsOfThatRunTheLowerOnesIncluded(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	pol, _ := security.New([]string{t.TempDir()}, []string{"ses_none"})
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	e.s.Claude = limitsClaude{rightsClaude{f, map[string]string{"/srv/proj": "work"}}} // 300 turns, 180 minutes
	ctx := context.Background()
	for i, c := range []struct {
		name string
		a    args
		want execution.RunLimits
	}{
		{"nothing named", args{}, execution.RunLimits{MaxTurns: 300, MaxMinutes: 180}},
		{"a lower time", args{MaxMinutes: 20}, execution.RunLimits{MaxTurns: 300, MaxMinutes: 20}},
		{"lower turns", args{MaxTurns: 40}, execution.RunLimits{MaxTurns: 40, MaxMinutes: 180}},
		{"both", args{MaxTurns: 40, MaxMinutes: 20}, execution.RunLimits{MaxTurns: 40, MaxMinutes: 20}},
		{"the session's own named", args{MaxTurns: 300, MaxMinutes: 180}, execution.RunLimits{MaxTurns: 300, MaxMinutes: 180}},
	} {
		f.mu.Lock()
		f.state = "idle"
		f.mu.Unlock()
		a := c.a
		a.SessionID, a.Prompt, a.IdempotencyKey = claudeGlobal, "p", "key-run-answer-0"+string(rune('1'+i))
		x, err := e.s.call(ctx, "send_prompt", a)
		if err != nil || x.(execution.Execution).Limits == nil || *x.(execution.Execution).Limits != c.want {
			t.Errorf("%s: %+v %v (want %+v)", c.name, x, err, c.want)
		}
	}
	// get_session still says the session's own, whatever one job named
	if v, err := e.s.call(ctx, "get_session", args{SessionID: claudeGlobal}); err != nil || v.(Session).Limits == nil || *v.(Session).Limits != (execution.RunLimits{MaxTurns: 300, MaxMinutes: 180}) {
		t.Errorf("get_session: %+v %v", v, err)
	}
}

// the executor's word of the limits of the run reaches the client unchanged by get_execution_status, wait_execution and get_execution_result (RUN-ANSWERS, #3019).
type runLimitedClaude struct{ limitsClaude }

func (g runLimitedClaude) Get(id string) (execution.Execution, error) {
	x, err := g.limitsClaude.Get(id)
	x.Limits = &execution.RunLimits{MaxTurns: 7, MaxMinutes: 9}
	return x, err
}

// Send answers with what the executor said of the run it started: the Bridge does not put the session's limits over it.
func (g runLimitedClaude) Send(ctx context.Context, session, prompt, key, principal, model string) (execution.Execution, bool, error) {
	x, replay, err := g.limitsClaude.Send(ctx, session, prompt, key, principal, model)
	x.Limits = &execution.RunLimits{MaxTurns: 7, MaxMinutes: 9}
	return x, replay, err
}

// Wait is the executor's own: it ends when the run does (here at once, the fake's run having ended), with the same limits.
func (g runLimitedClaude) Wait(ctx context.Context, id string) (execution.Execution, error) {
	x, err := g.Get(id)
	x.State = "completed"
	return x, err
}

func TestStatusWaitAndResultSayTheLimitsOfTheRunTheExecutorNamed(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 5 })
	pol, _ := security.New([]string{t.TempDir()}, []string{"ses_none"})
	pol.Sessions[claudeGlobal] = true
	e.s.Policy = pol
	e.s.Claude = runLimitedClaude{limitsClaude{rightsClaude{f, map[string]string{"/srv/proj": "work"}}}}
	ctx := context.Background()
	x, err := e.s.call(ctx, "send_prompt", args{SessionID: claudeGlobal, Prompt: "p", IdempotencyKey: "key-run-status-001"})
	if err != nil {
		t.Fatal(err)
	}
	id := x.(execution.Execution).ID
	want := execution.RunLimits{MaxTurns: 7, MaxMinutes: 9}
	if x.(execution.Execution).Limits == nil || *x.(execution.Execution).Limits != want {
		t.Errorf("send_prompt over the executor's word: %+v", x)
	}
	st, err := e.s.call(ctx, "get_execution_status", args{ExecutionID: id})
	if err != nil || st.(execution.Execution).Limits == nil || *st.(execution.Execution).Limits != want {
		t.Errorf("get_execution_status: %+v %v", st, err)
	}
	rs, err := e.s.call(ctx, "get_execution_result", args{ExecutionID: id})
	if err != nil || rs.(ResultView).Execution.Limits == nil || *rs.(ResultView).Execution.Limits != want {
		t.Errorf("get_execution_result: %+v %v", rs, err)
	}
	w, err := e.s.call(ctx, "wait_execution", args{ExecutionID: id, Until: "attention", TimeoutS: 1})
	if err != nil || w.(WaitOutput).Execution.Limits == nil || *w.(WaitOutput).Execution.Limits != want {
		t.Errorf("wait_execution: %+v %v", w, err)
	}
}
