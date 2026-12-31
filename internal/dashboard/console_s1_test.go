package dashboard

import (
	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-S1 (task #2359, D172, D174, D178): the new shell. Four places, a section row for the old pages, a typeface served by the console itself with
// font-src 'self' as the only change of the CSP, the green palette in both themes.

// one place of the bar (PHONE-BAR, D236): its icon (hidden from a screen reader, with the number on Home's), its name, and for Home the number in words
const navItemRe = `<li><a href="([^"]*)"( aria-current="page")?><span class="nav-ico" aria-hidden="true">.*?</span><span class="nav-name">([^<]*)</span>(?:<span class="visually-hidden">[^<]*</span>)?</a></li>`

var navRe = regexp.MustCompile(`(?s)<nav aria-label="[^"]*"><ul>\n((?:` + navItemRe + `\n)+)</ul></nav>`)

// oldNav writes the places of the bar the way the header drew them before its icons (`<li><a href="/x" aria-current="page">Label</a></li>`), so a test that asks for a place and its label does not read the icons (PHONE-BAR, D236).
func oldNav(body string) string {
	return regexp.MustCompile(`(?s)<li><a href="([^"]*)"( aria-current="page")?><span class="nav-ico" aria-hidden="true">.*?</span><span class="nav-name">([^<]*)</span>(?:<span class="visually-hidden">[^<]*</span>)?</a></li>`).ReplaceAllString(body, `<li><a href="$1"$2>$3</a></li>`)
}

// noHeader is the page without its header: the bar's icons are svg, and a test of the page's own drawings must not see them.
func noHeader(body string) string {
	if i, j := strings.Index(body, `<header class="topbar">`), strings.Index(body, `</header>`); i >= 0 && j > i {
		return body[:i] + body[j+len(`</header>`):]
	}
	return body
}

func placesOf(t *testing.T, body string) []string {
	t.Helper()
	m := navRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no main menu in:\n%.600s", body)
	}
	var out []string
	for _, l := range regexp.MustCompile(`(?s)`+navItemRe).FindAllStringSubmatch(m[1], -1) {
		cur := ""
		if l[2] != "" {
			cur = "*"
		}
		out = append(out, l[3]+"="+l[1]+cur)
	}
	return out
}

func TestS1TheMenuIsFourPlacesAndTheCurrentOneIsMarked(t *testing.T) {
	h := v2Handler(&fakeSource{rows: v2Rows()})
	for _, c := range []struct {
		target string
		want   string
	}{
		{"/", "Home=/*,Projects=/catalog,History=/history,Settings=/settings"},
		{"/sessions", "Home=/,Projects=/catalog,History=/history*,Settings=/settings"},
		{"/audit", "Home=/,Projects=/catalog,History=/history*,Settings=/settings"},
		{"/executions", "Home=/,Projects=/catalog,History=/history*,Settings=/settings"},
		{"/catalog", "Home=/,Projects=/catalog*,History=/history,Settings=/settings"},
		{"/health", "Home=/,Projects=/catalog,History=/history,Settings=/settings*"},
	} {
		code, body, _ := v2Get(t, h, c.target)
		if code != 200 {
			t.Fatalf("%s: %d", c.target, code)
		}
		if got := strings.Join(placesOf(t, body), ","); got != c.want {
			t.Errorf("%s: menu = %s, want %s", c.target, got, c.want)
		}
		if strings.Contains(body, `<a href="/">Overview</a>`) || strings.Contains(body, `<a href="/audit">Audit</a></li>\n<li><a href="/health"`) {
			t.Errorf("%s: the old menu is still there", c.target)
		}
		if !strings.Contains(body, `<span class="brand">cirak</span>`) {
			t.Errorf("%s: the wordmark is not `cirak`", c.target)
		}
	}
}

// CONSOLE-FIT-1 item 3: the second row under the header is in no approved screen and is gone; the pages it led to are reached from the pages themselves (live_fit_test.go walks them).
func TestS1ThereIsNoSecondRowUnderTheHeader(t *testing.T) {
	h := v2Handler(&fakeSource{rows: v2Rows()})
	for _, target := range []string{"/sessions", "/audit", "/executions", "/catalog", "/", "/health"} {
		_, body, _ := v2Get(t, h, target)
		if strings.Contains(body, `aria-label="This place"`) || strings.Contains(body, `class="wrap subnav"`) {
			t.Errorf("%s: the second row is back", target)
		}
	}
}

func TestS1EveryOldRouteStillAnswers(t *testing.T) {
	h := v2Handler(&fakeSource{rows: v2Rows()})
	for _, target := range []string{"/", "/sessions", "/executions", "/catalog", "/audit", "/health", "/api/state", "/dashboard.css", "/theme.js"} {
		if code, _, _ := v2Get(t, h, target); code != 200 {
			t.Errorf("%s: %d", target, code)
		}
	}
}

func TestS1TheTypefaceIsServedByTheConsoleAndTheCSPGainsOnlyFontSrc(t *testing.T) {
	const want = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	if contentSecurityPolicy != want {
		t.Fatalf("CSP = %q", contentSecurityPolicy)
	}
	// the old policy with font-src 'self' taken out is the old policy, directive for directive
	old := strings.Replace(contentSecurityPolicy, " font-src 'self';", "", 1)
	if old != "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'" {
		t.Errorf("something else changed: %q", old)
	}
	h := v2Handler(&fakeSource{rows: v2Rows()})
	for _, f := range []string{"/fonts/schibsted-grotesk-latin.woff2", "/fonts/schibsted-grotesk-latin-ext.woff2"} {
		code, body, hdr := v2Get(t, h, f)
		if code != 200 || hdr.Get("Content-Type") != "font/woff2" || !strings.HasPrefix(body, "wOF2") {
			t.Errorf("%s: %d %q %.4q", f, code, hdr.Get("Content-Type"), body)
		}
		if hdr.Get("Content-Security-Policy") != contentSecurityPolicy || hdr.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: security headers", f)
		}
		if len(body) > 64<<10 {
			t.Errorf("%s: %d bytes", f, len(body))
		}
	}
	code, lic, hdr := v2Get(t, h, "/fonts/OFL.txt")
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") || !strings.Contains(lic, "SIL OPEN FONT LICENSE Version 1.1") || !strings.Contains(lic, "Schibsted-Grotesk Project Authors") {
		t.Errorf("licence: %d %q", code, hdr.Get("Content-Type"))
	}
	// a font is never POSTed
	if code, _, _ := v2Post(t, h, "/fonts/OFL.txt"); code != 405 {
		t.Errorf("POST font: %d", code)
	}
}

func TestS1TheStylesheetNamesOnlyFontsOfThisOriginAndNoBlue(t *testing.T) {
	h := v2Handler(&fakeSource{rows: v2Rows()})
	_, css, _ := v2Get(t, h, "/dashboard.css")
	for _, w := range []string{"@font-face", `font-family: "Schibsted Grotesk"`, "/fonts/schibsted-grotesk-latin.woff2", "/fonts/schibsted-grotesk-latin-ext.woff2", "unicode-range", "font-display: swap",
		"--primary: #0B5A5E", "--primary: #7CCFCB", "--attention: #F2B824"} {
		if !strings.Contains(css, w) {
			t.Errorf("css lacks %q", w)
		}
	}
	for _, u := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1) {
		if v := strings.Trim(u[1], `"'`); !strings.HasPrefix(v, "/fonts/") && !strings.HasPrefix(v, "#") { // a font of this origin, or a fragment of the page's own SVG
			t.Errorf("css url(%s) is not a font of this origin", u[1])
		}
	}
	for _, blue := range []string{"#82b1ff", "#2962ff", "#64b5f6", "#01579b", "#6a9cf5", "#1a4fd6"} {
		if strings.Contains(strings.ToLower(css), blue) {
			t.Errorf("css still has the blue %s", blue)
		}
	}
	if strings.Contains(css, "googleapis") || strings.Contains(css, "gstatic") || strings.Contains(css, "http://") || strings.Contains(css, "https://") {
		t.Error("css names another origin")
	}
}

func v2Post(t *testing.T, h http.Handler, target string) (int, string, http.Header) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, nil))
	return rec.Code, rec.Body.String(), rec.Header()
}

// With every source there (the console of a real Bridge) the places land on the first page that exists, and the section row lists the old pages of the place.
func TestS1PlacesAndSectionsWithEverySource(t *testing.T) {
	str := func(items []navItem) string {
		var out []string
		for _, i := range items {
			c := ""
			if i.Current {
				c = "*"
			}
			out = append(out, i.Label+"="+i.Href+c)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct{ active, places, section string }{ // section: the row under the header is gone (CONSOLE-FIT-1); the field stays empty
		{"overview", "Home=/*,Projects=/projects,History=/history,Settings=/settings", ""},
		{"projects", "Home=/,Projects=/projects*,History=/history,Settings=/settings", "Projects=/projects*,Workspaces=/workspaces"},
		{"workspaces", "Home=/,Projects=/projects*,History=/history,Settings=/settings", "Projects=/projects,Workspaces=/workspaces*"},
		{"sessions", "Home=/,Projects=/projects,History=/history*,Settings=/settings", "Day by day=/history,Sessions=/sessions*,Executions=/executions,Audit=/audit"},
		{"profiles", "Home=/,Projects=/projects,History=/history,Settings=/settings*", "Settings=/settings,Accounts for agents=/profiles*,Sign-in=/signin,Publishing=/settings/publishing,Health=/health"},
		{"signin", "Home=/,Projects=/projects,History=/history,Settings=/settings*", "Settings=/settings,Accounts for agents=/profiles,Sign-in=/signin*,Publishing=/settings/publishing,Health=/health"},
		{"health", "Home=/,Projects=/projects,History=/history,Settings=/settings*", "Settings=/settings,Accounts for agents=/profiles,Sign-in=/signin,Publishing=/settings/publishing,Health=/health*"},
		{"", "Home=/,Projects=/projects,History=/history,Settings=/settings", ""}, // the extension and worker pages: no current place
	} {
		if got := str(navPlaces(i18n.EN, c.active, true, true, true, true)); got != c.places {
			t.Errorf("%q: places = %s, want %s", c.active, got, c.places)
		}
	}
	// no workspaces, no projects: Projects lands on the catalog; Settings is always its own page
	if got := str(navPlaces(i18n.EN, "overview", false, false, false, false)); got != "Home=/*,Projects=/catalog,History=/history,Settings=/settings" {
		t.Errorf("bare console: %s", got)
	}
}

// The phone (under 60rem): the four places are the bar at the bottom of the screen, fixed, with room left under the page; on the desktop they are the row of the header.
func TestS1OnAPhoneThePlacesAreTheBottomBarAndTheDesktopHasThemInTheHeader(t *testing.T) {
	css := cssComment.ReplaceAllString(readCSS(t, embeddedCSS), "")
	const phone = "@media (max-width: 59.99rem) >> "
	body := func(sel string) string {
		for _, r := range flatRules(css) {
			if r.Sel == sel {
				return r.Body
			}
		}
		return ""
	}
	if b := body(phone + ".bar > nav"); !strings.Contains(b, "position: fixed") || !strings.Contains(b, "inset: auto max(var(--bar-gap), env(safe-area-inset-right)) calc(20px + env(safe-area-inset-bottom))") {
		t.Errorf("the phone's nav is not fixed at the bottom: %q", b)
	}
	if b := body(phone + "body"); !strings.Contains(b, "padding-bottom") {
		t.Errorf("the phone's page has no room under the bar: %q", b)
	}
	if b := body(".bar > nav"); strings.Contains(b, "fixed") {
		t.Errorf("the desktop's nav is fixed: %q", b)
	}
	for _, sel := range []string{".bar > nav a[aria-current=\"page\"]"} {
		if b := body(phone + sel); !strings.Contains(b, "background: var(--primary)") || !strings.Contains(b, "color: var(--on-primary)") {
			t.Errorf("%s is not in the action colour: %q", sel, b)
		}
	}
}

// FIX-2377 (review #2382 P2-1, WCAG 2.2 SC 2.4.11): the bar at the bottom of the phone must not cover the element that has the focus, so the page scrolls it clear of the bar.
func TestS1TheFocusedElementIsScrolledClearOfTheBottomBar(t *testing.T) {
	css := cssComment.ReplaceAllString(readCSS(t, embeddedCSS), "")
	var phone, bar string
	for _, r := range flatRules(css) {
		switch r.Sel {
		case "@media (max-width: 59.99rem) >> html":
			phone = r.Body
		case "@media (max-width: 59.99rem) >> body":
			bar = r.Body
		}
	}
	// the same room as the page's own padding under its last row: the bar's height with its offset (--bar-h, 80px: PHONE-BAR), the home indicator's inset and a margin
	const room = "calc(var(--bar-h) + env(safe-area-inset-bottom) + var(--space-3))"
	if !strings.Contains(phone, "scroll-padding-bottom: "+room) || !strings.Contains(bar, "padding-bottom: "+room) {
		t.Errorf("html: %q, body: %q", phone, bar)
	}
	for _, r := range flatRules(css) {
		if r.Sel == "html" && strings.Contains(r.Body, "scroll-padding-bottom") {
			t.Errorf("the desktop has no bar at the bottom but html scrolls clear of one: %q", r.Body)
		}
	}
}

// FIX-2377 (review #2382 P3-1): the focus ring is pinned: a visible 2 px outline in the action colour, never `none`, in a rule of its own.
func TestS1TheFocusRingIsAVisibleOutlineInTheActionColour(t *testing.T) {
	css := cssComment.ReplaceAllString(readCSS(t, embeddedCSS), "")
	found := false
	for _, r := range flatRules(css) {
		if r.Sel == ":focus-visible" {
			found = true
			if !strings.Contains(r.Body, "outline: 2px solid var(--primary)") || !strings.Contains(r.Body, "outline-offset: 2px") || strings.Contains(r.Body, "none") {
				t.Errorf(":focus-visible = %q", r.Body)
			}
		}
		if strings.Contains(r.Body, "outline: none") || strings.Contains(r.Body, "outline: 0") {
			t.Errorf("%s removes the outline (%q): a control then has no visible focus", r.Sel, r.Body)
		}
	}
	if !found {
		t.Error("no :focus-visible rule")
	}
}
