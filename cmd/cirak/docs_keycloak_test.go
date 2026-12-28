package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// LOGIN-KEYCLOAK (task #2296): the guide names only keys and variables that exist, says what was not tried, and its sentences about the console's own words match the code.

func TestTheKeycloakGuideNamesOnlyRealKeysAndVariablesAndSaysWhatWasNotTried(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "deploy", "LOGIN_KEYCLOAK.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	paths, envs := map[string]bool{}, map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path], envs[k.Env] = true, true
	}
	for _, m := range regexp.MustCompile("`(console\\.[a-z_]+)`").FindAllStringSubmatch(doc, -1) {
		if !paths[m[1]] {
			t.Errorf("the guide names a key that does not exist: %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile("`(CIRAK_CONSOLE_[A-Z_]+)(=[^`]*)?`").FindAllStringSubmatch(doc, -1) {
		if !envs[m[1]] {
			t.Errorf("the guide names a variable that does not exist: %s", m[1])
		}
	}
	for _, w := range []string{
		"It was NOT rehearsed against a real Keycloak container",
		"Shyntr (not tried)",
		"No Shyntr was contacted",
		"(not verified)",
		"/login/oidc/callback", "/login/oidc/start", "/login/oidc/logout",
		"cirak console login code", "cirak console login reset", "cirak config check",
		"Proof Key for Code Exchange Code Challenge Method",
		"what Keycloak's discovery document says as `issuer`",
	} {
		if !strings.Contains(doc, w) {
			t.Errorf("the guide lacks %q", w)
		}
	}
	// every closed reason the journal can carry for a failed login is in the table
	for _, r := range []string{"state", "provider_error", "provider_down", "provider_address", "token_exchange", "id_token", "identity", "busy"} {
		if !strings.Contains(doc, "| `"+r+"` |") {
			t.Errorf("the table of failures lacks the reason %s", r)
		}
	}
}

func TestTheShellCodeSaysItIsAlsoTheCodeForSavingTheSettings(t *testing.T) {
	if !strings.Contains(consoleLoginUsage, "saves the provider's settings") {
		t.Error("the usage does not say what the code is for")
	}
	b, err := os.ReadFile("consolelogin.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "saving the provider's settings, turning the provider on, or linking a login") {
		t.Error("the code's own answer does not say what it is for")
	}
}
