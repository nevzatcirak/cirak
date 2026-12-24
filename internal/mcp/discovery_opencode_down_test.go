package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/security"
)

// Task #1694: after an OpenCode restart the live Bridge answered list_sessions with UPSTREAM_FAILURE for about two minutes, Claude sessions included. A slow or absent OpenCode
// makes the OpenCode part unavailable (as a failed Claude discovery already makes the Claude part unavailable, claudeViews), and the Claude sessions are still listed. A caller that
// gave up still gets its error, and without the Claude adapter the error is unchanged.

func downServer(t *testing.T, hang bool) *Server {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hang {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(func() { close(release); upstream.Close() })
	c, err := opencode.New(upstream.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := security.New([]string{root}, []string{"ses_oc"})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Client: c, Policy: p, Token: strings.Repeat("t", 32), nativeBudget: 300 * time.Millisecond}
}

func TestASlowOrAbsentOpenCodeDoesNotHideTheClaudeSessions(t *testing.T) {
	for _, hang := range []bool{true, false} {
		s := downServer(t, hang)
		enableClaude(t, s)
		for _, tool := range []string{"list_sessions", "find_sessions"} {
			out, err := s.call(context.Background(), tool, args{})
			if err != nil {
				t.Fatalf("hang=%v %s: %v", hang, tool, err)
			}
			var ids []string
			switch v := out.(type) {
			case Sessions:
				for _, x := range v.Sessions {
					ids = append(ids, x.SessionID)
				}
			case FoundSessions:
				for _, x := range v.Sessions {
					ids = append(ids, x.SessionID)
				}
			}
			if strings.Join(ids, ",") != claudeGlobal {
				t.Errorf("hang=%v %s = %v, want the Claude session alone", hang, tool, ids)
			}
		}
	}
}

func TestWithoutClaudeAnAbsentOpenCodeStillFailsTheCall(t *testing.T) {
	for _, hang := range []bool{true, false} {
		s := downServer(t, hang)
		if _, err := s.call(context.Background(), "list_sessions", args{}); err == nil {
			t.Errorf("hang=%v: no error without the Claude adapter", hang)
		}
	}
}

func TestACallerThatGaveUpGetsItsErrorNotAPartialList(t *testing.T) {
	s := downServer(t, true)
	enableClaude(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.call(ctx, "list_sessions", args{}); err == nil {
		t.Error("a caller whose context ended got a list")
	}
}

// The dashboard's session list follows the same rule: a slow or absent OpenCode leaves the Claude rows on the page (the health line says what failed).
func TestTheDashboardStillListsTheClaudeRowsWhenOpenCodeIsDown(t *testing.T) {
	for _, hang := range []bool{true, false} {
		s := downServer(t, hang)
		enableClaude(t, s)
		rows, err := s.DashboardSource(nil).Sessions(context.Background())
		if err != nil {
			t.Fatalf("hang=%v: %v", hang, err)
		}
		if len(rows) != 1 || rows[0].Harness != "claudecode" || "claudecode:"+rows[0].ID != claudeGlobal {
			t.Errorf("hang=%v: rows %+v, want the Claude row alone", hang, rows)
		}
	}
	s := downServer(t, false)
	if _, err := s.DashboardSource(nil).Sessions(context.Background()); err == nil {
		t.Error("without the Claude adapter an absent OpenCode is no longer an error on the dashboard")
	}
}

// Only the upstream's failure leaves the OpenCode part out: an ACL over the 1000 bound (ADR-012: fail explicitly) still fails the call with the Claude adapter on.
func TestAnOversizedACLStillFailsTheCallWithClaudeOn(t *testing.T) {
	s := downServer(t, false)
	enableClaude(t, s)
	for i := 0; i <= maxDiscovered; i++ {
		s.Policy.Sessions[fmt.Sprintf("ses_%06d", i)] = true
	}
	if _, err := s.call(context.Background(), "list_sessions", args{}); err == nil || envelope(err).Code != "INVALID_INPUT" {
		t.Errorf("an oversized ACL with Claude on: %v", err)
	}
}
