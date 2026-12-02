package config

import (
	"strings"
	"testing"
)

func TestRoutingListsValidateExactNames(t *testing.T) {
	goodModels := []string{"provider/a", "vertex/claude-3-5-sonnet@20240620", "p/x+y"}
	if err := ValidateOpenCodeModels(goodModels); err != nil {
		t.Fatal(err)
	}
	goodAgents := []string{"build", "plan", "custom-agent_1"}
	if err := ValidateOpenCodeAgents(goodAgents); err != nil {
		t.Fatal(err)
	}
	goodClaude := []string{"sonnet", "opus", "claude-sonnet-4-5-20250929"}
	if err := ValidateClaudeModels(goodClaude); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "provider", "/model", "provider/", "provider//model", "provider/a b", "provider/a\n"} {
		if err := ValidOpenCodeModel(bad); err == nil {
			t.Errorf("model %q accepted", bad)
		}
	}
	for _, bad := range []string{"", "-build", "build agent", "a/b", strings.Repeat("a", 65)} {
		if err := ValidOpenCodeAgent(bad); err == nil {
			t.Errorf("agent %q accepted", bad)
		}
	}
	// the send_prompt bounds apply to the config entries too (A #727 P3-4).
	if err := ValidOpenCodeModel("p/" + strings.Repeat("a", 126)); err != nil {
		t.Errorf("a 128-byte model must be accepted: %v", err)
	}
	if err := ValidOpenCodeModel("p/" + strings.Repeat("a", 127)); err == nil {
		t.Error("a 129-byte model was accepted")
	}
	if err := ValidOpenCodeAgent(strings.Repeat("a", 64)); err != nil {
		t.Errorf("a 64-byte agent must be accepted: %v", err)
	}
	if err := ValidateOpenCodeModels([]string{"p/a", "p/a"}); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("duplicate model accepted: %v", err)
	}
	if err := ValidateOpenCodeAgents([]string{"build", "build"}); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("duplicate agent accepted: %v", err)
	}
}

func TestAgentPermissionsParseAndWarn(t *testing.T) {
	m, err := ParseAgentPermissions(`{"build":{"edit":"allow","bash":"ask"},"plan":{"edit":"deny","bash":"deny"}}`)
	if err != nil {
		t.Fatal(err)
	}
	got := WarnAgentPermissions(m)
	if len(got) != 1 || got[0] != "build" {
		t.Fatalf("warnings = %v, want build", got)
	}
	for _, bad := range []string{`[]`, `{"build":{"edit":"ask","extra":"x"}}`, `{"bad name":{"edit":"ask"}}`} {
		if _, err := ParseAgentPermissions(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseRejectsEmptyRoutingLists(t *testing.T) {
	for _, in := range []string{
		`{"harness":{"opencode":{"models":[]}}}`,
		`{"harness":{"opencode":{"agents":[]}}}`,
		`{"harness":{"claude":{"models":[]}}}`,
	} {
		if _, err := Parse([]byte(in)); err == nil || !strings.Contains(err.Error(), "present and empty") {
			t.Errorf("%s: %v", in, err)
		}
	}
}

// ADR-030 S3: the aliases with a bracketed context window are outside the existing
// --model pattern; the narrow policy is kept and the value is refused, not silently mapped.
func TestClaudeBracketAliasRefused(t *testing.T) {
	if err := ValidClaudeModel("sonnet[1m]"); err == nil {
		t.Fatal("sonnet[1m] must be refused by the existing --model pattern")
	}
	if err := ValidClaudeModel("opus[1m]"); err == nil {
		t.Fatal("opus[1m] must be refused by the existing --model pattern")
	}
}
