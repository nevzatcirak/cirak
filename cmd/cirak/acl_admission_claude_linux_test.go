//go:build linux

package main

import (
	"strings"
	"testing"
)

// ADR-029 A1: root admission covers OpenCode sessions only; a Claude Code session is admitted by the operator
// list alone (ADR-021 section 6), so the adapter cannot run, or pass config check, without acl.sessions.

func TestClaudeAdapterRequiresAnExplicitSessionList(t *testing.T) {
	env := claudeEnv(t)
	if h, err := openClaude(envFn(env), []string{"/ws"}, nil, false); err == nil || h != nil || !strings.Contains(err.Error(), "acl.sessions") {
		t.Errorf("a writer started the Claude Code adapter without an explicit session list: %v %v", h, err)
	}
	// a read-only ingress never starts the adapter, so it is not refused for the missing list
	if h, err := openClaude(envFn(env), []string{"/ws"}, nil, true); h != nil || err != nil {
		t.Errorf("read-only: %v %v", h, err)
	}
}

func TestCheckRefusesClaudeWithoutAnExplicitSessionList(t *testing.T) {
	f := newFixture(t)
	f.write(t, rootAdmissionConfig)
	env := claudeEnv(t)
	env["CIRAK_WRITER_LOCK_DIR"] = f.locks
	out, code := check(t, f, env, "--config", f.cfg)
	if code == 0 || !strings.Contains(out, "acl.sessions") || !strings.Contains(out, "root admission covers OpenCode sessions only") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}
