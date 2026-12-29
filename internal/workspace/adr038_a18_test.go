package workspace

import (
	"os"
	"strings"
	"testing"
)

// CLAUDE-LOGIN-1 (task #2425, D185): the record says where a person's Claude sign-in lives (their own volume, never read by Cirak), how Cirak learns only yes or no,
// what is left to try live, the move away from the stored token (deleted only after the new sign-in works), what a run can still read, and that API keys stay.
func TestADR038A18KeepsTheClaudeSignInInThePersonsOwnVolume(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A18-one-claude-sign-in-per-person.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A18: one Claude sign-in for each person, in their own volume (CLAUDE-LOGIN-1, D185)",
		"`cirak-claude-<owner>`", "never lists, inspects, reads, copies or logs", "`claude auth status`", "exit code only", "\"Exits with code 0 if logged in, 1 if not.\"",
		"may not collect, store, or intermediate Claude.ai credentials or session tokens\"", "`CLAUDE_CODE_OAUTH_TOKEN`", "ranks above", "deleted only after",
		"26 January", "`projects/`", "`history.jsonl`", "UNVERIFIED", "## 4. Several containers on one volume", "for the maintainer, live",
		"## 7. API keys", "stay in the profiles", "DQ-CL-1", "DQ-CL-2", "DQ-CL-3", "DQ-CL-4", "DQ-CL-5", "No product code is written by this record.", "`claude_oauth_token`", "`claude_credentials`",
		// FIX-2426 (task #2429, P2-1..3 of #2427 and the audit handed over)
		"`ANTHROPIC_AUTH_TOKEN`", "`ANTHROPIC_API_KEY`", "`apiKeyHelper`", "`CLAUDE_CODE_USE_BEDROCK`", "an empty working directory", "exit code 0 means some credential",
		"`<state>/<id>/claude/.credentials.json`", "`<state>/<id>/profile/`", "**The session history stays where it is**", "one machine is one person's",
		"`internal/profiles/connect.go`", "`internal/workspace/docker/profile.go`", "`internal/workspace/wsrun/run.go`", "`internal/workspace/docker/body.go`", "`internal/dashboard/connections.go`",
		"ADR-038 A4's Claude Connect is not built as planned", "ADR-042's plan to send a token to a machine is dropped"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, bad := range []string{"Cirak reads the token", "the Bridge copies the credentials", "deleted before the new sign-in", "one subscription for several people"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}
