package dashboard

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-044 P1: the audit ring keeps the owner of every line apart from what it shows, and the pages that read it (the page and its JSON twin) hold only the lines of the person of the
// request, which the handler decides once from the operator the gate sent. A request with another operator never sees a line of the first, and the first sees nothing of theirs.
func TestTheAuditPagesHoldOnlyTheLinesOfThePersonOfTheRequest(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(operator string) string { return operator } // the later slice maps an operator to a person; here they are the same
	ring := NewAuditRing()
	l := slog.New(NewAuditTee(newRecording(slog.LevelInfo), ring))
	l.Info("explicit interrupt", "event", "interrupt", "tool", "interrupt_execution", "execution_id", "exec_of_bob", "owner", "bob")
	l.Info("explicit interrupt", "event", "interrupt", "tool", "interrupt_execution", "execution_id", "exec_of_carol", "owner", "carol")
	l.Info("explicit interrupt", "event", "interrupt", "tool", "interrupt_execution", "execution_id", "exec_of_default") // no owner: the fixed owner's
	h := NewHandlerOptions(NullSource{}, nil, Options{Audit: ring})
	read := func(operator, path string) string {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Cirak-Operator", operator)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s as %q: %d", path, operator, w.Code)
		}
		return w.Body.String()
	}
	for _, path := range []string{"/audit", "/api/audit"} {
		bob, carol, fixed := read("bob", path), read("carol", path), read("default", path)
		if !strings.Contains(bob, "exec_of_bob") || strings.Contains(bob, "exec_of_carol") || strings.Contains(bob, "exec_of_default") {
			t.Errorf("%s: bob reads %s", path, bob)
		}
		if !strings.Contains(carol, "exec_of_carol") || strings.Contains(carol, "exec_of_bob") || strings.Contains(carol, "exec_of_default") {
			t.Errorf("%s: carol reads another's line", path)
		}
		if !strings.Contains(fixed, "exec_of_default") || strings.Contains(fixed, "exec_of_bob") || strings.Contains(fixed, "exec_of_carol") {
			t.Errorf("%s: the fixed owner reads another's line (no cross-owner read, not even the administrator's)", path)
		}
	}
	var twin struct{ Entries []AuditEntry }
	if err := json.Unmarshal([]byte(read("bob", "/api/audit")), &twin); err != nil || len(twin.Entries) != 1 || strings.Contains(read("bob", "/api/audit"), `"owner"`) {
		t.Errorf("the JSON twin: %v %d entries; the owner must not be shown", err, len(twin.Entries))
	}
}
