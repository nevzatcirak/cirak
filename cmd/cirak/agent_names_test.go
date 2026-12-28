package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
)

// D166 (task #2337): a new agent with no name is named from the hint (the session's title) when the name is free; else as before (a2, a3, ...). The first agent main, a name that is given
// and a name that exists stay as they are.
func TestANewAgentWithNoNameIsNamedFromTheHint(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	hinted := func(h string) context.Context { return mcp.WithAgentHint(ctx, h) }
	agentOf := func(c context.Context, name string) string {
		t.Helper()
		_, _, got, err := r.e.workDirAgent(c, seedProject, name, "")
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		return got.agent
	}
	// the first agent of a workspace made now is main, whatever the hint says
	if got := agentOf(hinted("login-keycloak"), ""); got != "main" {
		t.Fatalf("the first agent is %q", got)
	}
	if got := agentOf(hinted("login-keycloak"), ""); got != "login-keycloak" {
		t.Errorf("a free hint: %q", got)
	}
	// the hint is taken now: a number is added, within the 16 characters
	if got := agentOf(hinted("login-keycloak"), ""); got != "login-keycloak-2" {
		t.Errorf("a taken hint: %q", got)
	}
	if got := agentOf(hinted("login-keycloak"), ""); got != "login-keycloak-3" {
		t.Errorf("a second taken hint: %q", got)
	}
	// a hint of 16 characters that is taken leaves room for the number
	agentOf(hinted("abcdefghijklmnop"), "")
	if got := agentOf(hinted("abcdefghijklmnop"), ""); got != "abcdefghijklmn-2" || len(got) > 16 {
		t.Errorf("a taken 16-character hint: %q", got)
	}
	// no hint: as today
	if got := agentOf(ctx, ""); got != "a2" {
		t.Errorf("no hint: %q", got)
	}
	// a name that is given wins over the hint; a name that exists is that agent (no new one)
	if got := agentOf(hinted("docs-traefik"), "docs"); got != "docs" {
		t.Errorf("a given name: %q", got)
	}
	if got := agentOf(hinted("docs-traefik"), "docs"); got != "docs" {
		t.Errorf("an existing name: %q", got)
	}
	if got := agentOf(hinted("docs-traefik"), ""); got != "docs-traefik" {
		t.Errorf("a hint after a given name: %q", got)
	}
	// a hint that is not a name is dropped
	if got := agentOf(hinted("../x"), ""); !strings.HasPrefix(got, "a") || strings.Contains(got, "/") {
		t.Errorf("a bad hint: %q", got)
	}
}
