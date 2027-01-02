package dashboard

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// #1110 (maintainer, 2026-12-11): the session page's sections sat edge to edge. Each section is its own card with the page rhythm between
// them (var(--space-3), the gap of the Overview and Sessions cards): the terminal commands leave the Details card, the identity section and
// the Timeline/Changes grid are separated, and the terminal list is spaced with tokens only.

func spacingDetail(t *testing.T) string {
	t.Helper()
	link := func(roots []string, root string) (string, bool) {
		if root == s2Session().Root {
			return "https://code.example.test/?folder=" + root, true
		}
		return "", false
	}
	code, body, _ := v2Get(t, NewHandlerOptions(s2Source(nil, nil), nil, Options{Now: func() time.Time { return v2Now }, CodeLink: link}),
		"/session/opencode/ses_demo0001/details")
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	return body
}

func TestDetailTerminalCommandsAreTheirOwnCard(t *testing.T) {
	body := spacingDetail(t)
	term := strings.Index(body, `<section class="card terminal" aria-labelledby="h-term">`)
	if term < 0 {
		t.Fatalf("the terminal commands are not a card of their own:\n%s", body)
	}
	details := strings.Index(body, `<details class="details">`)
	closeDetailsCard := strings.Index(body[details:], "</div>")
	if details < 0 || closeDetailsCard < 0 || details+closeDetailsCard > term {
		t.Fatal("the terminal card is still inside the Details card")
	}
	// still inside the identity section (its grid gap applies), before the Timeline/Changes grid
	if grid := strings.Index(body, `<div class="session-grid">`); grid < 0 || term > grid || strings.LastIndex(body[:term], `<section class="session cards"`) < 0 {
		t.Fatal("the terminal card is not in the identity section")
	}
	if strings.Count(body, `id="h-term"`) != 1 {
		t.Fatal("the terminal heading is not unique")
	}
}

func TestDetailSectionsHaveThePageRhythm(t *testing.T) {
	css := mustAsset(t, "assets/dashboard.css")
	for _, rule := range []string{
		".session + .jump, .session-grid { margin-block-start: var(--space-3); }",
		".term { list-style: none; margin: 0; padding: 0; display: grid; gap: var(--space-2); }",
	} {
		if !strings.Contains(css, rule) {
			t.Errorf("dashboard.css lacks %q", rule)
		}
	}
	// the new spacing uses tokens only: no pixel or rem literal in the #1110 block
	start := strings.Index(css, "/* #1110")
	if start < 0 {
		t.Fatal("no #1110 block in dashboard.css")
	}
	end := strings.Index(css, "/* end #1110 */")
	if end < start {
		t.Fatal("the #1110 block has no end marker")
	}
	block := css[start:end]
	if m := regexp.MustCompile(`\d+(px|rem|em)\b`).FindString(block); m != "" {
		t.Errorf("a literal length %q in the #1110 block:\n%s", m, block)
	}
}

func mustAsset(t *testing.T, name string) string {
	t.Helper()
	b, err := assets.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
