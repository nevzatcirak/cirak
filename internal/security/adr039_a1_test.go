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

// FIX-1984 (review #1992): the attack table rests on ADR-031's real design (a stolen console cookie yields a read-only dashboard and no shell; the shell has its own second factor), the
// route that approves is a state-changing one that ADR-031 must be amended for, the console must not call the admin socket, and the sentences the maintainer decides on cannot change by accident.
func TestADR039A1RestsOnADR031AndKeepsTheMaintainersQuestionsHis(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-039-A1-several-people-and-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{
		// P1-1: the premise from ADR-031
		"ADR-031 section 5", "code-server's own password", "read-only dashboard", "a stolen console cookie today yields", "with **no second factor**", "a **new class**",
		"Candidate mitigations (written here, not decided", "fresh re-authentication", "a hold of 10 minutes", "created from a shell",
		// P2-1: CSRF and ADR-031 section 3
		"Typing the fingerprint is **not** a CSRF defence", "per-request token", "`Origin` required and exactly `https://<console host>`", "ADR-031 must be amended",
		// P2-2: the boundary
		"never the admin socket", "ADR-020 (b)", "`console.oauth_socket`", "one operation", "an audit line that carries `approved_by`", "a compromise of the gate or a bypass of oauth2-proxy could then mint a grant",
		// P3-1
		"the fingerprint does **not** stop phishing", "the exact claude.ai callback", "redeeming the code needs the client secret",
		// P3-2
		"denial of service", "at most 3 live grants per owner", "counts per owner, not per client", "cannot add ChatGPT",
		// P3-3
		"https://developers.openai.com/apps-sdk/build/auth", "https://claude.com/docs/connectors/building/authentication",
		// P3-4 / P3-5: what is the maintainer's
		"**DQ-A1-1 (for the maintainer; D19 exception for authentication;", "**DQ-A1-3 (for the maintainer; D19 exception for authentication;", "**proposed** default", "has not happened for claude.ai",
		"the Connections page shows a notice", "refused at use",
		// S7 additions
		"resolve the host once and connect to that IP", "a size cap before parsing", "`client_id` equal to the fetched URL",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("the amendment does not say %q", w)
		}
	}
	for _, bad := range []string{"so this is **not a new class**", "Nothing here makes it stronger than the cookie", "The console calls the Bridge's admin socket", "default **true once S2 exists**",
		"the fingerprint typed in the console must match **the page the owner is looking at**", "DQ-A1-1 (decided", "DQ-A1-3 (decided", "`console.approval` is decided"} {
		if strings.Contains(s, bad) {
			t.Errorf("the amendment still says %q", bad)
		}
	}
	// the numbers and conditions the maintainer reads must be the ones in the text
	for _, w := range []string{"at most 3 live grants per owner", "90 days"} {
		if strings.Count(s, w) < 1 {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(s, "at most 30 ") {
		t.Errorf("the cap changed")
	}
}
