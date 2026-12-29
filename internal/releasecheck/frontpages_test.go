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
		"docs/deploy/LOGIN_KEYCLOAK.md":     {"docs/internal/LOGIN_KEYCLOAK.md", []string{"#2303", "keycloak_ci_test.go", "52295287848", "ADR-031 A4", "D144", "loginwrite.go", "oidc.go", "D165", "Not changed, for the maintainer to decide", "A restart of the console is needed"}},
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

// README-USER item 3 (task #2354): the console's guide is a page of steps for the person who sets it up; the operator's runbook it was (keys of every socket, the proxy's
// exact flags, the acceptance checklist, the rc findings) is kept whole in docs/internal/CONSOLE.md.
func TestTheConsoleGuideIsStepsAndTheRunbookIsKept(t *testing.T) {
	g := read(t, "docs/deploy/CONSOLE.md")
	for _, re := range []string{`ADR-\d`, `\bD\d{2,3}\b`, `#\d{3,}`, `[a-z_]+\.go\b`, `UNVERIFIED`, `\b[A-Z]{2,}-[A-Z0-9]+-?\d`} {
		if m := regexp.MustCompile(re).FindString(g); m != "" {
			t.Errorf("the console guide holds an inner reference %q", m)
		}
	}
	for _, w := range []string{"## 1. ", "## 2. ", "## 3. ", "`cirak console serve`", "`console.gate_secret_file`", "`console.allowed_identities`", "`dashboard.socket`", "LOGIN_KEYCLOAK.md", "../internal/CONSOLE.md", "MFA"} {
		if !strings.Contains(g, w) {
			t.Errorf("the console guide does not say %q", w)
		}
	}
	if n := strings.Count(g, "\n"); n > 160 {
		t.Errorf("the console guide has %d lines", n)
	}
	rb := read(t, "docs/internal/CONSOLE.md")
	for _, w := range []string{"## Acceptance checklist", "## Prepared change", "| `console.extensions_socket` |", "Same-uid rule"} {
		if !strings.Contains(rb, w) {
			t.Errorf("the runbook in docs/internal/CONSOLE.md lacks %q", w)
		}
	}
}

// README-USER item 3 (task #2354): the quickstart is the first steps of a person, one at a time; the reference it was (every flag, the sources, the live findings, the
// way back between releases) is kept whole in docs/internal/QUICKSTART_REFERENCE.md.
func TestTheQuickstartIsFirstStepsAndTheReferenceIsKept(t *testing.T) {
	q := read(t, "docs/QUICKSTART.md")
	for _, re := range []string{`ADR-\d`, `\bD\d{2,3}\b`, `#\d{3,}`, `[a-z_]+\.go\b`, `UNVERIFIED`, `\.md:\d+`, `\b[A-Z]{2,}-[A-Z0-9]+-?\d`, `no OAuth server`} {
		if m := regexp.MustCompile(re).FindString(q); m != "" {
			t.Errorf("the quickstart holds %q", m)
		}
	}
	for _, w := range []string{"## Windows (WSL2)", "cirak init", "cirak start", "cirak connect", "cirak token rotate", "internal/QUICKSTART_REFERENCE.md", "deploy/OAUTH.md", "--version v0.1.0-rc.", "a third party"} {
		if !strings.Contains(q, w) {
			t.Errorf("the quickstart does not say %q", w)
		}
	}
	if n := strings.Count(q, "\n"); n > 220 {
		t.Errorf("the quickstart has %d lines", n)
	}
	ref := read(t, "docs/internal/QUICKSTART_REFERENCE.md")
	for _, w := range []string{"Going back from rc.23 to an older release", "MinLongLivedTokenLength", "## 9. Troubleshooting: the live findings"} {
		if !strings.Contains(ref, w) {
			t.Errorf("the reference lacks %q", w)
		}
	}
}

// QUICKSTART-USER (task #2375): the page follows a person's first hour in order (install, the questions, start, Claude, the first conversation, a first workspace in a
// container, updates, trouble), keeps a place for the Docker way, and says the questions as `cirak init` asks them (tried in a sandbox).
func TestTheQuickstartFollowsAPersonsFirstHour(t *testing.T) {
	q := read(t, "docs/QUICKSTART.md")
	last := -1
	for _, h := range []string{"## 1. Install", "## 2. Answer the questions", "## 3. Start it", "## 4. Connect Claude", "## 5. The first conversation", "## 6. A first workspace in a container",
		"## 7. Keep it up to date", "## 8. When something is wrong"} {
		i := strings.Index(q, h)
		if i < 0 || i < last {
			t.Errorf("the quickstart does not have %q in its place", h)
		}
		last = i
	}
	for _, w := range []string{"**The Docker way comes first soon.**", "Workspace root [", "Press Enter to accept", "Show the token now so you can paste it into Claude? [y/N]", "valid for 7 days",
		"journalctl --user -u cirak.service", "cirak doctor", "[docs/runbooks/bridge-down.md](https://github.com/nevzatcirak/cirak/blob/main/docs/runbooks/bridge-down.md)", "a public HTTPS address", "--valid-for", "rootless",
		// FIX-2394-2 (task #2408, P2-2 and P3 of #2404): rc.26 cannot read the release list, so the page says --version until rc.27; a rotated token needs a restart
		"cirak upgrade --version v0.1.0-rc.", "`--channel rc` works from rc.27 on", "the old token stays valid until `cirak restart`"} {
		if !strings.Contains(q, w) {
			t.Errorf("the quickstart does not say %q", w)
		}
	}
	for _, bad := range []string{"--valid-for 168h", "§", "(`--channel rc` for the newest release candidate)", "small pages of"} {
		if strings.Contains(q, bad) {
			t.Errorf("the quickstart says %q", bad)
		}
	}
}

// FIX-2365 (task #2397, P3-1 of review #2386): the OAuth guide says what a person waits for without the inner words (the ADR, the author, the maintainer), the fact stays in the
// developer notes, and the quickstart's runbook is a web link, since a person who installed with install.sh has no repository files.
func TestTheOAuthGuideHasNoInnerWordsAndTheQuickstartLinksTheRunbook(t *testing.T) {
	o := read(t, "docs/deploy/OAUTH.md")
	for _, bad := range []string{"The ADR asks", "by its author", "the maintainer checks", "by the maintainer"} {
		if strings.Contains(o, bad) {
			t.Errorf("the OAuth guide says %q", bad)
		}
	}
	for _, w := range []string{"Wait until you have seen a week of refreshes", "has not been tried against claude.ai from start to end yet"} {
		if !strings.Contains(o, w) {
			t.Errorf("the OAuth guide does not say %q", w)
		}
	}
	if !strings.Contains(read(t, "docs/internal/OAUTH.md"), "a week of refreshes seen in `both`") {
		t.Error("the developer notes lost the week of refreshes")
	}
	q := read(t, "docs/QUICKSTART.md")
	if !strings.Contains(q, "(https://github.com/nevzatcirak/cirak/blob/main/docs/runbooks/bridge-down.md)") || strings.Contains(q, "the steps are in docs/runbooks/bridge-down.md") {
		t.Error("the quickstart does not link the runbook on the web")
	}
}
