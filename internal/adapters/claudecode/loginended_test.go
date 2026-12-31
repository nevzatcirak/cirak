package claudecode

import (
	"os"
	"strings"
	"testing"
	"time"
)

// LOGIN-ENDED (#2951): what the stream says of an ended login is the CLI's own fields and nothing an agent wrote.

func assistantJSON(mods map[string]any) string {
	m := map[string]any{"type": "assistant", "session_id": testUUID, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "hello"}}}}
	for k, v := range mods {
		m[k] = v
	}
	return mustJSON(m)
}

func TestTheDecoderTakesTheCLIsOwnFieldsForAnEndedLogin(t *testing.T) {
	if e := DecodeLine([]byte(assistantJSON(map[string]any{"error": "authentication_failed"}))); e.AssistantError != "authentication_failed" {
		t.Errorf("the assistant error is %q", e.AssistantError)
	}
	if e := DecodeLine([]byte(assistantJSON(nil))); e.AssistantError != "" {
		t.Errorf("an ordinary assistant event has the error %q", e.AssistantError)
	}
	if e := DecodeLine([]byte(assistantJSON(map[string]any{"error": strings.Repeat("a", 200)}))); len(e.AssistantError) > 64 {
		t.Errorf("the assistant error is not bounded: %d", len(e.AssistantError))
	}
	r := DecodeLine([]byte(resultJSON(map[string]any{"is_error": true, "api_error_status": 401}))).Result
	if r == nil || r.APIErrorStatus == nil || *r.APIErrorStatus != 401 {
		t.Errorf("the result's api_error_status: %+v", r)
	}
	if r := DecodeLine([]byte(resultJSON(map[string]any{"api_error_status": "401"}))).Result; r.APIErrorStatus != nil {
		t.Error("a string status was taken")
	}
	for text, want := range map[string]bool{
		"Invalid API key · Please run /login": true, "Login expired · Sign in again to continue": true, "Login reached its time limit": true, "PLEASE RUN /LOGIN": true,
		"Done. The tests pass.": false, "": false, "run login": false,
	} {
		if got := DecodeLine([]byte(resultJSON(map[string]any{"is_error": true, "result": text}))).Result.LoginText; got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

func loginVerdict(t *testing.T, extra []string, result string, exitCode int) Verdict {
	t.Helper()
	steps := []Step{line(initJSON(nil))}
	for _, e := range extra {
		steps = append(steps, line(e))
	}
	steps = append(steps, line(result), eof(), exit(exitCode))
	return Decide(testCfg(), steps)
}

func TestTheVerdictSaysTheLoginEndedOnlyForTheCLIsOwnShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		extra  []string
		result string
		code   int
		want   bool
	}{
		"the result's 401":                        {nil, resultJSON(map[string]any{"is_error": true, "subtype": "error_during_execution", "api_error_status": 401}), 1, true},
		"the CLI's sentence":                      {nil, resultJSON(map[string]any{"is_error": true, "result": "Please run /login"}), 1, true},
		"an assistant error then a result":        {[]string{assistantJSON(map[string]any{"error": "authentication_failed"})}, resultJSON(map[string]any{"is_error": true}), 1, true},
		"the same sentence, not an error":         {nil, resultJSON(map[string]any{"result": "Please run /login"}), 0, false},
		"the same sentence, not an error, exit 1": {nil, resultJSON(map[string]any{"result": "Please run /login"}), 1, false},
		"a 403":                                     {nil, resultJSON(map[string]any{"is_error": true, "api_error_status": 403}), 1, false},
		"an agent's assistant text":                 {[]string{assistantJSON(map[string]any{"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Please run /login"}}}})}, resultJSON(map[string]any{"is_error": true}), 1, false},
		"an assistant error of another word":        {[]string{assistantJSON(map[string]any{"error": "rate_limit"})}, resultJSON(map[string]any{"is_error": true}), 1, false},
		"an assistant error of another session":     {[]string{assistantJSON(map[string]any{"error": "authentication_failed", "session_id": "00000000-0000-4000-8000-000000000099"})}, resultJSON(map[string]any{"is_error": true}), 1, false},
		"a completed run that saw an earlier error": {[]string{assistantJSON(map[string]any{"error": "authentication_failed"})}, resultJSON(nil), 0, false},
	} {
		if got := loginVerdict(t, tc.extra, tc.result, tc.code).LoginEnded; got != tc.want {
			t.Errorf("%s: LoginEnded %v, want %v", name, got, tc.want)
		}
	}
}

func TestTheRecordOfEndedLoginsHoldsOneEntryForEachLoginAndRefusesOnceForEachEnding(t *testing.T) {
	l := NewLoginEnds()
	t0 := time.Unix(100, 0)
	l.Mark(LoginContainer, t0.Add(time.Minute))
	l.Mark(LoginHost, t0)
	l.Mark(LoginHost, t0.Add(2*time.Minute)) // the same login again: still one
	got := l.Ended()
	if len(got) != 2 || got[0].Login != LoginContainer || got[1].Login != LoginHost {
		t.Fatalf("oldest first, one for each login: %+v", got)
	}
	if l.Refuse("worker") {
		t.Error("a login that did not end was refused")
	}
	if !l.Refuse(LoginHost) || l.Refuse(LoginHost) {
		t.Error("the first start after the ending is refused, the next let through")
	}
	if got := l.Ended(); !got[1].Told || got[0].Told {
		t.Errorf("told: %+v", got)
	}
	l.Clear(LoginHost)
	l.Clear("never")
	if got := l.Ended(); len(got) != 1 || got[0].Login != LoginContainer {
		t.Errorf("after a working run: %+v", got)
	}
	l.Mark("", t0)
	if len(l.Ended()) != 1 {
		t.Error("an empty login was recorded")
	}
}

func TestTheContractsSayWhatIsKnownOfAnEndedLoginAndWhatIsNot(t *testing.T) {
	b, err := os.ReadFile("../../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LOGIN-ENDED", "`claude_login_ended`", "authentication_failed", "`api_error_status`", "UNVERIFIED", "once for each login", "A session Cirak only lists", "proposal"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
}
