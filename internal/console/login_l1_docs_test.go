package console

import (
	"os"
	"strings"
	"testing"
)

// LOGIN-L1: the record says what the code does, and the operator's page names the two keys.
func TestTheRecordAndTheConsolePageSayWhatSliceL1Does(t *testing.T) {
	s := readLoginRecord(t)
	for _, w := range []string{"## 9. Slice L1 as built (task #2083)", "`console.login`", "`console.login_providers`", "`oidc` alone is **refused**", "`/login/oidc/callback`", "byte-equal", "`oidccheck.VerifyIDToken`", "`__Host-cirak_session`",
		"`via=oidc`", "never** falls through to allow", "RFC 9207", "is never read", "The code-server hosts stay on the forward-auth path", "at most 4 in flight for one peer and 64 in all", "`Sec-Fetch-Site` with any value but `same-origin` or `none`", "with **no port**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	b, err := os.ReadFile("../../docs/deploy/CONSOLE.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"`console.login`", "CIRAK_CONSOLE_LOGIN", "`console.login_providers`", "CIRAK_CONSOLE_LOGIN_PROVIDERS", "## Login through an OIDC provider (LOGIN-L1", "exactly** `https://<first host of console.hosts>/login/oidc/callback`", "without** a forward-auth rejection"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("CONSOLE.md does not say %q", w)
		}
	}
}
