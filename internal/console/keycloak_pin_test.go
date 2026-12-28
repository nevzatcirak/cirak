package console

import (
	"net/http"
	"os"
	"regexp"
	"testing"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// KEYCLOAK-CI (task #2303): the image of this case is the one of the checklist test of internal/oidccheck (one image, one digest), pinned by digest and from the official repository. Needs no Docker.
func TestTheKeycloakImageOfTheGateCaseIsTheOneOfTheChecklistCase(t *testing.T) {
	if !regexp.MustCompile(`^quay\.io/keycloak/keycloak@sha256:[0-9a-f]{64}$`).MatchString(kcImage) {
		t.Fatalf("the image is not the official one pinned by digest: %q", kcImage)
	}
	b, err := os.ReadFile("../oidccheck/keycloak_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`const keycloakImage = "` + regexp.QuoteMeta(kcImage) + `"`).Match(b) {
		t.Fatal("the checklist test of internal/oidccheck names another image")
	}
}

// KEYCLOAK-CI (task #2303): what a person meets when Keycloak's `issuer` is not the one entered (a Keycloak behind a proxy with a wrong hostname), which docs/deploy/LOGIN_KEYCLOAK.md (Step 4) says
// is `id_token`. The first failure is the discovery document's own issuer: the start answers 503 "login unavailable" and the journal says `provider_down`; only a token whose `iss` alone is wrong
// is `id_token` (and a callback of 403 "forbidden"). No Docker: the stand-in provider has a knob for each.
func TestAnIssuerThatDiscoveryDoesNotConfirmIsProviderDownAndOnlyAWrongTokenIssuerIsIdToken(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{IssuerMismatch: true})
	w := serve(r.g, bare("GET", loginStart))
	if w.Code != http.StatusServiceUnavailable || !r.jr.has("failed", reasonDown) || r.jr.has("refused", reasonID) {
		t.Fatalf("a discovery document that names another issuer: %d %q %+v", w.Code, w.Body.String(), r.jr.snapshot())
	}
	r2 := newOIDCRig(t, oidctest.Knobs{WrongIss: true})
	cb, st := r2.walk(t)
	if w := r2.callback(cb, st); w.Code != http.StatusForbidden || !r2.jr.has("refused", reasonID) {
		t.Fatalf("a token whose iss alone is wrong: %d %+v", w.Code, r2.jr.snapshot())
	}
}
