package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// SANDBOX-CREATE (task #1841): a workspace that refuses to start the bootstrap before any exec existed is a DEFINITE refusal: the tool answers its closed word (not
// UNKNOWN_OUTCOME with "a session may exist"), the key is free again, the hourly unit is given back, and the Bridge writes one line carrying the closed word.
func TestAWorkspaceRefusalBeforeAnyExecIsDefiniteAndLogsItsClosedWord(t *testing.T) {
	buf := captureLog(t)
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 1 })
	f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Refusal: "workspace_sandbox"}
	f.err = execution.Fail("FORBIDDEN", "workspace_sandbox: the workspace refused to start the bootstrap child; no session was made")
	const key = "key-cc-sandbox-1"
	_, err := e.s.call(context.Background(), "create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: key})
	if codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "workspace_sandbox") || strings.Contains(err.Error(), "may exist") || codeOf(err) == "UNKNOWN_OUTCOME" {
		t.Fatalf("the refusal: %v", err)
	}
	seen := 0
	line := oneLine(t, buf, &seen)
	wantKV(t, line, map[string]any{"outcome": "rejected", "accepted": false, "error_code": "FORBIDDEN", "refusal": "workspace_sandbox", "harness": "claudecode"})
	if _, ok := line["session_id"]; ok {
		t.Fatalf("a refused create logs a session id: %v", line)
	}
	// the key is free again and the hourly unit (the cap is 1) is back: the same key creates once the workspace allows it
	f.res, f.err = okCreate(), nil
	if _, err := e.s.call(context.Background(), "create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: key}); err != nil || f.n() != 2 {
		t.Fatalf("the key or the hourly unit was not given back: %v, %d", err, f.n())
	}
	if line := oneLine(t, buf, &seen); line["refusal"] != nil {
		t.Fatalf("a later create still carries the refusal: %v", line)
	}
}
