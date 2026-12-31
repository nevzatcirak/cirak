package mcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// BRANCH-CATCH-UP: the catch_up_branch tool's boundary. The service is a fake: these tests pin what Chat can say and what comes back.

type fakeCatchUp struct {
	mu    sync.Mutex
	calls []CatchUpRequest
	fn    func() (CatchUpResult, error)
}

func (f *fakeCatchUp) CatchUp(_ context.Context, req CatchUpRequest) (CatchUpResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn()
	}
	return CatchUpResult{Branch: "feat/cirak-main", State: "moved", Tip: strings.Repeat("b", 40), Commits: 2, Authors: 1}, nil
}

func catchUpServer(t *testing.T, readOnly bool, pub PublishRunner, cu CatchUpRunner) (*sdk.ClientSession, context.Context) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), ReadOnly: readOnly, Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, Publisher: pub, CatchUp: cu}}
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

func serves(t *testing.T, c *sdk.ClientSession, ctx context.Context, name string) bool {
	for _, n := range toolNames(t, c, ctx) {
		if n == name {
			return true
		}
	}
	return false
}

func TestCatchUpBranchIsRegisteredOnlyWithAPublisherAndACatchUp(t *testing.T) {
	c, ctx := catchUpServer(t, false, &fakePublisher{}, nil)
	if serves(t, c, ctx, "catch_up_branch") {
		t.Error("registered without a catch-up")
	}
	c, ctx = catchUpServer(t, false, nil, &fakeCatchUp{})
	if serves(t, c, ctx, "catch_up_branch") {
		t.Error("registered without a publisher")
	}
	c, ctx = catchUpServer(t, false, &fakePublisher{}, &fakeCatchUp{})
	if !serves(t, c, ctx, "catch_up_branch") {
		t.Error("not registered with both")
	}
}

func TestCatchUpBranchTakesExactlyAProjectAWorkspaceAndAnAgent(t *testing.T) {
	f := &fakeCatchUp{}
	c, ctx := catchUpServer(t, false, &fakePublisher{}, f)
	tools, _ := c.ListTools(ctx, nil)
	for _, tl := range tools.Tools {
		if tl.Name != "catch_up_branch" {
			continue
		}
		props := tl.InputSchema.(map[string]any)["properties"].(map[string]any)
		if len(props) != 3 || props["project"] == nil || props["workspace"] == nil || props["agent"] == nil {
			t.Errorf("the input has %v", props)
		}
	}
	for _, extra := range []string{"branch", "url", "token", "remote", "ref", "force", "base", "tip", "idempotency_key", "type"} {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "catch_up_branch", Arguments: map[string]any{"project": "p", "agent": "a1", extra: "x"}})
		if err == nil && !r.IsError {
			t.Errorf("%s accepted", extra)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %v", f.calls)
	}
}

func TestCatchUpBranchPassesNamesAndAnswersWithCountsOnly(t *testing.T) {
	f := &fakeCatchUp{}
	c, ctx := catchUpServer(t, false, &fakePublisher{}, f)
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "catch_up_branch", Arguments: map[string]any{"project": "shyntr", "agent": "a1"}})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	out := decode[CatchUpOutput](t, r)
	if out.Branch != "feat/cirak-main" || out.State != "moved" || out.Commits != 2 || out.Authors != 1 || len(out.Tip) != 40 || out.Note == "" {
		t.Errorf("%+v", out)
	}
	if len(f.calls) != 1 || f.calls[0].Project != "shyntr" || f.calls[0].Workspace != "main" || f.calls[0].Agent != "a1" {
		t.Errorf("calls %v", f.calls)
	}
	f.fn = func() (CatchUpResult, error) {
		return CatchUpResult{Branch: "b", State: "waits", Commits: 1, Authors: 1}, nil
	}
	r, _ = c.CallTool(ctx, &sdk.CallToolParams{Name: "catch_up_branch", Arguments: map[string]any{"project": "shyntr", "agent": "a1"}})
	if n := decode[CatchUpOutput](t, r).Note; !strings.Contains(n, "1 commit from GitHub waits") || !strings.Contains(n, "merge github/") {
		t.Errorf("the note of a wait: %q", n)
	}
}

func TestCatchUpBranchIsForbiddenUnderReadOnlyAndBadNamesNeverReachTheService(t *testing.T) {
	f := &fakeCatchUp{}
	c, ctx := catchUpServer(t, true, &fakePublisher{}, f)
	r, _ := c.CallTool(ctx, &sdk.CallToolParams{Name: "catch_up_branch", Arguments: map[string]any{"project": "p", "agent": "a1"}})
	if r == nil || !r.IsError || decode[execution.Error](t, r).Code != "FORBIDDEN" {
		t.Errorf("read-only: %+v", r)
	}
	c, ctx = catchUpServer(t, false, &fakePublisher{}, f)
	for _, bad := range []map[string]any{
		{"project": "p", "agent": "A1"}, {"project": "p", "agent": "a/../b"}, {"project": "../p", "agent": "a1"}, {"project": "p", "agent": "a1", "workspace": "Main"},
		{"project": "p", "agent": ""}, {"agent": "a1"}, {"project": "p", "agent": strings.Repeat("a", 40)},
	} {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "catch_up_branch", Arguments: bad})
		if err == nil && !r.IsError {
			t.Errorf("%v accepted", bad)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the service was called %v", f.calls)
	}
}

func TestCatchUpBranchMapsTheClosedWordsToTypedErrors(t *testing.T) {
	for word, code := range map[string]string{"publish_catch_up_diverged": "FORBIDDEN", "publish_catch_up_gone": "FORBIDDEN", "publish_not_published": "FORBIDDEN", "publish_catch_up_pending": "FORBIDDEN",
		"publish_workspace_running": "FORBIDDEN", "publish_unreachable": "UPSTREAM_FAILURE", "publish_workflow_change": "INVALID_INPUT"} {
		w := word
		f := &fakeCatchUp{fn: func() (CatchUpResult, error) {
			return CatchUpResult{}, &PublishFailure{Word: w, Sentence: "the sentence of " + w}
		}}
		c, ctx := catchUpServer(t, false, &fakePublisher{}, f)
		r, _ := c.CallTool(ctx, &sdk.CallToolParams{Name: "catch_up_branch", Arguments: map[string]any{"project": "p", "agent": "a1"}})
		e := decode[execution.Error](t, r)
		if !r.IsError || e.Code != code || e.Reason != word || !strings.Contains(e.Message, word) {
			t.Errorf("%s: %+v", word, e)
		}
	}
}

func TestTheCatchUpDescriptionSaysItCountsAgainstTheHourlyLimit(t *testing.T) {
	if !strings.Contains(catchUpBranchDescription, "counts against the same hourly limit") {
		t.Error("the description does not say that catch-ups count against the hourly limit")
	}
}
