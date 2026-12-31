package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// ADR-033 S5 (D55 Q1): the projects socket's handler. It serves exactly two POST routes, `/projects` (register) and `/projects/<name>/onboard`, over the
// registry and the onboarding service of the Bridge. A same-UID process can reach the socket without the gate, so every rule the gate applies is applied
// here again: the method, the path, no query, one content type, a 4 KiB body, no unknown field, a valid operator login and a valid idempotency key.
// Nothing here deletes, edits a trust flag, or takes a URL, a path or a credential.

type fakeOnboarder struct {
	mu    sync.Mutex
	calls []OnboardInput
	out   OnboardResult
	err   error
}

func (f *fakeOnboarder) Onboard(_ context.Context, in OnboardInput) (OnboardResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	return f.out, f.err
}

type consoleHarness struct {
	t     *testing.T
	reg   *Registry
	onb   *fakeOnboarder
	h     http.Handler
	audit []ConsoleAudit
}

func newConsoleHarness(t *testing.T, writer bool) *consoleHarness {
	t.Helper()
	cfg, _ := testConfig(t)
	ch := &consoleHarness{t: t, reg: open(t, cfg, writer), onb: &fakeOnboarder{}}
	ch.h = NewConsoleHandler(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) })
	return ch
}

type creq struct {
	method, target, ctype, body, operator string
	noOperator                            bool
	extra                                 map[string]string
}

func (ch *consoleHarness) do(c creq) (*httptest.ResponseRecorder, map[string]any) {
	ch.t.Helper()
	if c.method == "" {
		c.method = http.MethodPost
	}
	if c.ctype == "" {
		c.ctype = "application/json"
	}
	if c.target == "" {
		c.target = "/projects"
	}
	r := httptest.NewRequest(c.method, c.target, strings.NewReader(c.body))
	if c.ctype != "-" {
		r.Header.Set("Content-Type", c.ctype)
	}
	if !c.noOperator {
		op := c.operator
		if op == "" {
			op = "nevzatcirak"
		}
		r.Header.Set("X-Cirak-Operator", op)
	}
	for k, v := range c.extra {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	ch.h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

const (
	regBody = `{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["opencode"],"idempotency_key":"key-0000-0001"}`
	onbBody = `{"idempotency_key":"key-0000-0002"}`
)

func TestConsoleHandlerRefusesEveryMalformedRequestWithoutTouchingAnything(t *testing.T) {
	big := `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001","pad":"` + strings.Repeat("x", 5000) + `"}`
	cases := []struct {
		name   string
		req    creq
		status int
		code   string
	}{
		{"GET /projects", creq{method: "GET", target: "/projects"}, 405, "METHOD_NOT_ALLOWED"},
		{"PUT /projects", creq{method: "PUT", target: "/projects", body: regBody}, 405, "METHOD_NOT_ALLOWED"},
		{"DELETE a project", creq{method: "DELETE", target: "/projects/shyntr"}, 404, "NOT_FOUND"},
		{"PATCH onboard", creq{method: "PATCH", target: "/projects/shyntr/onboard", body: onbBody}, 405, "METHOD_NOT_ALLOWED"},
		{"unlisted path", creq{target: "/projects/shyntr", body: regBody}, 404, "NOT_FOUND"},
		{"unlisted path 2", creq{target: "/admin", body: regBody}, 404, "NOT_FOUND"},
		{"extra segment", creq{target: "/projects/shyntr/onboard/x", body: onbBody}, 404, "NOT_FOUND"},
		{"trailing slash", creq{target: "/projects/", body: regBody}, 404, "NOT_FOUND"},
		{"upper-case name in the path", creq{target: "/projects/SHYNTR/onboard", body: onbBody}, 404, "NOT_FOUND"},
		{"dot-dot name in the path", creq{target: "/projects/../onboard", body: onbBody}, 404, "NOT_FOUND"},
		{"a query", creq{target: "/projects?x=1", body: regBody}, 400, "INVALID_INPUT"},
		{"an empty query mark", creq{target: "/projects?", body: regBody}, 400, "INVALID_INPUT"},
		{"no content type", creq{ctype: "-", body: regBody}, 415, "INVALID_INPUT"},
		{"form content type", creq{ctype: "application/x-www-form-urlencoded", body: regBody}, 415, "INVALID_INPUT"},
		{"json with a charset", creq{ctype: "application/json; charset=utf-8", body: regBody}, 415, "INVALID_INPUT"},
		{"upper-case json", creq{ctype: "Application/JSON", body: regBody}, 415, "INVALID_INPUT"},
		{"text/plain", creq{ctype: "text/plain", body: regBody}, 415, "INVALID_INPUT"},
		{"a body over 4 KiB", creq{body: big}, 413, "INVALID_INPUT"},
		{"an unknown field (a trust flag)", creq{body: `{"name":"shyntr","remote":"shyntr/shyntr","trust_instructions":true,"idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"an unknown field (a url)", creq{body: `{"name":"shyntr","remote":"shyntr/shyntr","url":"https://x.test/a.git","idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"a duplicate key", creq{body: `{"name":"a","name":"b","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"trailing data", creq{body: regBody + `{}`}, 400, "INVALID_INPUT"},
		{"not json", creq{body: `name=shyntr`}, 400, "INVALID_INPUT"},
		{"an empty body", creq{body: ``}, 400, "INVALID_INPUT"},
		{"a null body", creq{body: `null`}, 400, "INVALID_INPUT"},
		{"an array body", creq{body: `[]`}, 400, "INVALID_INPUT"},
		{"a bad name", creq{body: `{"name":"../x","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"a url as the remote", creq{body: `{"name":"shyntr","remote":"https://github.com/shyntr/shyntr.git","idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"a foreign organisation", creq{body: `{"name":"shyntr","remote":"evil/x","idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"a short key", creq{body: `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"short"}`}, 400, "INVALID_INPUT"},
		{"no key", creq{body: `{"name":"shyntr","remote":"shyntr/shyntr"}`}, 400, "INVALID_INPUT"},
		{"a long key", creq{body: `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"` + strings.Repeat("k", 129) + `"}`}, 400, "INVALID_INPUT"},
		{"an unknown harness", creq{body: `{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["root"],"idempotency_key":"key-0000-0001"}`}, 400, "INVALID_INPUT"},
		{"no operator", creq{noOperator: true, body: regBody}, 403, "FORBIDDEN"},
		{"a bad operator", creq{operator: "ne vzat", body: regBody}, 403, "FORBIDDEN"},
		{"an operator with a newline", creq{operator: "a\nb", body: regBody}, 403, "FORBIDDEN"},
		{"an over-long operator", creq{operator: strings.Repeat("a", 40), body: regBody}, 403, "FORBIDDEN"},
		{"onboard with a field of the register body", creq{target: "/projects/shyntr/onboard", body: `{"name":"shyntr","idempotency_key":"key-0000-0002"}`}, 400, "INVALID_INPUT"},
	}
	for _, tc := range cases {
		ch := newConsoleHarness(t, true)
		if tc.req.target == "" {
			tc.req.target = "/projects"
		}
		w, out := ch.do(tc.req)
		if w.Code != tc.status || out["error_code"] != tc.code {
			t.Errorf("%s: %d %v, want %d %s", tc.name, w.Code, out, tc.status, tc.code)
		}
		if len(ch.reg.List()) != 0 || len(ch.onb.calls) != 0 {
			t.Errorf("%s: touched the registry or the onboarding service", tc.name)
		}
		if len(ch.audit) != 1 || ch.audit[0].Outcome != "refused" || ch.audit[0].Code != tc.code {
			t.Errorf("%s: audit %+v, want one refused line with %s", tc.name, ch.audit, tc.code)
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s: headers %v", tc.name, w.Header())
		}
	}
}

func TestConsoleRegisterAddsOneProjectAndReplaysByKey(t *testing.T) {
	ch := newConsoleHarness(t, true)
	w, out := ch.do(creq{body: regBody})
	p, _ := out["project"].(map[string]any)
	if w.Code != 200 || p["name"] != "shyntr" || p["remote"] != "shyntr/shyntr" || p["state"] != StateRegistered || p["trust_instructions"] != false || out["replay"] != false {
		t.Fatalf("register: %d %v", w.Code, out)
	}
	e, ok := ch.reg.Get("shyntr")
	if !ok || e.TrustInstructions || e.State != StateRegistered || len(e.Harnesses) != 1 {
		t.Fatalf("entry: %+v %v", e, ok)
	}
	// the same request again: a replay, no second entry
	w, out = ch.do(creq{body: regBody})
	if w.Code != 200 || out["replay"] != true || len(ch.reg.List()) != 1 {
		t.Fatalf("replay: %d %v (%d entries)", w.Code, out, len(ch.reg.List()))
	}
	// the same key with another body: refused, nothing changes
	w, out = ch.do(creq{body: `{"name":"other","remote":"shyntr/other","idempotency_key":"key-0000-0001"}`})
	if w.Code != 409 || out["error_code"] != "IDEMPOTENCY_CONFLICT" || len(ch.reg.List()) != 1 {
		t.Fatalf("key reuse: %d %v", w.Code, out)
	}
	// a new key for a name that exists
	w, out = ch.do(creq{body: `{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["opencode"],"idempotency_key":"key-0000-0009"}`})
	if w.Code != 409 || out["error_code"] != "CONFLICT" || out["reason"] != "project_exists" {
		t.Fatalf("existing name: %d %v", w.Code, out)
	}
	// the audit: one line per request, closed fields, the operator, the route template, the validated name
	if len(ch.audit) != 4 {
		t.Fatalf("audit lines: %+v", ch.audit)
	}
	a := ch.audit[0]
	if a.Event != "project_register" || a.Operator != "nevzatcirak" || a.Route != "/projects" || a.Project != "shyntr" || a.Outcome != "registered" || a.Code != "" || len(a.KeyHash) != 16 {
		t.Errorf("first audit line: %+v", a)
	}
	if ch.audit[1].Outcome != "replay" || ch.audit[2].Outcome != "refused" || ch.audit[2].Code != "IDEMPOTENCY_CONFLICT" || ch.audit[3].Reason != "project_exists" {
		t.Errorf("audit lines: %+v", ch.audit)
	}
}

func TestConsoleRegisterHonoursTheCapAndTheReadOnlyProcess(t *testing.T) {
	ch := newConsoleHarness(t, true)
	for i, n := range []string{"a", "b", "c"} {
		body := `{"name":"` + n + `","remote":"shyntr/` + n + `","idempotency_key":"key-0000-000` + string(rune('1'+i)) + `"}`
		if w, out := ch.do(creq{body: body}); w.Code != 200 {
			t.Fatalf("%s: %d %v", n, w.Code, out)
		}
	}
	w, out := ch.do(creq{body: `{"name":"d","remote":"shyntr/d","idempotency_key":"key-0000-0007"}`})
	if w.Code != 429 || out["error_code"] != "SESSION_LIMIT" || out["reason"] != "max_projects" || len(ch.reg.List()) != 3 {
		t.Fatalf("cap: %d %v", w.Code, out)
	}
	ro := newConsoleHarness(t, false)
	w, out = ro.do(creq{body: regBody})
	if w.Code != 403 || out["error_code"] != "FORBIDDEN" || out["reason"] != "read_only" || len(ro.reg.List()) != 0 {
		t.Fatalf("read-only: %d %v", w.Code, out)
	}
}

func TestConsoleOnboardUsesTheRegisteredEntryOnly(t *testing.T) {
	ch := newConsoleHarness(t, true)
	// an unknown project: refused, the service is never called
	w, out := ch.do(creq{target: "/projects/shyntr/onboard", body: onbBody})
	if w.Code != 404 || out["error_code"] != "NOT_FOUND" || out["reason"] != "project_unknown" || len(ch.onb.calls) != 0 {
		t.Fatalf("unknown: %d %v", w.Code, out)
	}
	if _, err := ch.reg.Add("shyntr", "shyntr/shyntr", []string{"opencode", "claudecode"}, false); err != nil {
		t.Fatal(err)
	}
	ch.onb.out = OnboardResult{Entry: Entry{Name: "shyntr", Remote: "shyntr/shyntr", Harnesses: []string{"opencode", "claudecode"}, State: StateCloning}}
	w, out = ch.do(creq{target: "/projects/shyntr/onboard", body: onbBody})
	p, _ := out["project"].(map[string]any)
	if w.Code != 200 || p["state"] != StateCloning || out["cloned"] != false || out["replay"] != false {
		t.Fatalf("onboard: %d %v", w.Code, out)
	}
	if len(ch.onb.calls) != 1 {
		t.Fatalf("calls: %+v", ch.onb.calls)
	}
	c := ch.onb.calls[0]
	// the remote, the name and the harnesses come from the registry entry, never from the request
	if c.Name != "shyntr" || c.Remote != "shyntr/shyntr" || strings.Join(c.Harnesses, ",") != "opencode,claudecode" || c.IdempotencyKey != "key-0000-0002" {
		t.Errorf("input: %+v", c)
	}
	last := ch.audit[len(ch.audit)-1]
	if last.Event != "project_onboard" || last.Route != "/projects/{name}/onboard" || last.Project != "shyntr" || last.Outcome != "started" || last.Operator != "nevzatcirak" {
		t.Errorf("audit: %+v", last)
	}
}

func TestConsoleOnboardMapsTheServiceErrorsToClosedWords(t *testing.T) {
	for _, tc := range []struct {
		err    *Error
		status int
	}{
		{fail("INVALID_INPUT", "", "x"), 400}, {fail("FORBIDDEN", "read_only", "x"), 403}, {fail("CONFLICT", "destination_exists", "x"), 409},
		{fail("IDEMPOTENCY_CONFLICT", "", "x"), 409}, {&Error{Code: "SESSION_LIMIT", Reason: "clone_in_progress", Message: "x"}, 429},
		{fail("UPSTREAM_FAILURE", "clone_failed", "x"), 502}, {fail("UNKNOWN_OUTCOME", "clone_timeout", "x"), 502}, {fail("INTERNAL", "", "x"), 500},
		{fail("SOMETHING_NEW", "weird reason with spaces", "SECRET-TEXT"), 500},
	} {
		ch := newConsoleHarness(t, true)
		if _, err := ch.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
			t.Fatal(err)
		}
		ch.onb.err = tc.err
		w, out := ch.do(creq{target: "/projects/shyntr/onboard", body: onbBody})
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.err.Code, w.Code, tc.status)
		}
		// the answer and the audit line carry the code and a closed reason, never the message
		if strings.Contains(w.Body.String(), "SECRET-TEXT") || strings.Contains(w.Body.String(), `"message"`) {
			t.Errorf("%s: the message reached the answer: %s", tc.err.Code, w.Body.String())
		}
		if tc.err.Code == "SOMETHING_NEW" {
			if out["error_code"] != "INTERNAL" || out["reason"] != nil && out["reason"] != "" {
				t.Errorf("an unknown code must read as INTERNAL with no reason: %v", out)
			}
			continue
		}
		if out["error_code"] != tc.err.Code {
			t.Errorf("%s: %v", tc.err.Code, out)
		}
		last := ch.audit[len(ch.audit)-1]
		if last.Outcome != "refused" || last.Code != out["error_code"] {
			t.Errorf("%s: audit %+v", tc.err.Code, last)
		}
	}
}

func TestConsoleOnboardingDisabledIsForbidden(t *testing.T) {
	cfg, _ := testConfig(t)
	reg := open(t, cfg, true)
	if _, err := reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	var audit []ConsoleAudit
	h := NewConsoleHandler(reg, nil, func(a ConsoleAudit) { audit = append(audit, a) })
	r := httptest.NewRequest("POST", "/projects/shyntr/onboard", strings.NewReader(onbBody))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Cirak-Operator", "nevzatcirak")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 403 || out["error_code"] != "FORBIDDEN" || out["reason"] != "onboarding_disabled" || len(audit) != 1 || audit[0].Outcome != "refused" {
		t.Fatalf("%d %v %+v", w.Code, out, audit)
	}
}

// The handler's route set is closed: these three templates (LIMITS-1 added the third) and nothing else answer a POST.
func TestConsoleHandlerServesExactlyTwoTemplates(t *testing.T) {
	if got := ConsoleTemplates(); len(got) != 18 || got[11] != "/work-limits" || strings.Join(got[12:], ",") != strings.Join(RequestTemplates(), ",") || got[0] != "/projects" || got[1] != "/projects/{name}/onboard" || got[2] != "/projects/{name}/limits" || got[3] != "/publish/token" || got[4] != "/publish/switch" || got[5] != "/projects/{name}/publish" || got[6] != "/projects/{name}/publish/forget" || got[7] != "/projects/{name}/publish/merge" || got[8] != "/clone-key" || got[9] != "/projects/{name}/remove" || got[10] != "/projects/{name}/publish/key" {
		t.Fatalf("templates: %v", got)
	}
}

// Only the two templates answer a POST: every other path, whatever it looks like, is 404 and changes nothing.
func TestConsoleHandlerAnswersOnlyTwoPaths(t *testing.T) {
	ch := newConsoleHarness(t, true)
	if _, err := ch.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/projects/pause", "/projects/shyntr/pause", "/projects/shyntr/delete", "/projects/shyntr/update", "/projects/shyntr/status", "/projects/shyntr", "/projects/shyntr/onboard/",
		"/project", "/projects/", "/api/projects", "/mcp", "/", "/projects/shyntr/trust", "/projects/shyntr/onboard.json"} {
		w, out := ch.do(creq{target: p, body: onbBody})
		if w.Code != 404 || out["error_code"] != "NOT_FOUND" {
			t.Errorf("POST %s: %d %v", p, w.Code, out)
		}
	}
	if len(ch.reg.List()) != 1 || len(ch.onb.calls) != 0 {
		t.Error("a path outside the two templates changed something")
	}
}
