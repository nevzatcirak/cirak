package dashboard

import (
	"os"
	"strings"
	"testing"
)

// CONSOLE-S3b made "More" closed on a phone; CONSOLE-FIT-1 (item 4) took the menu out of the header altogether: theme.js has no menu code, no page has one, and every page still loads theme.js (the theme of Settings > Appearance).
func TestFitTheMoreMenuIsGoneFromEveryPageAndThemeJSKeepsOnlyTheTheme(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptTheme)
	if err != nil || len(b) > scriptCap(scriptTheme) {
		t.Fatalf("theme.js: %d bytes (%v), cap %d", len(b), err, scriptCap(scriptTheme))
	}
	if strings.Contains(string(b), "'menu'") || strings.Contains(string(b), "matchMedia('(max-width") {
		t.Error("theme.js still fits a menu")
	}
	for _, p := range []string{"/", "/settings", "/projects", "/health", "/workers/add", "/signin", "/profiles", "/workspaces"} {
		code, body := settingsGet(t, settingsHandler(), p)
		if code != 200 {
			continue
		}
		if !strings.Contains(body, `<script src="/theme.js"></script>`) {
			t.Errorf("%s: the page does not load theme.js", p)
		}
		if strings.Contains(body, `id="menu"`) || strings.Contains(body, ">More</summary>") || strings.Contains(body, `class="menu`) {
			t.Errorf("%s: the more menu is back", p)
		}
	}
}
