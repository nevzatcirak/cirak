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
	// README-USER (task #2354): the guide is for its reader; the pointer to the maintainer's live check is kept in its developer notes, which the guide names
	if !strings.Contains(doc, "https://claude.ai/api/mcp/auth_callback") || !strings.Contains(doc, "../internal/OAUTH.md") || !strings.Contains(readRepoFile(t, "docs/internal/OAUTH.md"), "docs/runbooks/ADR-039-S6-live-check.md") {
		t.Error("the document lacks the redirect URI, or the pointer to the live check is not kept in docs/internal/OAUTH.md")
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

// A P2-1 of review #2233: the way back to `both` has to be possible in the state the page itself has reached. The page keeps the token file when it leaves `both`, and `cirak token rotate` really works
// from a file that is only there (it looks at the file and never reads it), so the page's second route, an empty file made on purpose, is a route that exists.
func TestTheWayBackToBothCanBeDoneAfterTheStepsOfTheDocument(t *testing.T) {
	doc := readRepoFile(t, "docs/deploy/OAUTH.md")
	two := doc[strings.Index(doc, "## 2. From `both` to `oauth`"):strings.Index(doc, "## 3. Back")]
	three := doc[strings.Index(doc, "## 3. Back"):strings.Index(doc, "## 4. Day to day")]
	if strings.Contains(two, "and the token file from the host") || strings.Contains(two, "(`rm` of the file") {
		t.Error("section 2 still has the operator delete the token file that section 3 needs")
	}
	for _, w := range []string{"Keep the token file", "do not delete"} {
		if !strings.Contains(two, w) {
			t.Errorf("section 2 does not say %q", w)
		}
	}
	for _, w := range []string{"cirak token rotate", "`token.file`", "install -m 0600 /dev/null", "cirak restart", "re-add the header connector"} {
		if !strings.Contains(strings.ToLower(three), strings.ToLower(w)) {
			t.Errorf("section 3 does not say %q", w)
		}
	}
	rb := readRepoFile(t, "docs/runbooks/ADR-039-S6-live-check.md")
	if !strings.Contains(rb, "S6.10") || !strings.Contains(rb, "OAUTH.md") {
		t.Error("the S6 runbook has no back step (S6.10) that points at the document")
	}
	// the commands do what the page says: an old file that is only a regular file (here an empty one) is enough for the rotation
	h := newRotHarness(t)
	if err := os.WriteFile(h.oldPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.rotate(); code != 0 {
		t.Fatalf("rotate from an empty regular file: exit %d: %s", code, h.all())
	}
	if f, e := h.configToken(); f == h.oldPath || e == "" {
		t.Errorf("the config was not pointed at a new token: %q %q", f, e)
	}
}

// A P3-3: the changed output of `oauth list` and `revoke` is in the notes, in the part for the release that carries it.
func TestTheReleaseNotesNameTheChangedOutputOfOAuthListAndRevoke(t *testing.T) {
	n := readRepoFile(t, "docs/RELEASE_NOTES.md")
	i := strings.Index(n, "## v0.1.0-rc.26")
	if i < 0 || i > strings.Index(n, "## v0.1.0-rc.25") {
		t.Fatal("no rc.26 part before rc.25")
	}
	part := n[i:strings.Index(n, "## v0.1.0-rc.25")]
	for _, w := range []string{"oauth list", "idle_ends", "expired", "already revoked", "script"} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.26 notes do not say %q", w)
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

// NITS-26 (WALK-UP25 P3-1 to P3-3): the rc.26 notes correct the going-back text of rc.25 (which is left as cut) in three things.
func TestTheRc26NotesCorrectTheGoingBackTextOfRc25(t *testing.T) {
	b, err := os.ReadFile("../../docs/RELEASE_NOTES.md")
	if err != nil {
		t.Fatal(err)
	}
	n := string(b)
	i, j := strings.Index(n, "## v0.1.0-rc.26"), strings.Index(n, "## v0.1.0-rc.25")
	if i < 0 || j < i {
		t.Fatal("no rc.26 part before rc.25")
	}
	rc26, rc25 := n[i:j], n[j:]
	for _, w := range []string{"Going back to rc.24: four corrections", "template <name>: unknown key", "`owner`", "an environment file or a unit drop-in", "unknown environment name CIRAK_", "`config.json`", "`draft` or `off`", "makes it live", "console.login = proxy"} {
		if !strings.Contains(rc26, w) {
			t.Errorf("the rc.26 notes do not say %q", w)
		}
	}
	// the rc.25 text is as it was cut: item 3 still starts the way it did
	if !strings.Contains(rc25, "3. **Going back.** To go back to rc.24: stop the service, install the older release, start it.") {
		t.Error("the rc.25 going-back item was changed: the rc.25 text is tagged as it is")
	}
}
