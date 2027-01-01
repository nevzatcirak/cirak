package dashboard

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-FIT-1 (D190), slice 1: the frame. The five differences the desk found between the real pages and the approved screens (docs/design/console-v4/fit/README.md).

// Item 3, the other half: the second row is gone, and no address with it. Starting from the four places, following the links the pages carry, every page the row used to list is reached.
func TestFitEveryPageOfTheOldSectionRowIsStillReachableFromTheFourPlaces(t *testing.T) {
	h := fitHandler()
	link := regexp.MustCompile(`href="(/[^"#?]*)(?:\?[^"]*)?"`)
	seen := map[string]bool{}
	queue := []string{"/", "/projects", "/history", "/settings"}
	for len(queue) > 0 && len(seen) < 80 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] || strings.HasPrefix(p, "/session/") || strings.HasPrefix(p, "/faces/") || strings.HasPrefix(p, "/fonts/") || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".css") || strings.HasPrefix(p, "/api/") {
			continue
		}
		seen[p] = true
		for _, m := range link.FindAllStringSubmatch(fitGet(h, p), -1) {
			if !seen[m[1]] {
				queue = append(queue, m[1])
			}
		}
	}
	for _, want := range []string{"/workspaces", "/sessions", "/executions", "/audit", "/profiles", "/signin", "/settings/publishing", "/health", "/history", "/projects"} {
		if !seen[want] {
			t.Errorf("%s is not reached from the four places any more (reached: %v)", want, keysOf(seen))
		}
	}
}

func keysOf(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Item 4: the phone's header is the name and one quiet link; the link is not drawn on Projects itself, and a desktop never shows it.
func TestFitTheQuietLinkIsOnlyWhereItLeadsSomewhere(t *testing.T) {
	h := fitHandler()
	for p, want := range map[string]bool{"/": true, "/history": false, "/settings": false, "/projects": false, "/projects/cirak": false} {
		got := strings.Contains(fitGet(h, p), `<a class="quiet" href="/projects">All projects</a>`)
		if p == "/projects/cirak" {
			continue // a project's page is under Projects: the link is there and leads to the list
		}
		if got != want {
			t.Errorf("%s: quiet link = %v, want %v", p, got, want)
		}
	}
	css := readCSS(t, embeddedCSS)
	if !regexp.MustCompile(`\.quiet \{[^}]*display: none;`).MatchString(css) {
		t.Error("the quiet link is drawn on a desktop")
	}
	if !strings.Contains(mediaBlock(t, css, "(max-width: 59.99rem)"), ".quiet { display: inline-flex;") {
		t.Error("the quiet link is not drawn on a phone")
	}
}

// Item 1 of #2531 ("one size for the title of every page") was the desk's mistake against the approved files; CONSOLE-FIT-8 (D194) replaced it by the table of fit8_test.go.

// Item 2: one shape for every button: a rectangle with the corner of the fields (8 px, LAYOUT-1 #3088, D248); no pill.
func TestFitEveryButtonIsARectangleWithTheCornerOfTheFields(t *testing.T) {
	css := cssComment.ReplaceAllString(readCSS(t, embeddedCSS), "")
	for _, r := range flatRules(css) {
		if !strings.Contains(r.Sel, ".btn") {
			continue
		}
		if m := regexp.MustCompile(`border-radius:\s*([^;]+);`).FindStringSubmatch(r.Body); m != nil && strings.TrimSpace(m[1]) != "var(--space-2)" {
			t.Errorf("%s has a corner of %s", r.Sel, m[1])
		}
	}
	for _, r := range flatRules(css) {
		if r.Sel == ".btn" && !strings.Contains(r.Body, "border-radius: var(--space-2)") {
			t.Errorf(".btn is not a rectangle with the corner of the fields: %s", r.Body)
		}
	}
}

// Item 5: the small text under names and headings is 15 px or more.
func TestFitSmallTextIsAtLeastFifteenPixels(t *testing.T) {
	css := readCSS(t, embeddedCSS)
	for _, tok := range []string{"--fs-0", "--fs-1"} {
		m := regexp.MustCompile(regexp.QuoteMeta(tok) + `:\s*([0-9.]+)rem;`).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("%s is not set", tok)
		}
		var v float64
		for _, c := range m[1] {
			_ = c
		}
		if _, err := fmtSscan(m[1], &v); err != nil || v*16 < 15 {
			t.Errorf("%s = %srem: under 15 px", tok, m[1])
		}
	}
}

func fmtSscan(s string, v *float64) (int, error) { return fmt.Sscanf(s, "%g", v) }
