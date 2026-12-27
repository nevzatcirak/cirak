package projects

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// PUB-3: the three publishing routes of the projects socket. Every rule of the gate is applied again here (a same-UID process can reach the socket); the token's value reaches the store once and is
// in no answer and no audit line.

const (
	tokVal   = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyzABCDEF"
	tokBody  = `{"action":"set","value":"` + tokVal + `","expires":"2027-02-01"}`
	swBody   = `{"on":true,"one_repository":true,"main_ruleset":true}`
	projBody = `{"on":true,"public_ok":true}`
)

type refusal string

func (r refusal) Error() string        { return string(r) }
func (r refusal) ClosedReason() string { return string(r) }

type fakePub struct {
	calls  []string
	err    error
	forgot int
}

func (f *fakePub) SetToken(token, expires, op string) error {
	f.calls = append(f.calls, "token:"+token+":"+expires+":"+op)
	return f.err
}
func (f *fakePub) ClearToken(op string) error { f.calls = append(f.calls, "clear:"+op); return f.err }
func (f *fakePub) SetOperator(on, one, main bool, op string) error {
	f.calls = append(f.calls, "operator:"+boolS(on)+boolS(one)+boolS(main)+":"+op)
	return f.err
}
func (f *fakePub) SetProject(name string, on, pub bool, op string) error {
	f.calls = append(f.calls, "project:"+name+":"+boolS(on)+boolS(pub)+":"+op)
	return f.err
}
func (f *fakePub) Forget(name, ws, agent, op string) (int, error) {
	f.calls = append(f.calls, "forget:"+name+":"+ws+":"+agent+":"+op)
	return f.forgot, f.err
}

func boolS(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func pubHarness(t *testing.T, pub PublishAdmin) *consoleHarness {
	t.Helper()
	cfg, _ := testConfig(t)
	ch := &consoleHarness{t: t, reg: open(t, cfg, true), onb: &fakeOnboarder{}}
	ch.h = NewConsoleHandlerWithPublish(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) }, nil, nil, pub)
	if w, _ := ch.do(creq{target: "/projects", body: regBody}); w.Code != 200 && w.Code != 201 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	ch.audit = nil
	return ch
}

func TestThePublishingRoutesRefuseEveryMalformedRequestWithoutTouchingTheStore(t *testing.T) {
	routes := []struct{ target, body string }{{"/publish/token", tokBody}, {"/publish/switch", swBody}, {"/projects/shyntr/publish", projBody}}
	for _, r := range routes {
		for _, c := range []struct {
			name string
			c    creq
			want int
		}{
			{"GET", creq{method: "GET", target: r.target}, 405},
			{"PUT", creq{method: "PUT", target: r.target, body: r.body}, 405},
			{"a query", creq{target: r.target + "?a=1", body: r.body}, 400},
			{"no operator", creq{target: r.target, body: r.body, noOperator: true}, 403},
			{"a bad operator", creq{target: r.target, body: r.body, operator: "no body"}, 403},
			{"text/plain", creq{target: r.target, body: r.body, ctype: "text/plain"}, 415},
			{"no content type", creq{target: r.target, body: r.body, ctype: "-"}, 415},
			{"too big", creq{target: r.target, body: `{"x":"` + strings.Repeat("a", 5000) + `"}`}, 413},
			{"empty", creq{target: r.target, body: ``}, 400},
			{"an unknown field", creq{target: r.target, body: strings.Replace(r.body, "}", `,"z":1}`, 1)}, 400},
			{"data after the object", creq{target: r.target, body: r.body + ` {}`}, 400},
		} {
			f := &fakePub{}
			ch := pubHarness(t, f)
			c.c.target = firstNonEmpty(c.c.target, r.target)
			if w, _ := ch.do(c.c); w.Code != c.want {
				t.Errorf("%s %s: %d, want %d (%s)", r.target, c.name, w.Code, c.want, w.Body.String())
			}
			if len(f.calls) != 0 {
				t.Errorf("%s %s: the store was called: %v", r.target, c.name, f.calls)
			}
		}
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func TestAPublishingBodyIsDecodedStrictly(t *testing.T) {
	type tc struct{ body, reason string }
	for _, c := range []tc{
		{`{"action":"set","value":"` + tokVal + `","expires":"2027-02-01"}`, ""},
		{`{"action":"clear"}`, ""},
		{`{"action":"clear","expires":"2027-02-01"}`, "body"},
		{`{"action":"set","value":"` + tokVal + `"}`, "expires"},
		{`{"action":"set","expires":"2027-02-01"}`, "value"},
		{`{"action":"set","value":"short","expires":"2027-02-01"}`, "value"},
		{`{"action":"set","value":"` + tokVal + `\n","expires":"2027-02-01"}`, "value"},
		{`{"action":"set","value":"` + tokVal + `","expires":"2027-2-1"}`, "expires"},
		{`{"action":"swap"}`, "action"},
		{`{"action":"set","action":"set"}`, "body"},
	} {
		if _, reason := DecodePublishToken([]byte(c.body)); reason != c.reason {
			t.Errorf("token %s: %q, want %q", c.body, reason, c.reason)
		}
	}
	for _, c := range []tc{
		{`{"on":true}`, ""}, {`{"on":false}`, ""}, {swBody, ""}, {`{"on":true,"one_repository":false}`, ""},
		{`{"on":false,"one_repository":true}`, "body"}, {`{"on":false,"main_ruleset":false}`, "body"}, {`{"on":1}`, "on"}, {`{}`, "on"}, {`{"on":true,"main_ruleset":"yes"}`, "body"},
	} {
		if _, reason := DecodePublishSwitch([]byte(c.body)); reason != c.reason {
			t.Errorf("switch %s: %q, want %q", c.body, reason, c.reason)
		}
	}
	for _, c := range []tc{
		{`{"on":true}`, ""}, {projBody, ""}, {`{"on":false}`, ""}, {`{"on":false,"public_ok":false}`, "body"}, {`{"on":false,"public_ok":true}`, "body"}, {`{"public_ok":true}`, "on"}, {`{"on":null}`, "on"},
	} {
		if _, reason := DecodePublishProject([]byte(c.body)); reason != c.reason {
			t.Errorf("project %s: %q, want %q", c.body, reason, c.reason)
		}
	}
}

func TestTheStoreReceivesExactlyWhatWasValidatedAndTheAuditNamesNoValue(t *testing.T) {
	f := &fakePub{}
	ch := pubHarness(t, f)
	for _, c := range []struct{ target, body, call, event, outcome string }{
		{"/publish/token", tokBody, "token:" + tokVal + ":2027-02-01:nevzatcirak", "publish_token", "token_set"},
		{"/publish/token", `{"action":"clear"}`, "clear:nevzatcirak", "publish_token", "token_cleared"},
		{"/publish/switch", swBody, "operator:111:nevzatcirak", "publish_switch", "switched_on"},
		{"/publish/switch", `{"on":false}`, "operator:000:nevzatcirak", "publish_switch", "switched_off"},
		{"/projects/shyntr/publish", projBody, "project:shyntr:11:nevzatcirak", "project_publish", "switched_on"},
		{"/projects/shyntr/publish", `{"on":false}`, "project:shyntr:00:nevzatcirak", "project_publish", "switched_off"},
	} {
		f.calls, ch.audit = nil, nil
		w, out := ch.do(creq{target: c.target, body: c.body})
		if w.Code != 200 || len(f.calls) != 1 || f.calls[0] != c.call {
			t.Fatalf("%s %s: %d %v", c.target, c.body, w.Code, f.calls)
		}
		if len(ch.audit) != 1 || ch.audit[0].Event != c.event || ch.audit[0].Outcome != c.outcome || ch.audit[0].Operator != "nevzatcirak" {
			t.Errorf("%s: audit %+v", c.target, ch.audit)
		}
		if strings.Contains(w.Body.String(), tokVal) || out["token"] == tokVal {
			t.Errorf("%s: the answer holds the token", c.target)
		}
		for _, a := range ch.audit {
			if strings.Contains(a.Event+a.Route+a.Project+a.Remote+a.Outcome+a.Code+a.Reason+a.KeyHash, "github_pat") {
				t.Errorf("%s: the audit holds the token: %+v", c.target, a)
			}
		}
	}
}

func TestAStoreRefusalIsAnsweredWithItsClosedReasonOnly(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
		reason string
	}{
		{refusal("same_user_unstated"), 400, "INVALID_INPUT", "same_user_unstated"},
		{refusal("classic_token"), 400, "INVALID_INPUT", "classic_token"},
		{refusal("bad_expiry"), 400, "INVALID_INPUT", "bad_expiry"},
		{refusal("no_store"), 403, "FORBIDDEN", "no_store"},
		{refusal("store"), 500, "INTERNAL", "store"},
		{refusal("project_unknown"), 404, "NOT_FOUND", "project_unknown"},
		{refusal("Bad Reason With Spaces"), 500, "INTERNAL", ""},
		{errors.New("open /srv/secret/token: permission denied " + tokVal), 500, "INTERNAL", ""},
	} {
		f := &fakePub{err: c.err}
		ch := pubHarness(t, f)
		w, out := ch.do(creq{target: "/publish/token", body: tokBody})
		if w.Code != c.status || out["error_code"] != c.code || (c.reason != "" && out["reason"] != c.reason) || (c.reason == "" && out["reason"] != nil) {
			t.Errorf("%v: %d %s", c.err, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "github_pat") {
			t.Errorf("%v: the answer leaks: %s", c.err, w.Body.String())
		}
		if len(ch.audit) != 1 || ch.audit[0].Outcome != "refused" || strings.Contains(ch.audit[0].Reason+ch.audit[0].Code, "github_pat") {
			t.Errorf("%v: audit %+v", c.err, ch.audit)
		}
	}
}

func TestWithoutAStoreTheThreeRoutesAreForbidden(t *testing.T) {
	ch := pubHarness(t, nil)
	for _, r := range []struct{ target, body string }{{"/publish/token", tokBody}, {"/publish/switch", swBody}, {"/projects/shyntr/publish", projBody}} {
		w, out := ch.do(creq{target: r.target, body: r.body})
		if w.Code != http.StatusForbidden || out["reason"] != "publish_disabled" {
			t.Errorf("%s: %d %s", r.target, w.Code, w.Body.String())
		}
	}
}

func TestAProjectSwitchNamesARegisteredProjectOnly(t *testing.T) {
	f := &fakePub{}
	ch := pubHarness(t, f)
	w, out := ch.do(creq{target: "/projects/nothere/publish", body: projBody})
	if w.Code != http.StatusNotFound || out["reason"] != "project_unknown" || len(f.calls) != 0 {
		t.Fatalf("%d %s %v", w.Code, w.Body.String(), f.calls)
	}
	_ = httptest.NewRecorder
}

const forgetBody = `{"workspace":"main","agent":"a1"}`

func TestForgetTakesBothNamesInTheirShapesAndNothingElse(t *testing.T) {
	for _, c := range []struct{ body, reason string }{
		{forgetBody, ""}, {`{"workspace":"main"}`, "body"}, {`{"agent":"a1"}`, "body"}, {`{"workspace":"main","agent":"a1","x":1}`, "body"},
		{`{"workspace":"Main","agent":"a1"}`, "name"}, {`{"workspace":"main","agent":"a/1"}`, "name"}, {`{"workspace":"main","agent":"` + strings.Repeat("a", 17) + `"}`, "name"},
		{`{"workspace":"","agent":"a1"}`, "name"}, {`{"workspace":"main","agent":"..\n"}`, "name"}, {`{"workspace":1,"agent":"a1"}`, "name"},
	} {
		if _, reason := DecodePublishForget([]byte(c.body)); reason != c.reason {
			t.Errorf("%s: %q, want %q", c.body, reason, c.reason)
		}
	}
}

func TestForgetReachesTheStoreOnlyForARegisteredProjectAndSaysWhenThereWasNothing(t *testing.T) {
	f := &fakePub{forgot: 1}
	ch := pubHarness(t, f)
	w, out := ch.do(creq{target: "/projects/shyntr/publish/forget", body: forgetBody})
	if w.Code != 200 || len(f.calls) != 1 || f.calls[0] != "forget:shyntr:main:a1:nevzatcirak" || out["forgotten"] != float64(1) {
		t.Fatalf("%d %s %v", w.Code, w.Body.String(), f.calls)
	}
	if len(ch.audit) != 1 || ch.audit[0].Event != "project_publish_forget" || ch.audit[0].Outcome != "forgotten" || ch.audit[0].Project != "shyntr" {
		t.Errorf("audit %+v", ch.audit)
	}
	f.calls, f.forgot = nil, 0
	if w, out := ch.do(creq{target: "/projects/shyntr/publish/forget", body: forgetBody}); w.Code != 404 || out["reason"] != "not_recorded" {
		t.Errorf("nothing to forget: %d %s", w.Code, w.Body.String())
	}
	f.calls = nil
	if w, out := ch.do(creq{target: "/projects/nothere/publish/forget", body: forgetBody}); w.Code != 404 || out["reason"] != "project_unknown" || len(f.calls) != 0 {
		t.Errorf("an unknown project: %d %s %v", w.Code, w.Body.String(), f.calls)
	}
	f.err = refusal("busy")
	if w, out := ch.do(creq{target: "/projects/shyntr/publish/forget", body: forgetBody}); w.Code != 409 || out["reason"] != "busy" {
		t.Errorf("busy: %d %s", w.Code, w.Body.String())
	}
	if w, out := pubHarness(t, nil).do(creq{target: "/projects/shyntr/publish/forget", body: forgetBody}); w.Code != 403 || out["reason"] != "publish_disabled" {
		t.Errorf("no store: %d %s", w.Code, w.Body.String())
	}
}
