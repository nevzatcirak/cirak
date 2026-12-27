package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S2 (D55 Q3): the onboard_repository tool. The service is a fake here: these tests pin the tool's boundary (no credential field, FORBIDDEN under
// read-only, closed errors, one audit line with no URL, key or query), never a clone.

type fakeOnboarder struct {
	mu    sync.Mutex
	calls []projects.OnboardInput
	fn    func(projects.OnboardInput) (projects.OnboardResult, error)
}

func (f *fakeOnboarder) Onboard(_ context.Context, in projects.OnboardInput) (projects.OnboardResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, in)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	return projects.OnboardResult{Entry: projects.Entry{Name: in.Name, Remote: "shyntr/shyntr", Harnesses: []string{"opencode"}, State: projects.StateCloned,
		CreatedAt: "2026-12-04T10:00:00Z"}, Cloned: true}, nil
}

func (f *fakeOnboarder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func onboardServer(t *testing.T, readOnly bool, on OnboardRunner) (*sdk.ClientSession, *Server, context.Context) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), ReadOnly: readOnly, Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, Onboarder: on}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	c, err := mcpclient.Connect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, s, ctx
}

func toolNames(t *testing.T, c *sdk.ClientSession, ctx context.Context) []string {
	t.Helper()
	tools, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range tools.Tools {
		out = append(out, tl.Name)
	}
	return out
}

func okArgs() map[string]any {
	return map[string]any{"name": "shyntr", "remote": "shyntr/shyntr", "idempotency_key": "key-onboard-0001"}
}

func TestOnboardRepositoryIsRegisteredOnlyWithAnOnboarder(t *testing.T) {
	c, _, ctx := onboardServer(t, false, nil)
	if hasName(toolNames(t, c, ctx), "onboard_repository") {
		t.Fatal("onboard_repository is registered without an onboarder")
	}
	c, _, ctx = onboardServer(t, false, &fakeOnboarder{})
	names := toolNames(t, c, ctx)
	if !hasName(names, "onboard_repository") || !hasName(names, "list_projects") {
		t.Fatalf("tools: %v", names)
	}
}

func TestOnboardRepositoryIsForbiddenUnderReadOnlyWithNoServiceCall(t *testing.T) {
	fake := &fakeOnboarder{}
	c, _, ctx := onboardServer(t, true, fake)
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: okArgs()})
	if err != nil || !r.IsError {
		t.Fatalf("read-only call: %v %+v", err, r)
	}
	if e := decode[execution.Error](t, r); e.Code != "FORBIDDEN" {
		t.Fatalf("error %+v", e)
	}
	if fake.count() != 0 {
		t.Fatal("the service was called under BRIDGE_READ_ONLY")
	}
}

func TestOnboardRepositoryPassesTheRequestAndReturnsTheEntryOnly(t *testing.T) {
	fake := &fakeOnboarder{}
	c, _, ctx := onboardServer(t, false, fake)
	a := okArgs()
	a["harnesses"] = []string{"opencode"}
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: a})
	if err != nil || r.IsError {
		t.Fatalf("call: %v %+v", err, r)
	}
	if fake.count() != 1 {
		t.Fatalf("%d service calls", fake.count())
	}
	got := fake.calls[0]
	if got.Name != "shyntr" || got.Remote != "shyntr/shyntr" || got.IdempotencyKey != "key-onboard-0001" || len(got.Harnesses) != 1 || got.Harnesses[0] != "opencode" {
		t.Fatalf("service input %+v", got)
	}
	raw, _ := json.Marshal(r.StructuredContent)
	var out OnboardOutput
	if err := json.Unmarshal(raw, &out); err != nil || out.Name != "shyntr" || out.Remote != "shyntr/shyntr" || out.State != "cloned" || !out.Cloned || out.Replay {
		t.Fatalf("output %s", raw)
	}
	for _, bad := range []string{"https://", "github.com", "/srv", "token", "credential", "path"} {
		if strings.Contains(strings.ToLower(string(raw)), bad) {
			t.Errorf("the output carries %q: %s", bad, raw)
		}
	}
}

func TestOnboardRepositoryMapsServiceErrorsToClosedTypedErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		code      string
		reason    string
		retryable bool
	}{
		"conflict":  {&projects.Error{Code: "CONFLICT", Reason: "destination_exists", Message: "the destination /srv/p/x already exists"}, "CONFLICT", "destination_exists", false},
		"unknown":   {&projects.Error{Code: "UNKNOWN_OUTCOME", Reason: "clone_timeout", Message: "the clone did not finish"}, "UNKNOWN_OUTCOME", "clone_timeout", false},
		"limit":     {&projects.Error{Code: "SESSION_LIMIT", Reason: "onboard_per_hour", Message: "cap", Retryable: true}, "SESSION_LIMIT", "onboard_per_hour", true},
		"invalid":   {&projects.Error{Code: "INVALID_INPUT", Message: "bad remote"}, "INVALID_INPUT", "", false},
		"forbidden": {&projects.Error{Code: "FORBIDDEN", Reason: "clone_root_unsafe", Message: "unsafe"}, "FORBIDDEN", "clone_root_unsafe", false},
		"upstream":  {&projects.Error{Code: "UPSTREAM_FAILURE", Reason: "clone_failed", Message: "git clone failed"}, "UPSTREAM_FAILURE", "clone_failed", false},
		"idem":      {&projects.Error{Code: "IDEMPOTENCY_CONFLICT", Message: "different input"}, "IDEMPOTENCY_CONFLICT", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeOnboarder{fn: func(projects.OnboardInput) (projects.OnboardResult, error) { return projects.OnboardResult{}, tc.err }}
			c, _, ctx := onboardServer(t, false, fake)
			r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: okArgs()})
			if err != nil || !r.IsError {
				t.Fatalf("%v %+v", err, r)
			}
			e := decode[execution.Error](t, r)
			if e.Code != tc.code || e.Reason != tc.reason || e.Retryable != tc.retryable || e.Message == "" {
				t.Fatalf("error %+v", e)
			}
		})
	}
}

// The tool takes exactly four fields: no URL, no path, no token, no credential, no trust flag (ADR-033 invariant: "no project, credential or token value is
// accepted from a browser or from Chat").
func TestOnboardRepositoryInputSchemaIsClosedAndHasNoCredentialField(t *testing.T) {
	fake := &fakeOnboarder{}
	c, _, ctx := onboardServer(t, false, fake)
	tools, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, tl := range tools.Tools {
		if tl.Name != "onboard_repository" {
			continue
		}
		found = true
		raw, _ := json.Marshal(tl.InputSchema)
		var in struct {
			Add      *bool                      `json:"additionalProperties"`
			Required []string                   `json:"required"`
			Prop     map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(raw, &in); err != nil || in.Add == nil || *in.Add {
			t.Fatalf("input schema %s", raw)
		}
		var props []string
		for k := range in.Prop {
			props = append(props, k)
		}
		sort.Strings(props)
		if strings.Join(props, ",") != "harnesses,idempotency_key,name,remote" {
			t.Fatalf("properties %v", props)
		}
		sort.Strings(in.Required)
		if strings.Join(in.Required, ",") != "idempotency_key,name,remote" {
			t.Fatalf("required %v", in.Required)
		}
	}
	if !found {
		t.Fatal("onboard_repository is not listed")
	}
	for _, extra := range []string{"token", "credential", "password", "url", "path", "directory", "trust_instructions", "branch"} {
		a := okArgs()
		a[extra] = "x"
		if r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: a}); err == nil && !r.IsError {
			t.Errorf("the extra field %q was accepted", extra)
		}
	}
	if fake.count() != 0 {
		t.Fatalf("the service was called %d times for rejected input", fake.count())
	}
}

func TestOnboardRepositoryValidatesBeforeTheService(t *testing.T) {
	fake := &fakeOnboarder{}
	c, _, ctx := onboardServer(t, false, fake)
	for name, mut := range map[string]func(map[string]any){
		"name path":    func(a map[string]any) { a["name"] = "../x" },
		"name upper":   func(a map[string]any) { a["name"] = "Shyntr" },
		"remote empty": func(a map[string]any) { a["remote"] = "" },
		"remote long":  func(a map[string]any) { a["remote"] = strings.Repeat("a", 201) },
		"harness":      func(a map[string]any) { a["harnesses"] = []string{"emacs"} },
		"key short":    func(a map[string]any) { a["idempotency_key"] = "short" },
		"key missing":  func(a map[string]any) { delete(a, "idempotency_key") },
	} {
		a := okArgs()
		mut(a)
		if r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: a}); err == nil && !r.IsError {
			t.Errorf("%s: accepted", name)
		}
	}
	if fake.count() != 0 {
		t.Fatalf("the service ran for invalid input (%d)", fake.count())
	}
}

func TestOnboardValidateArgsRules(t *testing.T) {
	good := args{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-onboard-0001"}
	if err := validateArgs("onboard_repository", good); err != nil {
		t.Fatalf("good: %v", err)
	}
	for name, a := range map[string]args{
		"no key":         {Name: "a", Remote: "shyntr/a"},
		"no name":        {Remote: "shyntr/a", IdempotencyKey: "key-onboard-0001"},
		"no remote":      {Name: "a", IdempotencyKey: "key-onboard-0001"},
		"session id":     {Name: "a", Remote: "shyntr/a", IdempotencyKey: "key-onboard-0001", SessionID: "opencode:ses_x"},
		"prompt":         {Name: "a", Remote: "shyntr/a", IdempotencyKey: "key-onboard-0001", Prompt: "x"},
		"too many hrns":  {Name: "a", Remote: "shyntr/a", IdempotencyKey: "key-onboard-0001", Harnesses: []string{"opencode", "claudecode", "x"}},
		"parts argument": {Name: "a", Remote: "shyntr/a", IdempotencyKey: "key-onboard-0001", Parts: "all"},
	} {
		if err := validateArgs("onboard_repository", a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// the new fields belong to onboard_repository only
	for _, tool := range []string{"list_projects", "create_session", "send_prompt", "get_session"} {
		if err := validateArgs(tool, args{Name: "x"}); err == nil {
			t.Errorf("%s accepts a name", tool)
		}
		if err := validateArgs(tool, args{Remote: "x/y"}); err == nil {
			t.Errorf("%s accepts a remote", tool)
		}
	}
}

// ---- audit -----------------------------------------------------------------------------

func onboardLines(t *testing.T, buf *syncBuffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		m := map[string]any{}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("non-JSON log line %q: %v", line, err)
		}
		if m["event"] == "project_onboard" {
			out = append(out, m)
		}
	}
	return out
}

func TestOnboardRepositoryWritesOneClosedAuditLinePerOutcomeAndNoURLKeyOrQuery(t *testing.T) {
	buf := captureLogs(t)
	n := 0
	fake := &fakeOnboarder{fn: func(in projects.OnboardInput) (projects.OnboardResult, error) {
		n++
		switch n {
		case 1:
			return projects.OnboardResult{Entry: projects.Entry{Name: in.Name, Remote: "shyntr/shyntr", Harnesses: []string{"opencode"}, State: projects.StateCloned, CreatedAt: "2026-12-04T10:00:00Z"}, Cloned: true}, nil
		case 2:
			return projects.OnboardResult{Entry: projects.Entry{Name: in.Name, Remote: "shyntr/shyntr", Harnesses: []string{"opencode"}, State: projects.StateCloned, CreatedAt: "2026-12-04T10:00:00Z"}, Cloned: true, Replay: true}, nil
		default:
			return projects.OnboardResult{}, &projects.Error{Code: "CONFLICT", Reason: "destination_exists", Message: "the destination /srv/p/x?token=SECRET already exists https://evil.example/x"}
		}
	}}
	c, _, ctx := onboardServer(t, false, fake)
	call := func(a map[string]any) {
		_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: a})
	}
	call(okArgs())
	call(okArgs())
	call(okArgs())
	lines := onboardLines(t, buf)
	if len(lines) != 3 {
		t.Fatalf("%d project_onboard lines for 3 calls:\n%s", len(lines), buf.String())
	}
	want := []string{"started", "replay", "rejected"}
	for i, l := range lines {
		if l["tool"] != "onboard_repository" || l["outcome"] != want[i] || l["principal"] != "local" || l["owner"] != "default" {
			t.Errorf("line %d: %v", i, l)
		}
		if l["accepted"] != (want[i] != "rejected") {
			t.Errorf("line %d accepted = %v", i, l["accepted"])
		}
		if l["key_hash"] != keyHash16("key-onboard-0001") {
			t.Errorf("line %d key_hash = %v", i, l["key_hash"])
		}
		if l["project"] != "shyntr" {
			t.Errorf("line %d project = %v", i, l["project"])
		}
	}
	if lines[0]["state"] != "cloned" || lines[0]["remote"] != "shyntr/shyntr" {
		t.Errorf("success line: %v", lines[0])
	}
	if lines[2]["error_code"] != "CONFLICT" || lines[2]["reason"] != "destination_exists" {
		t.Errorf("refusal line: %v", lines[2])
	}
	all := buf.String()
	for _, bad := range []string{"https://", "evil.example", "token=SECRET", "?token", "key-onboard-0001", "/srv/p"} {
		if strings.Contains(all, bad) {
			t.Errorf("the log carries %q:\n%s", bad, all)
		}
	}
}

// A call the SDK rejects before the handler (a schema violation) still writes exactly one line, as create_session does.
func TestOnboardRepositoryRejectedBeforeTheHandlerIsStillAudited(t *testing.T) {
	buf := captureLogs(t)
	fake := &fakeOnboarder{}
	c, _, ctx := onboardServer(t, false, fake)
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: map[string]any{"name": "shyntr", "remote": "shyntr/shyntr", "idempotency_key": "key-onboard-0001", "token": "SECRET-TOKEN-VALUE"}})
	lines := onboardLines(t, buf)
	if len(lines) != 1 || lines[0]["outcome"] != "rejected" || lines[0]["error_code"] != "INVALID_INPUT" || lines[0]["accepted"] != false {
		t.Fatalf("lines: %v\n%s", lines, buf.String())
	}
	if strings.Contains(buf.String(), "SECRET-TOKEN-VALUE") || fake.count() != 0 {
		t.Fatalf("a rejected field reached the log or the service:\n%s", buf.String())
	}
}

func TestOnboardRepositoryReadOnlyDenialIsAudited(t *testing.T) {
	buf := captureLogs(t)
	c, _, ctx := onboardServer(t, true, &fakeOnboarder{})
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: okArgs()})
	lines := onboardLines(t, buf)
	if len(lines) != 1 || lines[0]["error_code"] != "FORBIDDEN" || lines[0]["outcome"] != "rejected" {
		t.Fatalf("lines: %v", lines)
	}
}

// It is not one of the AUDIT-01 prompt/interrupt mutations: its own line is the project_onboard line, never a prompt_submission.
func TestOnboardRepositoryIsNotClassifiedAsAPromptMutation(t *testing.T) {
	if mutating("onboard_repository") {
		t.Fatal("onboard_repository is classified by mutating(): that writes the prompt_submission audit line")
	}
	buf := captureLogs(t)
	c, _, ctx := onboardServer(t, false, &fakeOnboarder{})
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: okArgs()})
	if strings.Contains(buf.String(), "prompt_submission") {
		t.Fatalf("a prompt line for an onboarding:\n%s", buf.String())
	}
}
