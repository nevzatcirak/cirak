package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// LOGO-HOME (task #3014): the word "cirak" at the top of every page of the shell is the link to Home: `<a class="brand" href="/">`, named for a screen reader in the page's language, carrying
// aria-current="page" on Home itself. The sign-in pages (the gate's, `lp-word`) stay plain text: nobody is signed in there. One test walks the pages and finds exactly one such link on each.

var brandLink = regexp.MustCompile(`<a class="brand" href="/"([^>]*)>cirak</a>`)

func brandLinks(body string) [][]string { return brandLink.FindAllStringSubmatch(body, -1) }

func TestEveryPageWithTheShellHasExactlyOneBrandLinkToHome(t *testing.T) {
	pages := []string{"/", "/projects", "/history", "/settings", "/settings/keys", "/settings/publishing", "/account", "/health", "/signin", "/archived", "/machines", "/workspaces", "/profiles", "/workers/add",
		"/catalog", "/executions", "/sessions", "/audit", "/no/such/page", "/session/opencode/ses_unknown"}
	want := map[string]string{"en": "Cirak, home", "tr": "Cirak, ana sayfa"}
	walked := 0
	for _, lang := range []string{"en", "tr"} {
		for _, p := range pages {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Header.Set(langHeader, lang)
			req.Header.Set(operatorHeader, "ada")
			w := httptest.NewRecorder()
			quietHandler().ServeHTTP(w, req)
			body := w.Body.String()
			if !strings.Contains(body, `<header class="topbar">`) {
				continue // not a page of the shell (a refusal in words, a redirect, an asset)
			}
			walked++
			if strings.Contains(body, `<span class="brand">`) {
				t.Errorf("%s (%s): the brand is still a bare word", p, lang)
			}
			links := brandLinks(body)
			if len(links) != 1 {
				t.Errorf("%s (%s): %d brand links, want exactly one", p, lang, len(links))
				continue
			}
			attrs := links[0][1]
			if !strings.Contains(attrs, `aria-label="`+want[lang]+`"`) {
				t.Errorf("%s (%s): the brand's name is not %q: %s", p, lang, want[lang], attrs)
			}
			if got, home := strings.Contains(attrs, `aria-current="page"`), p == "/"; got != home {
				t.Errorf("%s (%s): aria-current=%v, want %v (only Home itself carries it)", p, lang, got, home)
			}
		}
	}
	if walked < 20 {
		t.Errorf("only %d page renders were walked: the list of pages no longer reaches the shell", walked)
	}
}

// One header for every page: no template carries a top bar or a brand of its own, so a new page cannot be left without the link or have two.
func TestTheBrandAndTheTopBarAreDefinedOnceInTheSources(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no sources")
	}
	topbars, brands := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		topbars += strings.Count(string(b), `<header class="topbar">`)
		brands += strings.Count(string(b), `class="brand"`)
	}
	if topbars != 1 || brands != 1 {
		t.Errorf("%d top bars and %d brands in the sources, want one of each (siteHeader)", topbars, brands)
	}
}

// The target is 44 px high and the link looks as the word did; the sign-in pages of the gate keep a bare word.
func TestTheBrandLinkHasA44PixelTargetAndLooksAsTheWordDid(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{"a.brand, a.brand:hover, a.brand:focus-visible { color: inherit; text-decoration: none; }", "a.brand { padding-block: var(--space-3); }", "body:has(.home) .brand { display: inline; }", "  .brand { display: inline; margin-inline-end: 28px;"} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css lacks %q", want)
		}
	}
	if !strings.Contains(css, ":focus-visible { outline: 2px solid var(--primary); outline-offset: 2px; }") {
		t.Error("the console's focus ring is not the rule the brand link inherits")
	}
	src, err := os.ReadFile("../console/loginpage.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `<span class="lp-word">cirak</span>`) || strings.Contains(string(src), `class="brand"`) {
		t.Error("the sign-in page's word is not the plain text it was")
	}
}
