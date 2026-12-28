package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// README-USER item 4 (task #2354, D177): the new front pages are short, for a person and not for the project's own process: a way into the documents (guides for users
// first), how to contribute, and an issue form for a bug and one for an idea. No ADR, D- or task number, no mail address, no private host.
func TestTheFrontPagesExistAndSpeakToAPerson(t *testing.T) {
	pages := map[string][]string{
		"CONTRIBUTING.md":                   {"open an issue first", "go test ./...", "gofmt", "SECURITY.md", "never a token"},
		"docs/README.md":                    {"QUICKSTART.md", "deploy/CONSOLE.md", "deploy/LOGIN_KEYCLOAK.md", "deploy/PUBLISHING_RUNBOOK.md", "deploy/OAUTH.md", "RELEASE_NOTES.md", "For developers"},
		".github/ISSUE_TEMPLATE/bug.yml":    {"name: Bug", "cirak version", "cirak doctor", "token"},
		".github/ISSUE_TEMPLATE/idea.yml":   {"name: Idea", "What do you want to do"},
		".github/ISSUE_TEMPLATE/config.yml": {"security/advisories/new"},
	}
	for f, wants := range pages {
		doc := read(t, f)
		for _, w := range wants {
			if !strings.Contains(doc, w) {
				t.Errorf("%s does not say %q", f, w)
			}
		}
		for _, re := range []string{`ADR-\d`, `\bD\d{2,3}\b`, `#\d{3,}`, `\.go:\d+`, `UNVERIFIED`, `[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[a-z]{2,}`, `harness-bridge`} {
			if m := regexp.MustCompile(re).FindString(doc); m != "" {
				t.Errorf("%s holds %q", f, m)
			}
		}
		if n := strings.Count(doc, "\n"); n > 80 {
			t.Errorf("%s has %d lines: a front page is short", f, n)
		}
	}
	// guides for users come before the developers' line in the way in
	idx := read(t, "docs/README.md")
	if strings.Index(idx, "QUICKSTART.md") > strings.Index(idx, "For developers") {
		t.Error("docs/README.md puts the developers before the users")
	}
}

// README-USER item 3 (task #2354): a guide a user meets first holds no ADR, D- or task number and no `file:line`; what a developer needs of it is kept in a document of
// its own under docs/internal/, not deleted.
func TestTheUserGuidesKeepTheirDeveloperNotesUnderInternal(t *testing.T) {
	guides := map[string]struct {
		internal string
		keeps    []string
	}{
		"docs/deploy/PUBLISHING_RUNBOOK.md": {"docs/internal/PUBLISHING.md", []string{"ADR-022-A3", "D150", "D158", "publish_protected", "CHECK-25"}},
		"docs/deploy/OAUTH.md":              {"docs/internal/OAUTH.md", []string{"ADR-039", "ADR-019", "ADR-039-S6-live-check.md", "DQ-A1-1", "S6"}},
		"docs/deploy/LOGIN_KEYCLOAK.md":     {"docs/internal/LOGIN_KEYCLOAK.md", []string{"#2303", "keycloak_ci_test.go", "52295287848", "ADR-031 A4", "D144", "loginwrite.go", "oidc.go", "KC-DQ-1", "Not changed, for the maintainer to decide", "A restart of the console is needed"}},
	}
	for f, g := range guides {
		doc := read(t, f)
		for _, re := range []string{`ADR-\d`, `\bD\d{2,3}\b`, `#\d{3,}`, `[a-z_]+\.go\b`, `UNVERIFIED`, `CHECK-\d`, `KC-DQ`} {
			if m := regexp.MustCompile(re).FindString(doc); m != "" {
				t.Errorf("%s holds an inner reference %q", f, m)
			}
		}
		if !strings.Contains(doc, strings.TrimPrefix(g.internal, "docs/")) {
			t.Errorf("%s does not point a developer at %s", f, g.internal)
		}
		in := read(t, g.internal)
		for _, k := range g.keeps {
			if !strings.Contains(in, k) {
				t.Errorf("%s does not keep %q", g.internal, k)
			}
		}
	}
}
