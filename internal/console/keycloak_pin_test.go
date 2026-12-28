package console

import (
	"os"
	"regexp"
	"testing"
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
