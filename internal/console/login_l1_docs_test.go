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
		"`via=oidc`", "never** falls through to allow", "RFC 9207", "is never read", "The code-server hosts stay on the forward-auth path", "seals them, with the time, into the `__Host-cirak_oidc` cookie", "keeps **nothing per start**", "**The secret first (D148, review #2107 P1-1' and P2-1'; sharpens D147).**", "is never refused by a failure count", "`busy`", "at most four at once", "good for one exchange", "`token_type` Bearer", "`Sec-Fetch-Site` with any value but `same-origin` or `none`", "with **no port**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	b, err := os.ReadFile("../../docs/internal/CONSOLE.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"`console.login`", "CIRAK_CONSOLE_LOGIN", "`console.login_providers`", "CIRAK_CONSOLE_LOGIN_PROVIDERS", "## Login through an OIDC provider (LOGIN-L1", "exactly** `https://<first host of console.hosts>/login/oidc/callback`", "without** a forward-auth rejection", "No flood of requests can stop a request that carries the proxy secret or a valid session", "sealed cookie of the browser"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("CONSOLE.md does not say %q", w)
		}
	}
}
