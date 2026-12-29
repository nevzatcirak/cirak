package dashboard

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// CONSOLE-S3b (desk item 6): "More" is closed on a phone on EVERY page, open on a wide one. theme.js is on every page, so the fit is in it (1 KiB cap), run here with a fake document.
const menuHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const mode = process.argv[3]; // phone | wide | nomenu | nomatchmedia
const els = {}, listeners = {};
const menu = { open: true }; // the server sends it open
if (mode !== 'nomenu') { els.menu = menu; }
let mqListener = null;
const mq = { matches: mode === 'phone', addEventListener(e, f) { mqListener = f; } };
const doc = { documentElement: { setAttribute() {}, getAttribute() { return null; } }, getElementById(i) { return els[i] || null; }, addEventListener(e, f) { listeners[e] = f; } };
const win = { localStorage: { getItem() { return null; }, setItem() {}, removeItem() {} } };
if (mode !== 'nomatchmedia') { win.matchMedia = () => mq; }
new Function('window', 'document', src)(win, doc);
listeners.DOMContentLoaded();
const first = menu.open;
let after = null;
if (mqListener) { mq.matches = !mq.matches; mqListener(); after = menu.open; }
console.log(JSON.stringify({ first, after, listened: !!mqListener }));
`

func runMenu(t *testing.T, mode string) string {
	t.Helper()
	n, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the menu fit would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(menuHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(n, h, "assets/"+scriptTheme, mode).CombinedOutput()
	if err != nil {
		t.Fatalf("node (%s): %v\n%s", mode, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestS3bMoreIsClosedOnAPhoneAndOpenOnAWideScreenOnEveryPage(t *testing.T) {
	for mode, want := range map[string]string{
		"phone":        `{"first":false,"after":true,"listened":true}`, // starts closed; widening opens it
		"wide":         `{"first":true,"after":false,"listened":true}`, // starts open; narrowing closes it
		"nomenu":       `{"first":true,"after":null,"listened":false}`, // a page without the menu: nothing happens, nothing throws
		"nomatchmedia": `{"first":true,"after":null,"listened":false}`, // no matchMedia: the menu is left as the server sent it
	} {
		if got := runMenu(t, mode); got != want {
			t.Errorf("%s: %s, want %s", mode, got, want)
		}
	}
}

func TestS3bTheMenuIsInThemeJSWhichEveryPageLoads(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptTheme)
	if err != nil || len(b) > maxThemeBytes {
		t.Fatalf("theme.js: %d bytes (%v), cap %d", len(b), err, maxThemeBytes)
	}
	for _, p := range []string{"/", "/settings", "/projects", "/health", "/workers/add", "/signin", "/profiles", "/workspaces"} {
		code, body := settingsGet(t, settingsHandler(), p)
		if code == 200 && (!strings.Contains(body, `<script src="/theme.js"></script>`) || !strings.Contains(body, `id="menu"`)) {
			t.Errorf("%s: the page has no menu or does not load theme.js", p)
		}
	}
}
