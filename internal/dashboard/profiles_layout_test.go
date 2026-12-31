package dashboard

// Task #1646 (UI-PROFILES, D86): the profile pages look like the rest of the console. They had a header of their own (no active item, no token expiry, no "Read-only"),
// no link from anywhere, forms with the label and a 130 px field on one line, a settings list followed by the same four fields empty, and words that name slices. These tests
// pin the shared header, the link, the form structure, the one place the values are, and the words. A headless browser looks at the result: scripts/ui/phone-check.js.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// layoutPages renders the four pages that used to carry a header of their own, and a shell page, in remote mode with a token that expires soon (so the chip is there).
func layoutPages(t *testing.T, withProfiles bool) map[string]string {
	t.Helper()
	src := newS3Src()
	exp := v2Now.Add(3 * 24 * time.Hour)
	src.health = s3Health(&exp)
	o := v2Opts()
	o.Label = "bridge-a"
	o.Extensions = &fakeExt{model: approvableModel()}
	o.WorkerAdd = &fakeAdd{}
	if withProfiles {
		o.Profiles = &fakeProfiles{model: pfModel()}
	}
	h := NewHandlerOptions(src, nil, o)
	out := map[string]string{}
	for name, target := range map[string]string{"sessions": "/sessions", "overview": "/", "health": "/health", "audit": "/audit", "profiles": "/profiles", "profile": "/profiles/default",
		"extensions": "/workers/a/extensions", "worker-add": "/workers/add"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set(operatorHeader, "nevzat")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			if name == "profiles" || name == "profile" {
				if !withProfiles {
					continue
				}
			}
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		out[name] = rec.Body.String()
	}
	return out
}

var currentItem = regexp.MustCompile(` aria-current="page"`)

// The header is ONE piece of markup: the profile pages' header is the shell's, whatever the page, apart from which item is current.
func TestProfilePagesUseTheSharedHeader(t *testing.T) {
	pages := layoutPages(t, true)
	// the quiet link of the phone's header depends on the place (it is not drawn on Projects): the rest of the header is the same everywhere
	quiet := regexp.MustCompile(`<a class="quiet" href="/projects">All projects</a>\n`)
	hdr := func(body string) string {
		return quiet.ReplaceAllString(currentItem.ReplaceAllString(between(t, body, `<header class="topbar">`, `</header>`), ""), "")
	}
	want := hdr(pages["sessions"])
	for _, name := range []string{"overview", "health", "audit", "profiles", "profile", "extensions", "worker-add"} {
		got := hdr(pages[name])
		if got != want {
			t.Errorf("%s: the header is not the shell's:\n--- got\n%s\n--- want\n%s", name, got, want)
		}
		for _, w := range []string{`id="operator"`, `id="instance"`, `<details`} { // CONSOLE-FIT-1: the more menu is gone, who and where are rows of Settings
			if strings.Contains(got, w) {
				t.Errorf("%s: the header still has %q", name, w)
			}
		}
	}
}

// topOf is the part of a page up to the end of its top bar: the main menu, without the side menu of the settings frame.
func topOf(page string) string {
	if i := strings.Index(page, "</header>"); i > 0 {
		return page[:i]
	}
	return page
}

// The current item is marked on the profile pages (and only there: the two other pages have no item of their own).
func TestProfilePagesMarkTheirItemAsCurrent(t *testing.T) {
	pages := layoutPages(t, true)
	place := `<li><a href="/settings" aria-current="page">Settings</a></li>` // the place (CONSOLE-S1) ...
	for _, name := range []string{"profiles", "profile"} {
		if !strings.Contains(oldNav(pages[name]), place) || strings.Count(topOf(pages[name]), ` aria-current="page"`) != 1 { // the section row is gone: Settings is the one current item
			t.Errorf("%s: Settings is not the one current item", name)
		}
	}
	for _, name := range []string{"extensions", "worker-add"} {
		if strings.Contains(topOf(pages[name]), ` aria-current="page"`) { // the top menu only: the side menu of the settings frame marks its own row (SETTINGS-FRAME, #2845)
			t.Errorf("%s marks an item as current", name)
		}
	}
}

// Nothing linked to /profiles: the item is in the main menu of every page when the store is there, and in none when it is not.
func TestTheMainMenuLinksToProfilesWhenTheStoreIsConfigured(t *testing.T) {
	link := `<li><a href="/settings"` // CONSOLE-S2: Settings is the page of rows; Profiles is a row of it and an item of its section row
	for name, body := range layoutPages(t, true) {
		if !strings.Contains(between(t, body, `<header class="topbar">`, `</header>`), link) {
			t.Errorf("%s: the menu does not link to /settings", name)
		}
		// the link is in the main navigation, which the phone shows as its bottom bar (CONSOLE-S1)
		if !strings.Contains(body[strings.Index(body, `<nav aria-label="Main">`):strings.Index(body, `</header>`)], link) {
			t.Errorf("%s: the Settings link is not in the main navigation", name)
		}
	}
	for name, body := range layoutPages(t, false) {
		if strings.Contains(body, `href="/profiles"`) {
			t.Errorf("%s: links to /profiles although the store is not configured", name)
		}
	}
}

// Label above the field, a hint under it, the frame of the fieldset gone; the ids and names the script reads are the same.
func TestProfileFormsPutTheLabelAboveTheFieldAndAHintUnderIt(t *testing.T) {
	pages := layoutPages(t, true)
	for _, name := range []string{"profiles", "profile"} {
		b := pages[name]
		if strings.Contains(b, "<p><label") {
			t.Errorf("%s: a label and its field still share one paragraph (they run together on one line)", name)
		}
		fields := regexp.MustCompile(`<div class="field"><label for="([^"]+)">[^<]+</label>(<input|<textarea|<select)`).FindAllStringSubmatch(b, -1)
		if len(fields) < 4 {
			t.Errorf("%s: %d fields with their label above them, want at least 4", name, len(fields))
		}
		if strings.Count(b, `<form `) != strings.Count(b, `class="pform"`) && !strings.Contains(b, `class="pform" `) {
			t.Errorf("%s: a form lacks the pform class", name)
		}
		for _, id := range []string{"pf-description", "pf-model", "pf-git-name", "pf-git-email"} {
			if !regexp.MustCompile(`<label for="`+id+`">`).MatchString(b) || !strings.Contains(b, `id="`+id+`"`) {
				t.Errorf("%s: the field %s or its label is gone", name, id)
			}
		}
		if !strings.Contains(b, `class="field-hint"`) {
			t.Errorf("%s: no field has a hint", name)
		}
	}
	b := pages["profile"]
	for _, id := range []string{"pf-sname", "pf-svalue", "pf-sexp", "pf-ocbody"} {
		if !regexp.MustCompile(`<div class="field"><label for="` + id + `">`).MatchString(b) {
			t.Errorf("profile: %s is not in a field with its label above", id)
		}
	}
	// a secret is write-only: the value field never carries a value
	if m := regexp.MustCompile(`<input id="pf-svalue"[^>]*>`).FindString(b); m == "" || strings.Contains(m, ` value=`) {
		t.Errorf("the secret value field is missing or prefilled: %s", m)
	}
	css := cssFile(t)
	for _, rule := range []string{".pform fieldset", ".pform .field", ".pform .input", ".pform .field-hint", ".pform legend"} {
		if !strings.Contains(css, rule) {
			t.Errorf("the stylesheet has no rule for %q", rule)
		}
	}
	// the fieldset frame is gone and a field is not 130 px: a width a person can type in, never wider than the screen
	fs := regexp.MustCompile(`\.pform fieldset\s*\{[^}]*\}`).FindString(css)
	if !strings.Contains(fs, "border: 0") && !strings.Contains(fs, "border:0") {
		t.Errorf("the fieldset keeps its frame: %q", fs)
	}
	in := regexp.MustCompile(`\.pform \.input\s*\{[^}]*\}`).FindString(css)
	if !strings.Contains(in, "width: 100%") || !strings.Contains(in, "max-width") {
		t.Errorf("a field has no width of its own: %q", in)
	}
}

// The settings are in the form, with the stored values: no list followed by the same four fields empty.
func TestTheSettingsAreOneFormWithTheStoredValues(t *testing.T) {
	b := layoutPagesProfile(t)
	if strings.Contains(b, "<dl>") || strings.Contains(b, "<dt>") {
		t.Error("the profile page still shows a definition list of the settings")
	}
	for _, v := range []string{`value="the default"`, `value="claude-opus-5-5"`, `value="Cirak Worker"`, `value="w@users.noreply.github.com"`} {
		if strings.Count(b, v) != 1 {
			t.Errorf("the stored value %s is in the page %d times, want once (in its field)", v, strings.Count(b, v))
		}
	}
	// the card is called Settings and holds the form; the same text is not printed outside a field
	i := strings.Index(b, "<h2>Settings</h2>")
	if i < 0 || !strings.Contains(b[i:i+400], `<form id="pf-fields"`) {
		t.Error("the Settings card does not hold the form")
	}
	if strings.Contains(b, "Change the settings</legend>") {
		t.Error("the form repeats the card's heading as its legend")
	}
}

func layoutPagesProfile(t *testing.T) string { return layoutPages(t, true)["profile"] }

// Words for a person: what a profile is, in one sentence, and none of the names of slices.
func TestProfilePagesSpeakToAPersonNotInSliceNames(t *testing.T) {
	pages := layoutPages(t, true)
	for _, name := range []string{"profiles", "profile"} {
		b := pages[name]
		text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(b, " ")
		for _, bad := range []string{"HP1", "HP2", "HP3", "HP4", "renders it; this page only stores it", "a template without a", "slice", "ADR-", "D9"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: the words still say %q", name, bad)
			}
		}
	}
	b := pages["profiles"]
	if !strings.Contains(b, "A profile is a named set of defaults") {
		t.Error("the list page does not say what a profile is")
	}
	if n := strings.Count(b, "A profile is "); n != 1 {
		t.Errorf("what a profile is is said %d times, want one sentence", n)
	}
}

// The story of the stylesheet that phone_test.go pins for the header continues for the forms: a phone gets the same single column.
func TestProfileFormsFitAPhone(t *testing.T) {
	css := cssFile(t)
	in := regexp.MustCompile(`\.pform \.input\s*\{[^}]*\}`).FindString(css)
	if strings.Contains(in, "width: 130px") || regexp.MustCompile(`[^-]width:\s*\d+px`).MatchString(in) {
		t.Errorf("a field has a fixed pixel width: %q", in)
	}
	if !strings.Contains(css, ".pform .field") || !strings.Contains(regexp.MustCompile(`\.pform \.field\s*\{[^}]*\}`).FindString(css), "min-width: 0") {
		t.Error("a field can not shrink below its content (a wide pattern or a long value would push the page wider than the phone)")
	}
}

func cssFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
