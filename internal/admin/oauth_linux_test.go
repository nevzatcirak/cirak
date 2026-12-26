//go:build linux

package admin

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// ADR-039 S2: the operator's two OAuth operations over the admin socket.

type stubPairer struct {
	pending []PendingRequest
	codes   map[string]string
	paired  []string
	dropped []string
	tried   []string // every Pair call, accepted or not
}

func (p *stubPairer) PendingRequests() []PendingRequest { return p.pending }
func (p *stubPairer) Pair(id string) (string, error) {
	p.tried = append(p.tried, id)
	c, ok := p.codes[id]
	if !ok {
		return "", errors.New("no such request")
	}
	p.paired = append(p.paired, id)
	return c, nil
}

func (p *stubPairer) Drop(id string) error {
	p.dropped = append(p.dropped, id)
	if id != reqA {
		return errors.New("no such request")
	}
	return nil
}

const reqA = "abcdefghijklmnop"

func startOAuth(t *testing.T) (*harness, *stubPairer) {
	t.Helper()
	h := start(t, os.Geteuid(), &stubReleaser{})
	p := &stubPairer{pending: []PendingRequest{{ID: reqA, ClientID: "cli_x", Redirect: "https://claude.ai/api/mcp/auth_callback", Resource: "https://b.example/mcp", Fingerprint: "ABCD1234", ExpiresAt: "2026-12-26T12:10:00Z"}}, codes: map[string]string{reqA: "7K3M9XQ2RT"}}
	h.srv.OAuth = p
	return h, p
}

func TestOAuthPendingListsTheRequestsAndWritesNoAuditLine(t *testing.T) {
	h, _ := startOAuth(t)
	r := call(t, h, Request{Op: OpOAuthPending})
	if r.Outcome != "ok" || len(r.OAuthPending) != 1 || r.OAuthPending[0].Fingerprint != "ABCD1234" || r.PairingCode != "" {
		t.Fatalf("%+v", r)
	}
	if n := len(h.logs.lines(t)); n != 0 {
		t.Errorf("%d audit lines for a read", n)
	}
	refused(t, call(t, h, Request{Op: OpOAuthPending, RequestID: reqA}), "INVALID_INPUT")
}

func TestOAuthPairReturnsTheCodeOnceAndTheLogNeverHasIt(t *testing.T) {
	h, p := startOAuth(t)
	r := call(t, h, Request{Op: OpOAuthPair, RequestID: reqA})
	if r.Outcome != "paired" || r.PairingCode != "7K3M9XQ2RT" || len(p.paired) != 1 {
		t.Fatalf("%+v", r)
	}
	line := onlyLine(t, h)
	wantFields(t, line, map[string]any{"event": "oauth_pair", "outcome": "paired", "request_id": reqA[:6], "principal": principal})
	if strings.Contains(h.logs.b.String(), "7K3M9XQ2RT") {
		t.Error("the pairing code is in the log")
	}
}

func TestOAuthPairRefusesABadIdAnExtraFieldAndAnUnknownRequest(t *testing.T) {
	h, p := startOAuth(t)
	for name, req := range map[string]Request{
		"no id":          {Op: OpOAuthPair},
		"a short id":     {Op: OpOAuthPair, RequestID: "abc"},
		"upper case id":  {Op: OpOAuthPair, RequestID: strings.ToUpper(reqA)},
		"an extra field": {Op: OpOAuthPair, RequestID: reqA, Ticket: "T1"},
	} {
		if r := call(t, h, req); r.Outcome != "refused" || r.PairingCode != "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	r := call(t, h, Request{Op: OpOAuthPair, RequestID: "zzzzzzzzzzzzzzzz"})
	refused(t, r, "NOT_FOUND")
	if len(p.paired) != 0 {
		t.Error("a refused request paired")
	}
}

func TestWithoutAnAuthorizationServerTheOAuthOpsAreUnsupportedAndNotListed(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	refused(t, call(t, h, Request{Op: OpOAuthPending}), "INVALID_INPUT")
	refused(t, call(t, h, Request{Op: OpOAuthPair, RequestID: reqA}), "INVALID_INPUT")
	hello := call(t, h, Request{Op: OpHello})
	for _, op := range hello.Ops {
		if strings.HasPrefix(op, "oauth_") {
			t.Errorf("hello lists %s in bearer mode", op)
		}
	}
	h2, _ := startOAuth(t)
	found := 0
	for _, op := range call(t, h2, Request{Op: OpHello}).Ops {
		if strings.HasPrefix(op, "oauth_") {
			found++
		}
	}
	if found != 3 {
		t.Errorf("hello lists %d oauth ops, want 3", found)
	}
	refused(t, call(t, h2, Request{Op: OpHello, RequestID: reqA}), "INVALID_INPUT")
}

// The fields of the other operations are refused by the OAuth ones and the other way round (WS-CLEAN-2 added workspace_id beside request_id).
func TestTheOAuthAndWorkspaceFieldsDoNotCrossOperations(t *testing.T) {
	h, p := startOAuth(t)
	refused(t, call(t, h, Request{Op: OpOAuthPair, RequestID: reqA, WorkspaceID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"}), "INVALID_INPUT")
	refused(t, call(t, h, Request{Op: OpOAuthPending, WorkspaceID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"}), "INVALID_INPUT")
	refused(t, call(t, h, Request{Op: OpHello, WorkspaceID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"}), "INVALID_INPUT")
	refused(t, call(t, h, validWithRequestID()), "INVALID_INPUT")
	refused(t, call(t, h, Request{Op: OpWorkspaceCacheClear, WorkspaceID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Ticket: "T-1", RequestID: reqA}), "INVALID_INPUT")
	if len(p.paired) != 0 {
		t.Error("a crossed request paired")
	}
}

func validWithRequestID() Request {
	r := validRequest()
	r.RequestID = reqA
	return r
}

// FIX-2019 (D143): the operator drops one waiting request.
func TestOAuthDropEndsOneRequestAndWritesOneAuditLineWithTheShortIdAndNoCode(t *testing.T) {
	h, p := startOAuth(t)
	r := call(t, h, Request{Op: OpOAuthDrop, RequestID: reqA})
	if r.Outcome != "dropped" || r.PairingCode != "" || len(p.dropped) != 1 || p.dropped[0] != reqA {
		t.Fatalf("%+v dropped=%v", r, p.dropped)
	}
	line := onlyLine(t, h)
	wantFields(t, line, map[string]any{"event": "oauth_drop", "outcome": "dropped", "request_id": reqA[:6], "principal": principal})
	if strings.Contains(h.logs.b.String(), reqA) {
		t.Error("the whole request id is in the log")
	}
}

func TestOAuthDropRefusesABadIdAnExtraFieldAndAnUnknownRequestAndNeverCallsTheAuthorizerForABadId(t *testing.T) {
	h, p := startOAuth(t)
	for name, req := range map[string]Request{
		"no id":          {Op: OpOAuthDrop},
		"a short id":     {Op: OpOAuthDrop, RequestID: "abc"},
		"upper case id":  {Op: OpOAuthDrop, RequestID: strings.ToUpper(reqA)},
		"a long id":      {Op: OpOAuthDrop, RequestID: reqA + "a"},
		"an extra field": {Op: OpOAuthDrop, RequestID: reqA, Ticket: "T1"},
		"a workspace id": {Op: OpOAuthDrop, RequestID: reqA, WorkspaceID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"},
	} {
		if r := call(t, h, req); r.Outcome != "refused" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if len(p.dropped) != 0 {
		t.Errorf("a malformed drop reached the authorizer: %v", p.dropped)
	}
	refused(t, call(t, h, Request{Op: OpOAuthDrop, RequestID: "zzzzzzzzzzzzzzzz"}), "NOT_FOUND")
	// the pairing refuses a malformed id before the authorizer, too (review #2028 P3-1, W3)
	for _, id := range []string{"abc", strings.ToUpper(reqA), reqA + "a"} {
		call(t, h, Request{Op: OpOAuthPair, RequestID: id})
	}
	if len(p.tried) != 0 {
		t.Errorf("a malformed pairing reached the authorizer: %v", p.tried)
	}
}

func TestWithoutAnAuthorizationServerDropIsUnsupported(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	refused(t, call(t, h, Request{Op: OpOAuthDrop, RequestID: reqA}), "INVALID_INPUT")
}
