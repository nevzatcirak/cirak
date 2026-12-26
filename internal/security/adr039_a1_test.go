package security

import (
	"os"
	"strings"
	"testing"
)

// OAUTH-1 (task #1938, D132): the amendment says what changes for several people, what the console approval costs in attack terms, what was read about the two vendors, the counted
// change-over, and keeps its questions for the maintainer and the planner.
func TestADR039A1SaysWhoOwnsAGrantHowItIsApprovedAndWhatIsUnverified(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-039-A1-several-people-and-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-039 Amendment A1", "D132", "**`owner`** is a field of every grant", "a store without `owner` on a grant is refused at start",
		"the request's principal is `grant.owner`", "Nothing in the request", "changes D75 item 3", "types the fingerprint", "**only the console's cookie**", "**only a stolen link**",
		"the consent page has **no approve control**", "`cirak oauth pair` stays", "https://claude.ai/api/mcp/auth_callback", "https://chatgpt.com/connector_platform_oauth_redirect",
		"CIMD is supported and \"the preferred client registration method\"", "two client profiles", "**DCR stays out.**", "outbound fetch by the Bridge", "no redirect followed",
		"**UNSTATED**", "UNVERIFIED", "OAuth gateway for ChatGPT", "**10 steps in claude.ai and 5 in the console**", "DQ-A1-1", "DQ-A1-2", "DQ-A1-3", "DQ-A1-4", "two security reviews"} {
		if !strings.Contains(s, w) {
			t.Errorf("the amendment does not say %q", w)
		}
	}
	for _, bad := range []string{"defaults to the single principal when a grant has no owner", "DCR is added", "the request names its principal"} {
		if strings.Contains(s, bad) {
			t.Errorf("the amendment says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}
