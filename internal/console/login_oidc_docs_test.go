package console

import (
	"os"
	"strings"
	"testing"
)

// LOGIN-OIDC (task #2020, D141): the record says where the login can live, how a fresh login reaches the gate, what an identity is, how a provider is tested before it is on and why the last
// way in cannot be closed, what a provider must support, and the slices. It changes no D-item and puts the maintainer's questions to him.
const loginOIDCRecord = "../../docs/adr/ADR-031-A4-login-through-a-generic-oidc-provider.md"

func readLoginRecord(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(loginOIDCRecord)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLoginOIDCRecordSettlesTheSixPointsAndMarksWhatIsUnverified(t *testing.T) {
	s := readLoginRecord(t)
	for _, w := range []string{"# ADR-031 Amendment A4", "PROPOSED", "D141", "no code",
		// 1 where the login lives
		"Multiple-providers is not yet working", "issues/926", "two instances", "another front", "the gate does OIDC itself", "oauth2-proxy stays the way in for GitHub",
		// 2 fresh login
		"`prompt=login`", "`max_age`", "`auth_time`", "REQUIRED", "no check of `auth_time`", "the pairing code", "loginURLParameters",
		// 3 identity
		"`(iss, sub)`", "numeric", "`user.Login`", "never the email", "linking", "from a session that is already signed in",
		// 4 who may enter, and the way back
		"draft", "tested", "`on`", "the last way in", "`cirak console login reset`", "fail closed",
		// 5 checklist and stand-in
		"`code_challenge_methods_supported`", "S256", "`end_session_endpoint`", "Keycloak", "Shyntr", "stand-in provider", "alg: none",
		// 6 slices
		"### Slices", "L0", "L1", "L2", "L3", "L4", "RED",
		// D147, D148 and the review of L0 (#2116)
		"### 4a. Counts and the way in", "sealed in a short-lived `__Host-` cookie", "The bound is two-sided", "ahead of now", "`azp` must be the client", "`iat` must be present and not more than the skew (30 s) ahead of now", "`nbf` is judged only when it is present", "On the login paths the gate reads no proxy identity", "checked first, in constant time", "never refused by any failure count",
		"internal/oidccheck/oidctest",
		"DQ-OIDC-1", "DQ-OIDC-2", "DQ-OIDC-3", "DQ-OIDC-4", "UNVERIFIED", "VERIFIED", "not for rc.23",
		// D144
		"## 8. Answered by D144", "**Decided (D144, DQ-OIDC-1): C**", "GitHub stays as it is, behind oauth2-proxy", "at most 4 identities per person", "two independent security reviews for every slice", "**Plus**", "no worker contacts it", "will be installed under `nevzatcirak.com`", "pinned by digest", "L0 to L3 do not wait for Shyntr"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}

// What the record must not claim: that oauth2-proxy offers two providers, that it checks a fresh login, that GitHub can give auth_time, that the email links two logins, or that a setting can be on untested.
func TestLoginOIDCRecordMakesNoClaimTheEvidenceDoesNotSupport(t *testing.T) {
	s := readLoginRecord(t)
	for _, bad := range []string{"**Recommendation: C**", "(recommended: the only option", "oauth2-proxy offers two providers", "oauth2-proxy checks `auth_time`", "GitHub gives `auth_time`", "the email links", "may be switched on untested", "Shyntr supports PKCE", "Shyntr honours `max_age`"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
}

// The two records it amends point to it, and ADR-039 A1's own pinned text is unchanged (its tests live in internal/security).
func TestLoginOIDCRecordIsReachedFromTheRecordsItAmends(t *testing.T) {
	for _, f := range []string{"../../docs/adr/ADR-031-remote-operator-console.md", "../../docs/adr/ADR-039-A1-several-people-and-the-console.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "ADR-031-A4-login-through-a-generic-oidc-provider.md") {
			t.Errorf("%s does not point to the A4 record", f)
		}
	}
}
