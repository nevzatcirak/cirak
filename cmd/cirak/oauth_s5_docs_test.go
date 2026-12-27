package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-039 S5 (task #2225): the operator's document and the live-check runbook say what the code says. A command the page tells you to run exists, and a line the page says to expect is a line the code writes.
func TestTheOAuthDocumentTellsToRunOnlyCommandsThatExistAndExpectsOnlyLinesTheCodeWrites(t *testing.T) {
	doc := readRepoFile(t, "docs/deploy/OAUTH.md")
	for _, sub := range regexp.MustCompile("cirak oauth (client|list|revoke|unlock|pair)").FindAllStringSubmatch(doc, -1) {
		if !strings.Contains(oauthUsage, sub[1]) {
			t.Errorf("the document runs `cirak oauth %s`, which the usage does not list", sub[1])
		}
	}
	for _, cmd := range []string{"cirak config check", "cirak doctor", "cirak restart", "cirak token rotate", "cirak oauth client", "cirak oauth pair", "cirak oauth list", "cirak oauth revoke", "cirak oauth unlock"} {
		if !strings.Contains(doc, cmd) {
			t.Errorf("the change-over lacks the command %q", cmd)
		}
	}
	code := readRepoFile(t, "cmd/cirak/oauthcheck.go") + readRepoFile(t, "cmd/cirak/doctor.go") + readRepoFile(t, "cmd/cirak/configcheck.go")
	for _, line := range []string{"auth.mode=both: /mcp takes the static token or an OAuth access token", "auth.mode=oauth: /mcp takes OAuth access tokens only; the static token is refused",
		"token: not used", "oauth store: no store file yet", "no live grant: nothing can reach /mcp", "token deadline: not used (auth.mode=oauth has no static token)"} {
		if !strings.Contains(doc, line) && !strings.Contains(doc, strings.SplitN(line, " (", 2)[0]) {
			t.Errorf("the document does not show the line %q", line)
		}
		if !strings.Contains(code, strings.SplitN(line, " (", 2)[0]) {
			t.Errorf("the code does not write the line %q the document expects", line)
		}
	}
	if !strings.Contains(code, "OAuth grants are not affected") || !strings.Contains(doc, "stops only the static token") {
		t.Error("the both-mode rotation sentence is not in both the code and the document")
	}
	if !strings.Contains(doc, "https://claude.ai/api/mcp/auth_callback") || !strings.Contains(doc, "docs/runbooks/ADR-039-S6-live-check.md") {
		t.Error("the document lacks the redirect URI or the pointer to the live check")
	}
	for _, step := range []string{"## 1. From `bearer` to `both`", "## 2. From `both` to `oauth`", "## 3. Back: `oauth` to `both` to `bearer`"} {
		if !strings.Contains(doc, step) {
			t.Errorf("the migration lacks %q", step)
		}
	}
}

func TestTheS6RunbookIsWrittenNotRunAndKeepsSecretsOutOfTheEvidence(t *testing.T) {
	rb := readRepoFile(t, "docs/runbooks/ADR-039-S6-live-check.md")
	for _, want := range []string{"Nothing on this page has been run by its author", "NOT_EXERCISED", "Never record a secret", "verdict lines only", "S6.2", "S6.3", "S6.4", "S6.5", "S6.6", "S6.7", "S6.9",
		"path-inserted", "invalid_grant", "UNVERIFIED"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	for _, bad := range []string{"cat_", "crt_", "ccs_", "cac_"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook shows something shaped like a secret (%s)", bad)
		}
	}
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
