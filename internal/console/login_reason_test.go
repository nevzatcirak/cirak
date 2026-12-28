package console

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-KEYCLOAK (task #2302, the maintainer's answer to question 2 of #2296): the page that answers the return from the provider says the closed reason word with its plain sentence, and nothing of the
// token or of the provider's own text.

// every reason the callback can refuse with has a sentence of its own
var callbackReasons = []string{reasonState, reasonProvider, reasonDown, reasonAddress, reasonToken, reasonID, reasonIdentity, reasonStale, reasonLink, reasonOff, reasonStepStale, reasonStepIdentity, reasonStepSession}

func TestEveryReasonOfTheCallbackHasASentenceOfItsOwnAndNoDetail(t *testing.T) {
	seen := map[string]string{}
	for _, r := range callbackReasons {
		if _, ok := callbackSentences[r]; !ok {
			t.Errorf("%s has no sentence of its own", r)
		}
		s := callbackWords(r)
		if len(s) < 20 || len(s) > 400 || !strings.HasSuffix(s, "\n") || !strings.Contains(s, "Reason: "+r+"\n") {
			t.Errorf("%s: %q", r, s)
		}
		if prev, dup := seen[s]; dup {
			t.Errorf("%s and %s share a sentence", r, prev)
		}
		seen[s] = r
		for _, bad := range []string{"%", "{", "<", "token ey", "Bearer"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s: the sentence holds %q", r, bad)
			}
		}
	}
	if len(callbackSentences) != len(callbackReasons) {
		t.Errorf("%d sentences for %d reasons", len(callbackSentences), len(callbackReasons))
	}
	// a reason nobody listed gets the general sentence and still names the word, never an echo of anything else
	if s := callbackWords("x"); !strings.Contains(s, "Reason: x") || len(s) > 400 {
		t.Errorf("unlisted: %q", s)
	}
}

func TestTheCallbackPageSaysTheReasonOfAFailedLoginAndNeverTheProvidersText(t *testing.T) {
	for name, c := range map[string]struct {
		k      oidctest.Knobs
		reason string
	}{
		"a wrong issuer":     {oidctest.Knobs{WrongIss: true}, reasonID},
		"an expired token":   {oidctest.Knobs{Expired: true}, reasonID},
		"a wrong token type": {oidctest.Knobs{WrongTokenType: true}, reasonToken},
	} {
		r := newOIDCRig(t, c.k)
		cb, st := r.walk(t)
		w := r.callback(cb, st)
		b := w.Body.String()
		if w.Code != http.StatusForbidden || !strings.Contains(b, "Reason: "+c.reason+"\n") || b == "forbidden\n" {
			t.Errorf("%s: %d %q", name, w.Code, b)
		}
		if strings.Contains(b, "tester") || strings.Contains(b, "user-1") || strings.Contains(b, st.Value) {
			t.Errorf("%s: the refusal says something of the login: %q", name, b)
		}
	}
	// no state: the closed word `state`, with its sentence
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, _ := r.walk(t)
	w := r.callback(cb)
	if b := w.Body.String(); w.Code != http.StatusForbidden || !strings.Contains(b, "Reason: state\n") {
		t.Errorf("no cookie: %d %q", w.Code, b)
	}
}

func TestTheDocumentsSayTheCallbackPageNamesTheReason(t *testing.T) {
	b, err := os.ReadFile("../../docs/internal/CONSOLE.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "says the same closed word with a plain sentence") || !strings.Contains(string(b), "`Reason: id_token`") {
		t.Error("CONSOLE.md does not say it")
	}
}
