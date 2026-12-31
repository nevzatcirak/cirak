package mcp

import (
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/access"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nevzatcirak/cirak/internal/cleanup"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

type fakeCleanup struct {
	asks []string
	err  *cleanup.Error
}

func (f *fakeCleanup) Request(_ context.Context, caller, kind, target, reason, key string) (cleanup.Result, *cleanup.Error) {
	f.asks = append(f.asks, caller+"|"+kind+"|"+target+"|"+reason+"|"+key)
	if f.err != nil {
		return cleanup.Result{}, f.err
	}
	return cleanup.Result{Record: cleanup.Record{ID: strings.Repeat("a", 32), Kind: kind, Target: target, State: "pending", Reason: reason, Expires: "2027-01-01T00:00:00Z"},
		Facts: cleanup.Facts{Exists: true, Goes: []string{"the copy"}, Against: []string{"a run is going"}}}, nil
}
func (f *fakeCleanup) View(_ context.Context, id string) (cleanup.Result, *cleanup.Error) {
	return cleanup.Result{Record: cleanup.Record{ID: id, Kind: "project", Target: "p", State: "changed"}}, nil
}

func cleanupServer(t *testing.T, readOnly bool, run CleanupRunner) (*sdk.ClientSession, context.Context) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), ReadOnly: readOnly, Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, Cleanup: run}}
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

func TestCleanupToolsExistOnlyWithAServiceAndNoToolDecides(t *testing.T) {
	c, ctx := cleanupServer(t, false, nil)
	if n := toolNames(t, c, ctx); hasName(n, "request_cleanup") || hasName(n, "get_cleanup_request") {
		t.Fatalf("registered with no service: %v", n)
	}
	c, ctx = cleanupServer(t, false, &fakeCleanup{})
	n := toolNames(t, c, ctx)
	if !hasName(n, "request_cleanup") || !hasName(n, "get_cleanup_request") {
		t.Fatalf("tools: %v", n)
	}
	for _, name := range n {
		l := strings.ToLower(name)
		if (strings.Contains(l, "cleanup") || strings.Contains(l, "request")) && (strings.Contains(l, "approve") || strings.Contains(l, "decide") || strings.Contains(l, "confirm") || strings.Contains(l, "remove")) {
			t.Errorf("a tool that could decide: %s", name)
		}
	}
	// the service the tools hold cannot decide: no method of it is one
	ty := reflect.TypeOf((*CleanupRunner)(nil)).Elem()
	for i := 0; i < ty.NumMethod(); i++ {
		if m := ty.Method(i).Name; m != "Request" && m != "View" {
			t.Errorf("the tools' service has %s", m)
		}
	}
}

func TestRequestCleanupMakesTheRequestAndAnswersWhatGoesAndWhatStandsAgainst(t *testing.T) {
	fake := &fakeCleanup{}
	c, ctx := cleanupServer(t, false, fake)
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "request_cleanup", Arguments: map[string]any{"kind": "project", "id": "shyntr", "reason": "<b>done</b>", "idempotency_key": "key-clean-0001"}})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	out := decode[CleanupOutput](t, r)
	if out.RequestID != strings.Repeat("a", 32) || out.Page != "/" || out.State != "pending" || len(out.Goes) != 1 || len(out.Against) != 1 || out.Stays == nil {
		t.Errorf("%+v", out)
	}
	if len(fake.asks) != 1 || !strings.HasSuffix(fake.asks[0], "|project|shyntr|<b>done</b>|key-clean-0001") {
		t.Errorf("the service was asked %v", fake.asks)
	}
	g, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "get_cleanup_request", Arguments: map[string]any{"request_id": out.RequestID}})
	if err != nil || g.IsError || decode[CleanupOutput](t, g).State != "changed" {
		t.Errorf("get: %v %+v", err, g)
	}
}

func TestRequestCleanupIsRefusedUnderReadOnlyAndForMissingOrExtraArguments(t *testing.T) {
	fake := &fakeCleanup{}
	c, ctx := cleanupServer(t, true, fake)
	r, _ := c.CallTool(ctx, &sdk.CallToolParams{Name: "request_cleanup", Arguments: map[string]any{"kind": "project", "id": "shyntr", "idempotency_key": "key-clean-0001"}})
	if r == nil || !r.IsError || decode[execution.Error](t, r).Code != "FORBIDDEN" || len(fake.asks) != 0 {
		t.Fatalf("read-only: %+v %v", r, fake.asks)
	}
	c, ctx = cleanupServer(t, false, fake)
	for name, a := range map[string]map[string]any{
		"no key":        {"kind": "project", "id": "shyntr"},
		"no kind":       {"id": "shyntr", "idempotency_key": "key-clean-0001"},
		"no id":         {"kind": "project", "idempotency_key": "key-clean-0001"},
		"a long reason": {"kind": "project", "id": "shyntr", "idempotency_key": "key-clean-0001", "reason": strings.Repeat("x", 900)},
	} {
		if r, _ := c.CallTool(ctx, &sdk.CallToolParams{Name: "request_cleanup", Arguments: a}); r == nil || !r.IsError {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(fake.asks) != 0 {
		t.Errorf("the service was asked: %v", fake.asks)
	}
}

func TestCleanupRefusalsKeepTheirClosedWord(t *testing.T) {
	for in, want := range map[string]string{cleanup.CodeLimit: "FORBIDDEN", cleanup.CodeIdem: "CONFLICT", cleanup.CodeNotFound: "NOT_FOUND", cleanup.CodeInvalid: "INVALID_INPUT"} {
		e := cleanupFail(&cleanup.Error{Code: in, Reason: "cleanup_rate"}).(*execution.Error)
		if e.Code != want || e.Reason != "cleanup_rate" || (in == cleanup.CodeLimit && !e.Retryable) {
			t.Errorf("%s: %+v", in, e)
		}
	}
	if got := cleanupCaller("../ev il\n"); got != "chatev" && !strings.HasPrefix(got, "chat") {
		t.Errorf("caller %q", got)
	}
}

func TestCleanUpIsTheFixedOwnersUntilThePeopleSliceOpensIt(t *testing.T) {
	fake := &fakeCleanup{}
	s := &Server{Owners: access.Fixed, Projects: &ProjectsConfig{Cleanup: fake}}
	for _, name := range []string{"request_cleanup", "get_cleanup_request"} {
		_, err := s.cleanupCall(context.Background(), name, args{CleanupKind: "project", CleanupID: "shyntr", IdempotencyKey: "key-clean-0001", RequestID: strings.Repeat("a", 32)})
		var e *execution.Error
		if !errors.As(err, &e) || e.Code != "FORBIDDEN" || len(fake.asks) != 0 {
			t.Errorf("%s with owners: %v %v", name, err, fake.asks)
		}
	}
}

type unreadFacts struct{ fakeCleanup }

func (unreadFacts) View(_ context.Context, id string) (cleanup.Result, *cleanup.Error) {
	return cleanup.Result{Record: cleanup.Record{ID: id, Kind: "project", Target: "p", State: "pending"}, FactsUnavailable: true}, nil
}

// A's P3-6 of #2964: facts that could not be read are said so, never three empty lists (which read as "nothing stands against it").
func TestAnAnswerWhoseFactsCouldNotBeReadSaysSoAndNamesNothingAsSafe(t *testing.T) {
	c, ctx := cleanupServer(t, false, &unreadFacts{})
	g, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "get_cleanup_request", Arguments: map[string]any{"request_id": strings.Repeat("b", 32)}})
	if err != nil || g.IsError {
		t.Fatalf("%v %+v", err, g)
	}
	out := decode[CleanupOutput](t, g)
	if !out.FactsUnavailable || len(out.Against) != 1 || !strings.Contains(out.Against[0], "could not be read") {
		t.Errorf("%+v", out)
	}
}

// A's P3-5 of #2964: a read of a request leaves the generic audit line of the call (it is no write); a request marks the call as written.
func TestReadingARequestIsNotMarkedAsAWriteButAskingIs(t *testing.T) {
	s := &Server{Token: strings.Repeat("t", 32), Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, Cleanup: &fakeCleanup{}}}
	for name, want := range map[string]bool{"get_cleanup_request": false, "request_cleanup": true} {
		mark := &auditMark{}
		ctx := context.WithValue(context.Background(), auditMarkKey{}, mark)
		_, _ = s.cleanupCall(ctx, name, args{RequestID: strings.Repeat("c", 32), CleanupKind: "project", CleanupID: "p", IdempotencyKey: "key-read-000000"})
		if mark.written.Load() != want {
			t.Errorf("%s: written = %v, want %v", name, mark.written.Load(), want)
		}
	}
}
