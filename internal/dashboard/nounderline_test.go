package dashboard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// sheetRule is one rule of a style sheet: the @media and @supports blocks it stands in (outermost first), its selector and its declarations.
type sheetRule struct {
	media    []string
	selector string
	decls    string
}

// sheetRules reads a style sheet's rules, @media blocks nested or not; comments are dropped, other at-rules (@font-face, @keyframes) are kept as rules.
func sheetRules(css string) []sheetRule {
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	var out []sheetRule
	var media []string
	var walk func(s string)
	walk = func(s string) {
		for {
			open := strings.IndexByte(s, '{')
			if open < 0 {
				return
			}
			head := strings.TrimSpace(s[:open])
			depth, end := 0, -1
			for j := open; j < len(s) && end < 0; j++ {
				switch s[j] {
				case '{':
					depth++
				case '}':
					depth--
					if depth == 0 {
						end = j
					}
				}
			}
			if end < 0 {
				return
			}
			body := s[open+1 : end]
			if strings.HasPrefix(head, "@media") || strings.HasPrefix(head, "@supports") {
				media = append(media, strings.TrimSpace(head))
				walk(body)
				media = media[:len(media)-1]
			} else {
				out = append(out, sheetRule{media: append([]string(nil), media...), selector: head, decls: body})
			}
			s = s[end+1:]
		}
	}
	walk(css)
	return out
}

func allStyleSheets(t *testing.T) map[string]string {
	t.Helper()
	names, err := filepath.Glob("assets/*.css")
	if err != nil || len(names) < 3 {
		t.Fatalf("style sheets %v %v", names, err)
	}
	out := map[string]string{}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(n)] = string(b)
	}
	return out
}

// NO-UNDERLINE (#3130, D254, point 7 of console-v5): on a phone :hover stays after a touch, so no hover rule stands outside @media (hover: hover); and no row, name, button or menu is
// underlined, pressed or not: only a link inside a running sentence (.label a, .soon a) may be.
func TestNoHoverRuleOutsideAMouseAndNoUnderlineButOnALinkInASentence(t *testing.T) {
	sentence := map[string]bool{".label a": true, ".soon a": true}
	underline := regexp.MustCompile(`text-decoration(-line)?\s*:[^;]*\bunderline\b`)
	n := 0
	for name, css := range allStyleSheets(t) {
		for _, r := range sheetRules(css) {
			n++
			mouse := false
			for _, m := range r.media {
				if strings.Contains(strings.ReplaceAll(m, " ", ""), "(hover:hover)") {
					mouse = true
				}
			}
			if strings.Contains(r.selector, ":hover") && !mouse {
				t.Errorf("%s: a hover rule outside @media (hover: hover): %s", name, r.selector)
			}
			if underline.MatchString(r.decls) {
				for _, s := range strings.Split(r.selector, ",") {
					if !sentence[strings.TrimSpace(s)] {
						t.Errorf("%s: %q is underlined, and it is no link in a sentence", name, strings.TrimSpace(s))
					}
				}
			}
		}
	}
	if n < 300 {
		t.Fatalf("the style sheets were not read: %d rules", n)
	}
	// the walk itself: a hover rule outside, a nested one inside, and an underline on a row are found
	bad := sheetRules("a:hover{x:1}@media (min-width: 60rem){@media (hover: hover){.b:hover{x:1}}}.srow{text-decoration: underline}")
	if len(bad) != 3 || len(bad[0].media) != 0 || len(bad[1].media) != 2 || !underline.MatchString(bad[2].decls) {
		t.Errorf("the walk: %+v", bad)
	}
}

// a pressed row gets the tint behind it; the focus ring stays as it is; removing a project is red text, not an underlined link
func TestAPressedRowIsTintedTheRingStaysAndRemovingIsRedText(t *testing.T) {
	css := mustAsset(t, "assets/dashboard.css")
	for _, want := range []string{"a:active { background: var(--tint-neutral); }", "summary:active { background: var(--tint-neutral); }",
		":focus-visible { outline: 2px solid var(--primary); outline-offset: 2px; }", ".lnk--danger { color: var(--error); }"} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css lacks %q", want)
		}
	}
	_, b := getProjects(t, removeModel(), "/projects/cirak")
	if !strings.Contains(b, `<a class="lnk lnk--danger" id="pr-link"`) {
		t.Error("removing a project is not red text")
	}
}
