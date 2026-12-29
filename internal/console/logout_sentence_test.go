package console

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGOUT-SENTENCE (task #2329, D165): signing out of the console leaves the provider's session open, and the page after it says so in one plain sentence. The console does not call the provider's
// end_session_endpoint (nor anything else at the provider), and the session of the console ends at once.

func TestTheLogoutPageSaysTheProvidersSessionStaysOpenAndCallsNothing(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	ses := r.login(t)
	before := r.ct.all.Load()
	w := serve(r.g, bare("GET", loginLogout, ses))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || !hasCleared(w.Result().Cookies(), sessionCookie) {
		t.Fatalf("logout: %d %q %v", w.Code, w.Header().Get("Content-Type"), w.Result().Cookies())
	}
	// one plain sentence: the console's session has ended, the provider's stays open, signing in again may ask for no password
	for _, want := range []string{"signed out of the console", "stays open", "may ask for no password"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not say %q: %q", want, body)
		}
	}
	if strings.Count(body, ".") != 1 || strings.Count(body, "\n") != 1 || !strings.HasSuffix(body, ".\n") || len(body) > 300 {
		t.Errorf("the page is not one plain sentence: %q", body)
	}
	for _, bad := range []string{"<", "tester", "user-1", ses.Value, "http"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	if n := r.ct.all.Load(); n != before {
		t.Errorf("the logout called the provider %d time(s): the end_session_endpoint is not called (D165)", n-before)
	}
	if w := serve(r.g, bare("GET", "/health", ses)); w.Code != http.StatusForbidden {
		t.Errorf("the session is alive after logout: %d", w.Code)
	}
	// a request from another site is still refused and says nothing of the sentence
	if w := serve(r.g, logoutWith(r.login(t), "cross-site")); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "stays open") {
		t.Errorf("cross-site: %d %q", w.Code, w.Body.String())
	}
}

func TestTheDocumentsNameD165InsteadOfTheOpenQuestionOfTheLogout(t *testing.T) {
	// README-USER (task #2354): the user guides say the decision in words, without its number; the number is in the developers' notes and the runbook under docs/internal
	for _, f := range []string{"../../docs/deploy/LOGIN_KEYCLOAK.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		d := string(b)
		if !strings.Contains(d, "This is decided: the console does not call Keycloak's end-session address") {
			t.Errorf("%s does not say the decision", f)
		}
		for _, old := range []string{"KC-DQ-1", "is the maintainer's question", "Whether the console should call Keycloak's end-session address"} {
			if strings.Contains(d, old) {
				t.Errorf("%s still has the open question: %q", f, old)
			}
		}
	}
	for _, f := range []string{"../../docs/internal/LOGIN_KEYCLOAK.md", "../../docs/adr/ADR-031-A4-login-through-a-generic-oidc-provider.md", "../../docs/internal/CONSOLE.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		d := string(b)
		if !strings.Contains(d, "D165") {
			t.Errorf("%s does not name D165", f)
		}
		for _, old := range []string{"KC-DQ-1", "is the maintainer's question", "Whether the console should call Keycloak's end-session address"} {
			if strings.Contains(d, old) {
				t.Errorf("%s still has the open question: %q", f, old)
			}
		}
	}
}
