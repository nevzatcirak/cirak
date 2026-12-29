package workspace

import (
	"os"
	"strings"
	"testing"
)

// CLAUDE-LOGIN-2 (task #2445, D186, widening D185): the record says that every harness login and API key is asked from the person, once per machine, and lives in that
// person's own volume on that machine, never in a store of Cirak's; how a job finds out a sign-in is missing without reading a credential, what the console and Chat show,
// how the waiting job goes on; how a key passes the Bridge in memory only; the warning before a login ends; the live test of one volume shared while a login renews; and
// what a run can read.
func TestADR038A18AsksEveryLoginFromThePersonOncePerMachine(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A18-one-claude-sign-in-per-person.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A18: every sign-in from the person, once per machine, in their own volume (CLAUDE-LOGIN-1 and -2, D185, D186)",
		"No product code is written by this record.", "D186",
		// 1. the volume
		"`cirak-login-<owner>`", "one volume for each person on each machine", "Claude Code and OpenCode", "## 3. Who may mount the volume", "never lists, inspects, reads, copies or logs",
		// 2. asking
		"This machine needs your sign-in", "without reading a credential", "exit code only", "\"Exits with code 0 if logged in, 1 if not.\"", "a link and a plain sentence",
		"never a code", "goes on by itself", "`waiting_for_sign_in`", "30 minutes", "`SIGN_IN_TIMEOUT`", "A cancel", "nothing is written",
		// 3. API keys
		"in memory only", "never in the store, a log, the audit or an error", "on its standard input", "`{file:", "D90", "`github_token`", "stay in the profiles",
		"`claude_oauth_token`", "`claude_credentials`", "the maintainer's host", "26 January", "never another person's default",
		// 4. the warning, a changed key
		"before a login ends", "typed again on each machine",
		// 5. the live test
		"## 6. Several containers on one volume while a login renews", "for the maintainer, live", "no worker uses", "one Claude run at a time", "UNVERIFIED",
		// 6. what a run can read
		"## 8. What a run in the container can read", "a separate key with a low limit",
		// the facts, the order, the questions
		"may not collect, store, or intermediate Claude.ai credentials or session tokens\"", "`CLAUDE_CODE_OAUTH_TOKEN`", "ranks above", "an empty working directory",
		"`ANTHROPIC_API_KEY`", "`apiKeyHelper`", "`opencode debug paths`", "the live test, the volume and the asking, the removal of the store",
		"DQ-L-1", "DQ-L-2", "DQ-L-3", "DQ-L-4", "DQ-L-5", "DQ-L-6", "DQ-L-7",
		// kept from CLAUDE-LOGIN-1 and its review
		"deleted only after", "`<state>/<id>/claude/.credentials.json`", "**The session history stays where it is**", "`internal/profiles/connect.go`",
		"ADR-038 A4's Claude Connect is not built as planned", "ADR-042's plan to send a token to a machine is dropped"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, bad := range []string{"Cirak reads the token", "the Bridge copies the credentials", "deleted before the new sign-in", "one subscription for several people",
		"API keys stay in the profiles", "the key is stored", "a guest signs in"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}
