package runner

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// LOGIN-ENDED (#2951): a run that ends because the Claude login ended has its own word; only the CLI's own fields say it, never a word of an agent.

func loginHarness(t *testing.T) *harness {
	t.Helper()
	return newHarness(t, func(c *Config, _ *claudecode.StoreConfig) { c.LoginEnds = claudecode.NewLoginEnds() })
}

func TestARunWhoseLoginEndedHasItsOwnWordAndTheSentenceSaysWhereToSignIn(t *testing.T) {
	i := 0
	for name, tc := range map[string]struct {
		pre  string         // an event between init and result
		mods map[string]any // the result line
	}{
		"the result's own 401":            {"", map[string]any{"subtype": "success", "is_error": true, "api_error_status": 401, "result": "Invalid API key"}},
		"an assistant error and a result": {`{"type":"assistant","error":"authentication_failed","session_id":"%UUID%","message":{"role":"assistant","content":[{"type":"text","text":"Please run /login"}]}}`, map[string]any{"subtype": "success", "is_error": true}},
		"the CLI's sentence in an error":  {"", map[string]any{"subtype": "success", "is_error": true, "result": "Login expired · Sign in again to continue"}},
		"the time limit sentence":         {"", map[string]any{"subtype": "success", "is_error": true, "result": "Login reached its time limit · Please run /login"}},
	} {
		i++
		h := loginHarness(t)
		x := h.mustSend(1, "p", fmt.Sprintf("key-login-ended-%03d", i))
		c := h.next(1)
		c.emit(h.initLine(1))
		if tc.pre != "" {
			c.emit(strings.ReplaceAll(tc.pre, "%UUID%", h.uuid(1)))
		}
		c.emit(h.resultLine(1, tc.mods))
		c.finish(Exit{Code: 1})
		x = h.wait(x.ID)
		if x.StopReason != claudecode.LoginEndedWord || x.State != "failed" {
			t.Errorf("%s: state %q stop_reason %q (%q)", name, x.State, x.StopReason, x.Error)
		}
		for _, want := range []string{"claude_login_ended: ", "the Claude login ended, so the run stopped", "kept in the agent's copy", "run `claude`", "/login", "send another prompt"} {
			if !strings.Contains(x.Error, want) {
				t.Errorf("%s: error %q lacks %q", name, x.Error, want)
			}
		}
		if got := h.cfg.LoginEnds.Ended(); len(got) != 1 || got[0].Login != claudecode.LoginHost {
			t.Errorf("%s: the ended logins are %+v, want the host's", name, got)
		}
	}
}

// What is not the CLI's own word is not an ended login: an agent that writes "please run /login" in an ordinary answer, a 403, an api_retry with a 401 that the CLI goes on from.
func TestAnAgentsOwnWordsAndOtherErrorsAreNotAnEndedLogin(t *testing.T) {
	i := 0
	for name, tc := range map[string]struct {
		pre  string
		mods map[string]any
	}{
		"an answer that says it, not an error": {"", map[string]any{"result": "Please run /login, login expired"}},
		"an assistant text that says it":       {`{"type":"assistant","session_id":"%UUID%","message":{"role":"assistant","content":[{"type":"text","text":"Please run /login"}]}}`, map[string]any{"subtype": "error_during_execution", "is_error": true}},
		"a 403":                                {"", map[string]any{"subtype": "error_during_execution", "is_error": true, "api_error_status": 403}},
		"another assistant error":              {`{"type":"assistant","error":"rate_limit","session_id":"%UUID%","message":{"role":"assistant","content":[]}}`, map[string]any{"subtype": "error_during_execution", "is_error": true}},
		"a retry with a 401 and a failure":     {`{"type":"system","subtype":"api_retry","session_id":"%UUID%","attempt":1,"max_retries":3,"retry_delay_ms":100,"error_status":401,"error":"authentication_failed"}`, map[string]any{"subtype": "error_during_execution", "is_error": true}},
	} {
		i++
		h := loginHarness(t)
		x := h.mustSend(1, "p", fmt.Sprintf("key-no-login-%03d", i))
		c := h.next(1)
		c.emit(h.initLine(1))
		if tc.pre != "" {
			c.emit(strings.ReplaceAll(tc.pre, "%UUID%", h.uuid(1)))
		}
		c.emit(h.resultLine(1, tc.mods))
		c.finish(Exit{Code: 0})
		x = h.wait(x.ID)
		if x.StopReason != "" || strings.Contains(x.Error, "login") {
			t.Errorf("%s: stop_reason %q error %q", name, x.StopReason, x.Error)
		}
		if got := h.cfg.LoginEnds.Ended(); len(got) != 0 {
			t.Errorf("%s: a login is said to have ended: %+v", name, got)
		}
	}
}

// Once for each login and not once for each agent; the next start for the login says it before a run is spent, once; a run that works clears it.
func TestTheNextStartOfAnEndedLoginIsRefusedOnceBeforeARunIsSpentAndAWorkingRunClearsIt(t *testing.T) {
	h := loginHarness(t)
	x1, x2 := h.mustSend(1, "p", "key-login-once-001"), h.mustSend(2, "p", "key-login-once-002") // two agents running at once, one login
	c1, c2 := h.next(1), h.next(2)
	for n, c := range map[int]*fakeChild{1: c1, 2: c2} {
		c.emit(h.initLine(n))
		c.emit(h.resultLine(n, map[string]any{"subtype": "success", "is_error": true, "api_error_status": 401}))
		c.finish(Exit{Code: 1})
	}
	for _, x := range []execution.Execution{x1, x2} {
		if y := h.wait(x.ID); y.StopReason != claudecode.LoginEndedWord {
			t.Fatalf("run %s: %q %q", x.ID, y.StopReason, y.Error)
		}
	}
	if got := h.cfg.LoginEnds.Ended(); len(got) != 1 {
		t.Fatalf("two agents, one login, got %+v", got)
	}
	spent := h.sp.count()
	x, _, err := h.send(3, "again", "key-login-once-003")
	if err != nil {
		t.Fatal(err)
	}
	x = h.wait(x.ID)
	if h.sp.count() != spent {
		t.Fatalf("a run was spent on a login that ended: %d, was %d", h.sp.count(), spent)
	}
	if x.State != "failed" || x.StopReason != claudecode.LoginEndedWord || x.LocalFailure == nil {
		t.Fatalf("the refused start: %q %q %+v", x.State, x.StopReason, x.LocalFailure)
	}
	for _, want := range []string{"claude_login_ended: ", "no run was started", "run `claude`", "the next start tries once more"} {
		if !strings.Contains(x.Error, want) {
			t.Errorf("the refusal %q lacks %q", x.Error, want)
		}
	}
	if got := h.cfg.LoginEnds.Ended(); len(got) != 1 || !got[0].Told {
		t.Errorf("after the refusal: %+v, want it listed and told", got)
	}
	// the start after it is let through; a run that works clears the login
	y := h.mustSend(3, "once more", "key-login-once-004")
	c := h.next(3)
	c.emit(h.initLine(3))
	c.emit(h.resultLine(3, nil))
	c.finish(Exit{Code: 0})
	if z := h.wait(y.ID); z.State != "completed" || z.StopReason != "" {
		t.Fatalf("the run after the refusal: %q %q %q", z.State, z.StopReason, z.Error)
	}
	if got := h.cfg.LoginEnds.Ended(); len(got) != 0 {
		t.Errorf("a run that worked left %+v", got)
	}
}

// A run that ends the login again after the refusal is a new ending: the next start is refused once more.
func TestALoginThatEndsAgainIsRefusedAgain(t *testing.T) {
	h := loginHarness(t)
	h.cfg.LoginEnds.Mark(claudecode.LoginHost, time.Now())
	if !h.cfg.LoginEnds.Refuse(claudecode.LoginHost) || h.cfg.LoginEnds.Refuse(claudecode.LoginHost) {
		t.Fatal("the first start is refused, the second let through")
	}
	h.cfg.LoginEnds.Mark(claudecode.LoginHost, time.Now())
	if !h.cfg.LoginEnds.Refuse(claudecode.LoginHost) {
		t.Error("a new ending was not refused")
	}
	var none *claudecode.LoginEnds
	none.Mark("x", time.Now())
	if none.Refuse("x") || len(none.Ended()) != 0 {
		t.Error("a nil record remembers something")
	}
}

// The login of a run is one word for the credentials it uses, never the agent.
func TestTheLoginOfARunIsTheCredentialsItUses(t *testing.T) {
	for name, tc := range map[string]struct {
		r    *run
		want string
	}{
		"a host run":      {&run{}, claudecode.LoginHost},
		"a worker run":    {&run{worker: &claudecode.WorkerRun{}}, claudecode.LoginWorker},
		"a container run": {&run{ctr: &ContainerView{}}, claudecode.LoginContainer},
		"both":            {&run{ctr: &ContainerView{}, worker: &claudecode.WorkerRun{}}, claudecode.LoginContainer},
	} {
		if got := tc.r.loginKey(); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		for _, ran := range []bool{true, false} {
			if s := LoginSentence(tc.want, ran); !strings.Contains(s, "the Claude login ended") || strings.Contains(s, "\n") {
				t.Errorf("%s: sentence %q", name, s)
			}
		}
	}
	if !strings.Contains(LoginSentence(claudecode.LoginContainer, true), "Connections card") || !strings.Contains(LoginSentence(claudecode.LoginWorker, true), "`cirak worker`") || !strings.Contains(LoginSentence(claudecode.LoginHost, true), "/login") {
		t.Error("a login's sentence does not say where to sign in")
	}
}
