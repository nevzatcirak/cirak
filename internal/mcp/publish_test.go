package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// PUB-1: the publish_branch tool's boundary. The service is a fake: these tests pin what Chat can say and what comes back, never a git or a push.

type fakePublisher struct {
	mu    sync.Mutex
	calls [][4]string
	reqs  []PublishRequest
	fn    func() (PublishResult, error)
}

func (f *fakePublisher) Publish(_ context.Context, req PublishRequest) (PublishResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, [4]string{req.Principal, req.Project, req.Workspace, req.Agent})
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn()
	}
	return PublishResult{Branch: "cirak/main/a1", Base: strings.Repeat("a", 40), Tip: strings.Repeat("b", 40), Commits: 2, Bytes: 1234}, nil
}

func publishServer(t *testing.T, readOnly bool, p PublishRunner) (*sdk.ClientSession, context.Context) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), ReadOnly: readOnly, Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, Publisher: p}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	c, err := mcpclient.Connect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, ctx
}

func TestPublishBranchIsRegisteredOnlyWithAPublisher(t *testing.T) {
	c, ctx := publishServer(t, false, nil)
	for _, n := range toolNames(t, c, ctx) {
		if n == "publish_branch" {
			t.Fatal("registered without a publisher")
		}
	}
	c, ctx = publishServer(t, false, &fakePublisher{})
	found := false
	for _, n := range toolNames(t, c, ctx) {
		found = found || n == "publish_branch"
	}
	if !found {
		t.Fatal("not registered with a publisher")
	}
}

func TestPublishBranchTakesExactlyAProjectAWorkspaceAndAnAgent(t *testing.T) {
	c, ctx := publishServer(t, false, &fakePublisher{})
	tools, _ := c.ListTools(ctx, nil)
	for _, tl := range tools.Tools {
		if tl.Name != "publish_branch" {
			continue
		}
		props := tl.InputSchema.(map[string]any)["properties"].(map[string]any)
		if len(props) != 6 || props["type"] == nil || props["project"] == nil || props["workspace"] == nil || props["agent"] == nil || props["pull_request"] == nil || props["idempotency_key"] == nil {
			t.Errorf("the input has %v", props)
		}
	}
	// a field the tool does not have is refused before the service
	f := &fakePublisher{}
	c, ctx = publishServer(t, false, f)
	for _, extra := range []string{"branch", "url", "token", "remote", "ref", "force", "base", "head", "labels", "reviewers"} {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", extra: "x"}})
		if err == nil && !r.IsError {
			t.Errorf("%s accepted", extra)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %v", f.calls)
	}
}

func TestPublishBranchPassesNamesAndReturnsTheBranchOnly(t *testing.T) {
	f := &fakePublisher{}
	c, ctx := publishServer(t, false, f)
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "shyntr", "agent": "a1", "idempotency_key": "key-01234567"}})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	out := decode[PublishOutput](t, r)
	if out.Branch != "cirak/main/a1" || out.Commits != 2 || len(out.Tip) != 40 {
		t.Errorf("%+v", out)
	}
	if len(f.calls) != 1 || f.calls[0][1] != "shyntr" || f.calls[0][2] != "main" || f.calls[0][3] != "a1" {
		t.Errorf("calls %v", f.calls)
	}
}

func TestPublishBranchIsForbiddenUnderReadOnlyAndBadNamesNeverReachTheService(t *testing.T) {
	f := &fakePublisher{}
	c, ctx := publishServer(t, true, f)
	r, _ := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567"}})
	if !r.IsError || decode[execution.Error](t, r).Code != "FORBIDDEN" {
		t.Errorf("read-only: %+v", r)
	}
	c, ctx = publishServer(t, false, f)
	for _, bad := range []map[string]any{
		{"project": "p", "agent": "A1"}, {"project": "p", "agent": "a/../b"}, {"project": "../p", "agent": "a1"}, {"project": "p", "agent": "a1", "workspace": "Main"},
		{"project": "p", "agent": "a1", "workspace": "x y"}, {"project": "p", "agent": ""}, {"agent": "a1"}, {"project": "p", "agent": strings.Repeat("a", 40)},
	} {
		bad["idempotency_key"] = "key-01234567" // only the names are wrong
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: bad})
		if err == nil && !r.IsError {
			t.Errorf("%v accepted", bad)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %v", f.calls)
	}
}

func TestPublishBranchMapsTheClosedWordsToTypedErrors(t *testing.T) {
	for word, want := range map[string]struct {
		code  string
		retry bool
	}{
		"publish_off": {"FORBIDDEN", false}, "publish_busy": {"FORBIDDEN", true}, "publish_limit": {"FORBIDDEN", true}, "publish_no_commits": {"INVALID_INPUT", false},
		"publish_workflow_change": {"INVALID_INPUT", false}, "publish_name_taken": {"INVALID_INPUT", false}, "publish_unreachable": {"UPSTREAM_FAILURE", true},
		"publish_remote_changed": {"UPSTREAM_FAILURE", true}, "publish_credential_rejected": {"UPSTREAM_FAILURE", false},
		// FIX-W25 (D158): a running workspace is the person's to stop (no retry), a token GitHub cannot see the repository with is the person's to replace (no retry); the others are plain refusals
		"publish_workspace_running": {"FORBIDDEN", false}, "publish_token_scope": {"UPSTREAM_FAILURE", false}, "publish_layout_old": {"INVALID_INPUT", false},
		"publish_workspace_gone": {"INVALID_INPUT", false}, "publish_codeowners_change": {"INVALID_INPUT", false},
	} {
		f := &fakePublisher{fn: func() (PublishResult, error) {
			return PublishResult{}, &PublishFailure{Word: word, Sentence: "a fixed sentence"}
		}}
		c, ctx := publishServer(t, false, f)
		r, _ := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567"}})
		e := decode[execution.Error](t, r)
		if !r.IsError || e.Code != want.code || e.Retryable != want.retry || e.Reason != word || e.Message != "a fixed sentence" {
			t.Errorf("%s: %+v", word, e)
		}
	}
}

func TestPublishBranchRejectedBeforeTheHandlerAndReadOnlyAreEachAuditedOnce(t *testing.T) {
	buf := captureLogs(t)
	c, ctx := publishServer(t, false, &fakePublisher{})
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "token": "SECRET-TOKEN-VALUE"}})
	if n := strings.Count(buf.String(), "workspace_publish"); n != 1 || strings.Contains(buf.String(), "SECRET-TOKEN-VALUE") {
		t.Errorf("%d lines:\n%s", n, buf.String())
	}
	buf = captureLogs(t)
	c, ctx = publishServer(t, true, &fakePublisher{})
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567"}})
	if n := strings.Count(buf.String(), "workspace_publish"); n != 1 || !strings.Contains(buf.String(), "refused:read_only") {
		t.Errorf("%d lines:\n%s", n, buf.String())
	}
	buf = captureLogs(t) // a call the service received is audited by the service alone
	c, ctx = publishServer(t, false, &fakePublisher{})
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567"}})
	if strings.Contains(buf.String(), "workspace_publish") {
		t.Errorf("the tool wrote a line of the service's:\n%s", buf.String())
	}
}

// FIX-2165 (review #2161 P3-3): the words the publisher produces have an error code of their own, and the tool's description lists them.
func TestEveryPublishWordHasACodeAndTheDescriptionListsTheProducedOnes(t *testing.T) {
	for w, want := range map[string]string{
		"publish_credential_exposed": "FORBIDDEN", "publish_clone_unsafe": "FORBIDDEN", "publish_clone_full": "FORBIDDEN", "publish_record_damaged": "FORBIDDEN",
		"publish_timeout": "UPSTREAM_FAILURE", "publish_busy": "FORBIDDEN", "publish_project_off": "FORBIDDEN", "publish_public_repository": "FORBIDDEN", "publish_unreachable": "UPSTREAM_FAILURE", "publish_base_lost": "INVALID_INPUT",
	} {
		if got, _ := publishCode(w); got != want {
			t.Errorf("%s: %s, want %s", w, got, want)
		}
	}
	for _, w := range []string{"publish_credential_exposed", "publish_not_found", "publish_timeout", "publish_clone_unsafe", "publish_clone_full", "publish_record_damaged", "publish_base_lost", "publish_project_off", "publish_public_repository"} {
		if !strings.Contains(publishBranchDescription, w) {
			t.Errorf("the description does not list %s", w)
		}
	}
}

// PUB-2 (ADR-022 A3 section 5): the pull_request object and the required idempotency_key at the tool's boundary; the service is the fake.
func TestPublishBranchPassesThePullRequestDraftByDefaultAndTheKey(t *testing.T) {
	f := &fakePublisher{fn: func() (PublishResult, error) {
		return PublishResult{Branch: "cirak/main/a1", Tip: strings.Repeat("b", 40), Commits: 1, PR: &PublishPRResult{Number: 7, URL: "https://github.com/org/repo/pull/7", Draft: true}}, nil
	}}
	c, ctx := publishServer(t, false, f)
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567",
		"pull_request": map[string]any{"title": "Add f1", "body": "text"}}})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	out := decode[PublishOutput](t, r)
	if out.PullRequest == nil || !out.PullRequest.Opened || out.PullRequest.Number != 7 || out.PullRequest.URL != "https://github.com/org/repo/pull/7" || !out.PullRequest.Draft {
		t.Fatalf("%+v", out.PullRequest)
	}
	if q := f.reqs[0]; q.Key != "key-01234567" || q.PR == nil || q.PR.Title != "Add f1" || q.PR.Body != "text" || !q.PR.Draft {
		t.Fatalf("%+v %+v", q, q.PR)
	}
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567",
		"pull_request": map[string]any{"title": "Ready", "draft": false}}})
	if q := f.reqs[1]; q.PR == nil || q.PR.Draft {
		t.Fatalf("draft false was not passed: %+v", q.PR)
	}
	_, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567"}})
	if f.reqs[2].PR != nil {
		t.Fatal("a pull request was asked for without pull_request")
	}
}

func TestPublishBranchSaysBothWhenTheBranchIsPushedAndThePullRequestIsNot(t *testing.T) {
	f := &fakePublisher{fn: func() (PublishResult, error) {
		return PublishResult{Branch: "cirak/main/a1", Tip: strings.Repeat("b", 40), Commits: 1, PR: &PublishPRResult{Word: "publish_pr_refused", Sentence: "the branch is pushed; GitHub did not open the pull request: publish_pr_refused: x"}}, nil
	}}
	c, ctx := publishServer(t, false, f)
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567",
		"pull_request": map[string]any{"title": "Add f1"}}})
	if err != nil || r.IsError {
		t.Fatalf("the pushed branch was answered as a failure: %v %+v", err, r)
	}
	out := decode[PublishOutput](t, r)
	if out.Branch != "cirak/main/a1" || out.PullRequest == nil || out.PullRequest.Opened || out.PullRequest.Reason != "publish_pr_refused" || out.PullRequest.Number != 0 || out.PullRequest.URL != "" ||
		!strings.HasPrefix(out.PullRequest.Note, "the branch is pushed; GitHub did not open the pull request: publish_pr_refused") {
		t.Fatalf("%+v %+v", out, out.PullRequest)
	}
}

func TestPublishBranchNeedsAKeyAndAPullRequestOfItsShape(t *testing.T) {
	f := &fakePublisher{}
	c, ctx := publishServer(t, false, f)
	for _, bad := range []map[string]any{
		{"project": "p", "agent": "a1"},
		{"project": "p", "agent": "a1", "idempotency_key": "short"},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": map[string]any{"body": "no title"}},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": map[string]any{"title": strings.Repeat("t", 201)}},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": map[string]any{"title": "t", "body": strings.Repeat("b", 8<<10+1)}},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": map[string]any{"title": "t", "labels": []string{"x"}}},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": map[string]any{"title": "t", "base": "release"}},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": map[string]any{"title": "t", "reviewers": []string{"x"}}},
		{"project": "p", "agent": "a1", "idempotency_key": "key-01234567", "pull_request": "a string"},
	} {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: bad})
		if err == nil && !r.IsError {
			t.Errorf("%v accepted", bad)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %v", f.calls)
	}
}

func TestThePullRequestsWordsHaveTheirCodes(t *testing.T) {
	for word, want := range map[string]struct {
		code  string
		retry bool
	}{
		"publish_pr_mention": {"INVALID_INPUT", false}, "publish_pr_text": {"INVALID_INPUT", false}, "publish_key_conflict": {"INVALID_INPUT", false}, "publish_pr_limit": {"FORBIDDEN", false},
		"publish_pr_refused": {"UPSTREAM_FAILURE", false}, "publish_pr_rate_limited": {"UPSTREAM_FAILURE", true}, "publish_pr_bad_answer": {"UPSTREAM_FAILURE", true},
	} {
		if code, retry := publishCode(word); code != want.code || retry != want.retry {
			t.Errorf("%s: %s %v", word, code, retry)
		}
		if !strings.Contains(publishBranchDescription, word) {
			t.Errorf("the description does not list %s", word)
		}
	}
}

// D168 (task #2339): the type of the branch is one of a closed list at the tool's boundary; the service gets it as given, "" when none.
func TestPublishBranchPassesTheTypeAndRefusesOneThatIsNotOnTheList(t *testing.T) {
	f := &fakePublisher{}
	c, ctx := publishServer(t, false, f)
	call := func(extra map[string]any) *sdk.CallToolResult {
		a := map[string]any{"project": "p", "agent": "a1", "idempotency_key": "key-01234567"}
		for k, v := range extra {
			a[k] = v
		}
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: a})
		if err != nil {
			return &sdk.CallToolResult{IsError: true}
		}
		return r
	}
	for _, typ := range []string{"feat", "fix", "docs", "refactor", "test", "perf", "chore"} {
		if r := call(map[string]any{"type": typ}); r.IsError {
			t.Errorf("%s refused", typ)
		}
	}
	if r := call(nil); r.IsError {
		t.Error("no type refused")
	}
	if n := len(f.reqs); n != 8 || f.reqs[0].Type != "feat" || f.reqs[1].Type != "fix" || f.reqs[7].Type != "" {
		t.Fatalf("what the service got: %d %+v", n, f.reqs)
	}
	before := len(f.reqs)
	for _, bad := range []string{"bug", "Feat", "feature", "", " fix", "fix/x", "feat\n", "build", "ci", "style", "revert"} {
		if bad == "" { // an empty type is the same as none
			continue
		}
		if r := call(map[string]any{"type": bad}); !r.IsError {
			t.Errorf("%q accepted", bad)
		}
	}
	if len(f.reqs) != before {
		t.Errorf("a type that is not on the list reached the service")
	}
}

func TestPublishBranchSchemaListsTheTypesAndTheDescriptionSaysTheNames(t *testing.T) {
	c, ctx := publishServer(t, false, &fakePublisher{})
	tools, _ := c.ListTools(ctx, nil)
	found := false
	for _, tl := range tools.Tools {
		if tl.Name != "publish_branch" {
			continue
		}
		found = true
		ty := tl.InputSchema.(map[string]any)["properties"].(map[string]any)["type"].(map[string]any)
		en, _ := ty["enum"].([]any)
		if len(en) != 7 || en[0] != "feat" || en[1] != "fix" {
			t.Errorf("the enum: %v", ty)
		}
	}
	if !found {
		t.Fatal("no tool")
	}
	for _, w := range []string{"<type>/cirak-<workspace>", "<type>/cirak-<workspace>-<agent>", "feat by default", "keeps its type", "publish_type_changed", "publish_name_clash"} {
		if !strings.Contains(publishBranchDescription, w) {
			t.Errorf("the description lacks %q", w)
		}
	}
	if strings.Contains(publishBranchDescription, "(cirak/<workspace>/<agent>)") {
		t.Error("the description still names the old branch")
	}
	// only publish_branch takes a type
	for _, tl := range tools.Tools {
		if tl.Name == "publish_branch" {
			continue
		}
		if props, ok := tl.InputSchema.(map[string]any)["properties"].(map[string]any); ok && props["type"] != nil {
			t.Errorf("%s takes a type", tl.Name)
		}
	}
}

// FREEZE (task #2749, D219 (1)): Chat's answer says what was done to the workspace: paused for so many milliseconds, or nothing when it was stopped.
func TestPublishBranchSaysHowLongTheWorkspaceWasPaused(t *testing.T) {
	for name, c := range map[string]struct {
		ms   int64
		want int64
	}{"a stopped workspace": {0, 0}, "paused 3 seconds": {3000, 3000}} {
		f := &fakePublisher{fn: func() (PublishResult, error) {
			return PublishResult{Branch: "feat/cirak-main", Tip: strings.Repeat("b", 40), Commits: 1, Bytes: 10, WorkspacePausedMS: c.ms}, nil
		}}
		cl, ctx := publishServer(t, false, f)
		r, err := cl.CallTool(ctx, &sdk.CallToolParams{Name: "publish_branch", Arguments: map[string]any{"project": "shyntr", "agent": "a1", "idempotency_key": "key-01234567"}})
		if err != nil || r.IsError {
			t.Fatalf("%s: %v %+v", name, err, r)
		}
		if out := decode[PublishOutput](t, r); out.WorkspacePausedMS != c.want {
			t.Errorf("%s: %d, want %d", name, out.WorkspacePausedMS, c.want)
		}
		raw, _ := json.Marshal(decode[map[string]any](t, r))
		if c.want == 0 && strings.Contains(string(raw), "workspace_paused_ms") {
			t.Errorf("%s: the field is there for a stopped workspace: %s", name, raw)
		}
	}
}
