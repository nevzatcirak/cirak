package console

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// ADR-031 S2: one console_access record per request, with the operator, the route template,
// the outcome and (allowed session routes only) the session id; never a raw URL, query,
// header or body byte.
func TestGateJournal(t *testing.T) {
	var got []Access
	g, up, _ := newGate(t, func(o *Options) {
		o.Journal = func(a Access) { got = append(got, a) }
	})

	if w := serve(g, req("GET", "/health")); w.Code != 200 {
		t.Fatalf("allowed health: %d", w.Code)
	}
	if w := serve(g, req("GET", "/session/opencode/ses_a?page=SECRET-QUERY-VALUE", with("X-Decoy", "HEADER-SECRET-VALUE"))); w.Code != 200 {
		t.Fatalf("allowed session: %d", w.Code)
	}
	bad := req("GET", "/session/opencode/ses_a?page=SECRET-QUERY-VALUE")
	bad.Header.Set(HeaderGate, "wrong")
	if w := serve(g, bad); w.Code != 403 {
		t.Fatalf("refused session: %d", w.Code)
	}
	if w := serve(g, req("GET", "/nope?SECRET-QUERY-VALUE=1")); w.Code != 404 {
		t.Fatalf("refused path: %d", w.Code)
	}
	if up.count() != 2 {
		t.Fatalf("upstream calls = %d", up.count())
	}
	want := []Access{
		{Operator: testUser, Route: "/health", Outcome: "allowed"},
		{Operator: testUser, Route: "/session/{harness}/{id}", Outcome: "allowed", SessionID: "opencode:ses_a"},
		{Route: "/session/{harness}/{id}", Outcome: "refused", Reason: "secret"},
		{Route: "", Outcome: "refused", Reason: "path"},
	}
	if len(got) != len(want) {
		t.Fatalf("journal records = %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	line := fmt.Sprint(got)
	for _, secret := range []string{"SECRET-QUERY-VALUE", "HEADER-SECRET-VALUE"} {
		if strings.Contains(line, secret) {
			t.Fatalf("the journal carries %q: %s", secret, line)
		}
	}
}

// The production line is the same slog shape as the Bridge's AUDIT-01 lines; the record test
// above pins the fields, this pins the emitted keys and the omission of reason/session_id when
// they do not apply.
func TestSlogAccessLine(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(old)

	slogAccess(Access{Operator: testUser, Route: "/session/{harness}/{id}", Outcome: "allowed", SessionID: "opencode:ses_a"})
	line := buf.String()
	for _, want := range []string{
		`"event":"console_access"`, `"operator":"maintainer-decoy"`, `"route":"/session/{harness}/{id}"`,
		`"outcome":"allowed"`, `"session_id":"opencode:ses_a"`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("allowed line lacks %s: %s", want, line)
		}
	}
	if strings.Contains(line, `"reason"`) {
		t.Errorf("an allowed line carries a reason: %s", line)
	}

	buf.Reset()
	slogAccess(Access{Route: "/health", Outcome: "refused", Reason: "identity"})
	line = buf.String()
	for _, want := range []string{`"outcome":"refused"`, `"reason":"identity"`} {
		if !strings.Contains(line, want) {
			t.Errorf("refused line lacks %s: %s", want, line)
		}
	}
	if strings.Contains(line, `"session_id"`) {
		t.Errorf("a refused line carries a session id: %s", line)
	}
}

// R769 P3-3 (#771): a refused request on a route that keeps a query value must journal the reason and nothing of the
// query: the audit route accepts page=<digits>, so the value really reaches the gate's target, and the journal record
// (its fields and its formatted line) never carries it.
func TestRefusalJournalHasTheReasonAndNoQuery(t *testing.T) {
	var got []Access
	g, up, _ := newGate(t, func(o *Options) { o.Journal = func(a Access) { got = append(got, a) } })
	for reason, mod := range map[string]func(*http.Request){
		"secret":   with(HeaderGate, "wrong"),
		"identity": with(HeaderUser, "someone-else"),
		"origin":   with("Origin", "https://evil.example"),
	} {
		got = nil
		r := req("GET", "/audit?page=7&archived=1&x=SECRET-QUERY-VALUE", mod, with("X-Decoy", "HEADER-SECRET-VALUE"))
		if w := serve(g, r); w.Code != 403 {
			t.Fatalf("%s: status %d", reason, w.Code)
		}
		if len(got) != 1 || got[0].Outcome != "refused" || got[0].Reason != reason || got[0].Operator != "" || got[0].SessionID != "" {
			t.Fatalf("%s: records = %+v", reason, got)
		}
		line := fmt.Sprintf("%+v", got[0])
		for _, banned := range []string{"page=7", "archived", "SECRET-QUERY-VALUE", "HEADER-SECRET-VALUE", "?"} {
			if strings.Contains(line, banned) {
				t.Errorf("%s: the refusal record carries %q: %s", reason, banned, line)
			}
		}
		if got[0].Route != "/audit" {
			t.Errorf("%s: route = %q, want the template /audit", reason, got[0].Route)
		}
	}
	if up.count() != 0 {
		t.Fatalf("upstream calls = %d", up.count())
	}
}
