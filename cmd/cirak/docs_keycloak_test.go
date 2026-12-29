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
		"It was rehearsed once against a real Keycloak container, but not through Keycloak's own screens",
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

// KC-GUIDE-FIX (task #2313): what the CI rehearsal of task #2303 and the review of #2304 showed is in the guide, and each claim about the console's code is still true of the code.
func TestTheKeycloakGuideSaysWhatTheRehearsalShowed(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "deploy", "LOGIN_KEYCLOAK.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, w := range []string{
		// #2303 item 1: the logout ends the console's session only
		"It ends **the console's** session", "It does not end your session at Keycloak", "without showing Keycloak's login form", "sign out at Keycloak too", "This is decided: the console does not call", "if Keycloak still has your session it asks for nothing", // README-USER (task #2354): the decision's label (D165) and the rehearsal's run are in docs/internal/LOGIN_KEYCLOAK.md
		// #2303 item 2: the private-address route does not make the provider draft
		"On the private-address route", "is NOT draft", "the provider is still on and signs in at once", "every new sign-in fails with `token_exchange`", "After you change the secret at Keycloak, this is what every new sign-in says",
		// #2303 items 3 to 5
		"503 at the start, 502 at the return", "is not the one you entered**", "`provider_down` in the journal, not `id_token`", "a discovery document whose `issuer` is not the one you entered is refused before any login", "not `id_token`",
		"For a wrong redirect address Keycloak shows its own page", "with no Keycloak page to look at", "**not verified**, the rehearsal read the container's log only", "while Keycloak's discovery document names the right one",
		// #2304 P3-1 to P3-4
		"The six labels quoted", "whenever the provider lists it, even beside `client_secret_basic`", "All five are needed for this guide's route", "needs only `console.login`, `console.hosts` and `console.login_state_file`", "can be left out",
	} {
		if !strings.Contains(doc, w) {
			t.Errorf("the guide does not say %q", w)
		}
	}
	for _, w := range []string{"four labels", "It was NOT rehearsed", "(`id_token`):**"} {
		if strings.Contains(doc, w) {
			t.Errorf("the guide still says %q", w)
		}
	}
}

func TestWhatTheKeycloakGuideSaysOfTheConsolesCodeIsStillTrueOfIt(t *testing.T) {
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	oidc := read("internal/console/oidc.go")
	// the logout ends the console's session and clears its cookie, and calls no end-session address
	i := strings.Index(oidc, "case loginLogout:")
	j := strings.Index(oidc[i:], "case loginStepUp:")
	if i < 0 || j < 0 || !strings.Contains(oidc[i:i+j], "l.end(r)") || !strings.Contains(oidc[i:i+j], "clearCookie(w, sessionCookie)") || strings.Contains(strings.ToLower(oidc), "end_session") || strings.Contains(strings.ToLower(oidc), "endsession") {
		t.Error("the logout is no longer 'only the console's session' (the guide says it does not call Keycloak's end-session address)")
	}
	// the secret goes in the form whenever the provider lists client_secret_post, and by Basic otherwise
	k := strings.Index(oidc, "func (l *oidcLogin) exchange(")
	if k < 0 || !strings.Contains(oidc[k:k+900], `if m == "client_secret_post" {`) || !strings.Contains(oidc[k:k+1500], "if !post {") {
		t.Error("the choice of the client's secret transport is no longer 'post whenever listed, else Basic'")
	}
	// the start route answers 503 "login unavailable" and the callback 502, for provider_down and provider_address
	if strings.Count(oidc, `http.Error(w, "login unavailable\n", http.StatusServiceUnavailable)`) < 1 || !strings.Contains(oidc, "if reason == reasonDown || reason == reasonAddress {") {
		t.Error("the words of the start route or the callback for a provider that cannot be called changed")
	}
	if !strings.Contains(read("internal/console/gate.go"), `http.StatusBadGateway:            "login unavailable\n"`) {
		t.Error("the callback's 502 no longer says 'login unavailable'")
	}
	// a secret id is in the digest only for a provider made on the Sign-in page
	cfg := read("internal/config/consolelogin.go")
	if !strings.Contains(cfg, `if p.SecretID != "" {`) || !strings.Contains(cfg, `parts = append(parts, "secret-id", p.SecretID)`) {
		t.Error("the digest no longer adds the secret id only for a provider made on the page")
	}
	// the shell commands do not use the login socket
	if strings.Contains(read("cmd/cirak/consolelogin.go"), "LoginSocket") {
		t.Error("`cirak console login` uses the login socket now: the guide says a person who skips the buttons can leave it out")
	}
}

// KC-GUIDE-2 (task #2326, P2-1 of #2311): after #2307 the page that answers the return from the provider says a fixed sentence and `Reason: <word>`. The guide's table says what the page says: the
// start of each sentence is quoted, and it is a sentence the console really has; "forbidden" is no longer given as the page's words.
func TestTheKeycloakGuideTableQuotesTheSentencesTheCallbackPageSays(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "deploy", "LOGIN_KEYCLOAK.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	src, err := os.ReadFile(filepath.Join("..", "..", "internal", "console", "oidc.go"))
	if err != nil {
		t.Fatal(err)
	}
	for reason, start := range map[string]string{
		"state":            "This sign-in cannot be completed",
		"provider_error":   "The provider refused the sign-in",
		"provider_down":    "The console could not reach the provider or read its settings",
		"provider_address": "The console does not call the provider's address",
		"token_exchange":   "The provider did not give the console a token for this sign-in",
		"id_token":         "The provider's answer did not pass the console's checks",
		"identity":         "This sign-in is not one of the identities that may sign in here",
		"provider_off":     "The sign-in with the provider is off",
	} {
		if !strings.Contains(string(src), `"`+start) {
			t.Errorf("%s: the console has no sentence that starts %q", reason, start)
		}
		var row string
		for _, l := range strings.Split(doc, "\n") {
			if strings.HasPrefix(l, "| ") && strings.Contains(l, "| `"+reason+"` |") {
				row = l
			}
		}
		if row == "" || !strings.Contains(row, start) || !strings.Contains(row, "`Reason: "+reason+"`") {
			t.Errorf("%s: the table row does not quote %q and `Reason: %s`: %q", reason, start, reason, row)
		}
	}
	for _, old := range []string{`the page says only "forbidden"`, `see only "forbidden"`, `shows "forbidden" or "login unavailable" and nothing more`, "| \"forbidden\" |"} {
		if strings.Contains(doc, old) {
			t.Errorf("the guide still describes the page as it was before #2307: %q", old)
		}
	}
	// the start of a sign-in still answers 503 "login unavailable" and the guide says so
	if !strings.Contains(doc, `"login unavailable" (503`) || !strings.Contains(string(src), `"login unavailable\n", http.StatusServiceUnavailable`) {
		t.Error("the guide does not keep the 503 of the start route")
	}
}
