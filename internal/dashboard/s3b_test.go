package dashboard

// ADR-023 A1.6 JS-2, A1.9 S3b and A1.17 (D34): the light theme, theme.js and the toggle. The tests pin the file and
// its caps, the one place it may touch localStorage, where a page loads it, what the script does (with node), the
// frozen script namespace and the scheme detector the no-inline tests share.

import (
	"errors"
	"html"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
)

// maxThemeBytes is the cap of theme.js (A1.6 JS-2, D34): it is blocking in the head, so it stays tiny.
const maxThemeBytes = 1 << 10

// maxConnectionsBytes is the cap of dashboard-connections.js (ADR-038 A4 CN6, D107): the Connections part of a profile page has a script of its own, 4 KiB, outside the D94 sum.
const maxConnectionsBytes = 4 << 10

// maxWorkspacesBytes is the cap of dashboard-workspaces.js (ADR-038 A6 section 7, D112; WS-CLEAN-2): the page of one workspace has a script of its own, 4 KiB, outside the D94 sum.
const maxWorkspacesBytes = 4 << 10

// maxWsActionsBytes is the cap of dashboard-wsactions.js: 4 KiB at STOP-BTN, 6 KiB since START-SPACE (task #2505), which gave a refusal for room its numbers in words (the free space, the
// starts of the hour, the count) where there was one sentence for all three.
const maxWsActionsBytes = 6 << 10

const maxTimeBytes = 3 << 9 // CONSOLE-S4: dashboard-time.js, outside the D94 sum; 1 -> 1.5 KiB by task #2652 (the reader's short date: "28 Dec, 10:50", "yesterday, 08:18")

const maxAskBytes = 2 << 10        // CONFIRM-IN-PAGE (task #2751): dashboard-ask.js, outside the D94 sum
const maxRemoveBytes = 4 << 10     // PROJECT-REMOVE: dashboard-remove.js, outside the D94 sum
const maxArchivedBytes = 4 << 10   // ARCHIVE-DELETE: dashboard-archived.js, outside the D94 sum
const maxMergeBytes = 4 << 10      // MRG-2: dashboard-merge.js, outside the D94 sum
const maxPublishKeyBytes = 4 << 10 // PROJECT-KEY: dashboard-publish-key.js, outside the D94 sum
const maxWorkLimitsBytes = 2 << 10 // LIMITS-IN-CONSOLE: dashboard-worklimits.js, outside the D94 sum

// maxPublishBytes is the cap of dashboard-publish.js (PUB-3, ADR-022 A3 section 14): the Publishing card of the project pages has a script of its own, 8 KiB, outside the D94 sum. It is a new
// cap; the cap of no existing script was changed.
const maxPublishBytes = 8 << 10

// maxSigninBytes is the cap of dashboard-signin.js (LOGIN-L2b-page): the Sign-in page has a script of its own, 8 KiB, outside the D94 sum, loaded only when its buttons are there.
const maxSigninBytes = 8 << 10

// scriptCapFailures returns what is wrong with a set of script sizes (bytes by file name): a dashboard*.js file over
// 16 KiB, the dashboard*.js files together over 32 KiB, theme.js over 1 KiB (it has its own cap and is not part of
// the 32 KiB). The caps are tested over this helper with boundary values, and the real files are run through it.
func scriptCapFailures(sizes map[string]int) []string {
	var out []string
	total := 0
	for name, n := range sizes {
		if name == scriptTheme {
			if n > maxThemeBytes {
				out = append(out, name+" is over its 1 KiB cap")
			}
			continue
		}
		if name == scriptConnections {
			if n > maxConnectionsBytes {
				out = append(out, name+" is over its 4 KiB cap (D107)")
			}
			continue
		}
		if name == scriptWorkspaces {
			if n > maxWorkspacesBytes {
				out = append(out, name+" is over its 4 KiB cap (D112)")
			}
			continue
		}
		if name == scriptWsActions { // STOP-BTN: a cap of its own, outside the D94 sum, like the workspace page's
			if n > maxWsActionsBytes {
				out = append(out, name+" is over its 6 KiB cap (STOP-BTN, START-SPACE)")
			}
			continue
		}
		if name == scriptAsk { // CONFIRM-IN-PAGE: a cap of its own, outside the D94 sum
			if n > maxAskBytes {
				out = append(out, name+" is over its 2 KiB cap (CONFIRM-IN-PAGE)")
			}
			continue
		}
		if name == scriptRemove { // PROJECT-REMOVE: a cap of its own, outside the D94 sum
			if n > maxRemoveBytes {
				out = append(out, name+" is over its 4 KiB cap (PROJECT-REMOVE)")
			}
			continue
		}
		if name == scriptArchived { // ARCHIVE-DELETE: a cap of its own, outside the D94 sum
			if n > maxArchivedBytes {
				out = append(out, name+" is over its 4 KiB cap (ARCHIVE-DELETE)")
			}
			continue
		}
		if name == scriptMerge { // MRG-2: a cap of its own, outside the D94 sum
			if n > maxMergeBytes {
				out = append(out, name+" is over its 4 KiB cap (MRG-2)")
			}
			continue
		}
		if name == scriptTime { // CONSOLE-S4: a cap of its own, outside the D94 sum
			if n > maxTimeBytes {
				out = append(out, name+" is over its 1 KiB cap (CONSOLE-S4)")
			}
			continue
		}
		if name == scriptAgents { // AGENT-ARCHIVE-BTN: a cap of its own, outside the D94 sum, like the workspace page's
			if n > maxWorkspacesBytes {
				out = append(out, name+" is over its 4 KiB cap (AGENT-ARCHIVE-BTN)")
			}
			continue
		}
		if name == scriptSignin { // LOGIN-L2b-page: a cap of its own, outside the D94 sum
			if n > maxSigninBytes {
				out = append(out, name+" is over its 8 KiB cap (LOGIN-L2b-page)")
			}
			continue
		}
		if name == scriptWorkLimits { // LIMITS-IN-CONSOLE: a cap of its own, outside the D94 sum
			if n > maxWorkLimitsBytes {
				out = append(out, name+" is over its 2 KiB cap (LIMITS-IN-CONSOLE)")
			}
			continue
		}
		if name == scriptPublishKey { // PROJECT-KEY: a cap of its own, outside the D94 sum
			if n > maxPublishKeyBytes {
				out = append(out, name+" is over its 4 KiB cap (PROJECT-KEY)")
			}
			continue
		}
		if name == scriptPublish { // PUB-3: a cap of its own, outside the D94 sum
			if n > maxPublishBytes {
				out = append(out, name+" is over its 8 KiB cap (PUB-3)")
			}
			continue
		}
		if name == scriptProjects { // LIMITS-FORM: a cap of its own, outside the D94 sum, like the workspace page's
			if n > maxWorkspacesBytes {
				out = append(out, name+" is over its 4 KiB cap (LIMITS-FORM)")
			}
			continue
		}
		total += n
		if n > maxScriptBytes {
			out = append(out, name+" is over the 16 KiB cap of one script")
		}
	}
	if total > maxScriptsTotalBytes {
		out = append(out, "the dashboard scripts are over the 40 KiB cap of all of them (D94)")
	}
	return out
}

// #584 P3-1: the cap boundaries are committed tests, not only the sizes of today's files.
func TestS3bScriptCapBoundaries(t *testing.T) {
	cases := []struct {
		name  string
		sizes map[string]int
		fails int
	}{
		{"one script at 16384", map[string]int{"dashboard.js": 16384}, 0},
		{"one script at 16385", map[string]int{"dashboard.js": 16385}, 1},
		{"two scripts, total 32768", map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384}, 0},
		{"five scripts, total 40960 (D94)", map[string]int{"dashboard.js": 8192, "dashboard-list.js": 8192, "dashboard-detail.js": 8192, "dashboard-audit.js": 8192, "dashboard-profiles.js": 8192}, 0},
		{"five scripts, total 40961 with no file over its cap", map[string]int{"dashboard.js": 8192, "dashboard-list.js": 8192, "dashboard-detail.js": 8192, "dashboard-audit.js": 8192, "dashboard-profiles.js": 8193}, 1},
		{"theme.js at 1024", map[string]int{scriptTheme: 1024}, 0},
		{"theme.js at 1025", map[string]int{scriptTheme: 1025}, 1},
		{"theme.js is not part of the 40 KiB", map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, "dashboard-detail.js": 8192, scriptTheme: 1024}, 0},
		{"theme.js over its cap does not hide behind a small total", map[string]int{"dashboard.js": 100, scriptTheme: 4096}, 1},
		{"the agents card's script at 4096, outside the sum", map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, "dashboard-detail.js": 8192, scriptAgents: 4096}, 0},
		{"the agents card's script at 4097", map[string]int{scriptAgents: 4097}, 1},
	}
	for _, c := range cases {
		if got := scriptCapFailures(c.sizes); len(got) != c.fails {
			t.Errorf("%s: %d failures %v, want %d", c.name, len(got), got, c.fails)
		}
	}
}

// The real files satisfy the caps, theme.js is in the table of the served scripts and is not a dashboard*.js page script.
func TestS3bTheScriptTableAndTheRealSizes(t *testing.T) {
	sizes := map[string]int{}
	for _, name := range allScripts {
		raw, err := os.ReadFile("assets/" + name)
		if err != nil {
			t.Fatal(err)
		}
		sizes[name] = len(raw)
	}
	if got := scriptCapFailures(sizes); len(got) != 0 {
		t.Errorf("the real scripts break their caps: %v (sizes %v)", got, sizes)
	}
	if len(allScripts) != len(scriptFiles)+18 || allScripts[len(allScripts)-18] != scriptTheme || allScripts[len(allScripts)-17] != scriptExtensions || allScripts[len(allScripts)-16] != scriptTranscript || allScripts[len(allScripts)-15] != scriptProfiles || allScripts[len(allScripts)-14] != scriptConnections || allScripts[len(allScripts)-13] != scriptWorkspaces || allScripts[len(allScripts)-12] != scriptProjects || allScripts[len(allScripts)-11] != scriptWsActions || allScripts[len(allScripts)-10] != scriptPublish || allScripts[len(allScripts)-9] != scriptSignin || allScripts[len(allScripts)-8] != scriptAgents || allScripts[len(allScripts)-7] != scriptTime || allScripts[len(allScripts)-6] != scriptMerge || allScripts[len(allScripts)-5] != scriptArchived || allScripts[len(allScripts)-4] != scriptRemove || allScripts[len(allScripts)-3] != scriptPublishKey || allScripts[len(allScripts)-2] != scriptAsk || allScripts[len(allScripts)-1] != scriptWorkLimits {
		t.Errorf("allScripts = %v: the four dashboard scripts, then theme.js, the extension page's script, the transcript's (ADR-041 T5), the profile forms' (task #1529), the Connections part's (CN6, D107) and the workspace page's (D112, WS-CLEAN-2)", allScripts)
	}
	for _, n := range scriptFiles {
		if n == scriptTheme {
			t.Error("theme.js is in the table of the dashboard*.js scripts")
		}
	}
}

// localStorageUse returns what is wrong with the use of localStorage in one script: it is forbidden everywhere except
// in theme.js, where it may only get, set and remove the theme key (A1.6: "localStorage for anything but the theme key").
// This static check proves only that every use is the first K assignment or a get/set/remove call whose first argument
// is K, and that K is 'cirak-theme'; that the value read or written is only "dark" or "light" is pinned by the node
// tests of theme.js, not here (#591 P3-3).
func localStorageUse(name, code string) []string {
	n := strings.Count(code, "localStorage")
	if name != scriptTheme {
		if n > 0 {
			return []string{name + " uses localStorage (only theme.js may, for the theme key)"}
		}
		return nil
	}
	var out []string
	if n == 0 {
		return []string{"theme.js does not use localStorage"}
	}
	allowed := regexp.MustCompile(`window\.localStorage\.(getItem|setItem|removeItem)\(K[,)]`).FindAllString(code, -1)
	if len(allowed) != n {
		out = append(out, "theme.js touches localStorage other than get/set/remove of K")
	}
	if !regexp.MustCompile(`var K = 'cirak-theme'[,;]`).MatchString(code) && !regexp.MustCompile(`\bK = 'cirak-theme'`).MatchString(code) {
		out = append(out, "theme.js: K is not the theme key 'cirak-theme'")
	}
	return out
}

func TestS3bLocalStorageIsForThemeJSAndTheThemeKeyOnly(t *testing.T) {
	good := "(function () { var K = 'cirak-theme'; try { var v = window.localStorage.getItem(K); window.localStorage.setItem(K, v); window.localStorage.removeItem(K); } catch (e) {} })();"
	if got := localStorageUse(scriptTheme, good); len(got) != 0 {
		t.Errorf("the detector refuses the allowed use: %v", got)
	}
	for _, bad := range []string{
		strings.Replace(good, "getItem(K)", "getItem('other')", 1), strings.Replace(good, "setItem(K, v)", "setItem('x', v)", 1),
		good + " window.localStorage.clear();", good + " var s = window.localStorage;", strings.Replace(good, "'cirak-theme'", "'cirak'", 1),
		"window.localStorage.getItem(K)", "(function () {})();",
	} {
		if len(localStorageUse(scriptTheme, bad)) == 0 {
			t.Errorf("the detector accepts %q", bad)
		}
	}
	if len(localStorageUse(scriptCore, good)) == 0 || len(localStorageUse(scriptList, good)) == 0 {
		t.Error("the detector accepts localStorage in a dashboard script")
	}
	raw, err := os.ReadFile("assets/" + scriptTheme)
	if err != nil {
		t.Fatal(err)
	}
	if got := localStorageUse(scriptTheme, string(raw)); len(got) != 0 {
		t.Errorf("theme.js: %v", got)
	}
}

// A1.9 S3b, A1.3: every page of the dashboard carries the blocking theme script in its head and the toggle in the top
// bar, hidden until the script runs (no dead control without JS, A1.10 item 9); a page never has one without the other.
func TestS3bEveryPageCarriesTheThemeScriptInTheHeadAndTheHiddenToggle(t *testing.T) {
	head := regexp.MustCompile(`(?s)<head>.*?</head>`)
	tag := `<script src="/theme.js"></script>`
	button := regexp.MustCompile(`<button class="btn" type="button" id="theme"[^>]*\shidden[^>]*>Theme</button>`)
	n := 0
	for name, body := range goldenPages(t) {
		n++
		h := head.FindString(body)
		if strings.Count(h, tag) != 1 || strings.Count(body, tag) != 1 {
			t.Errorf("%s: the theme script is not once, in the head", name)
		}
		if strings.Contains(h, "async") || strings.Contains(h, "defer") {
			t.Errorf("%s: the theme script must block (no async, no defer)", name)
		}
		if strings.Index(h, tag) < strings.Index(h, `<link rel="stylesheet" href="/dashboard.css">`) {
			t.Errorf("%s: the theme script is before the stylesheet", name)
		}
		// CONSOLE-FIT-1: the header holds no toggle; the one toggle is the Appearance row of Settings (id theme-row, hidden until the script runs)
		if button.MatchString(body) || strings.Contains(body, `id="theme"`) {
			t.Errorf("%s: a theme toggle is in the header again", name)
		}
	}
	if n < 20 {
		t.Errorf("only %d pages were checked", n)
	}
}

// ---- behaviour, with node (A1.10 item 12: the stored theme value is ignored unless it is dark or light) ---------------

// CONSOLE-FIT-5: the Appearance row of Settings, "Follows your device" and the three choices, hidden until the script runs.
func themeDOM() map[string]any {
	btn := func(id, text string) map[string]any { return withID(withText(node("button", nil), text), id) }
	return withID(node("main", nil, withID(withText(node("span", nil), "Follows your device"), "theme-now"),
		hiddenEl(withID(node("p", nil, btn("theme-sys", "Follows your device"), btn("theme-light", "Light"), btn("theme-dark", "Dark")), "theme-pick"))), "content")
}

func themeRun(t *testing.T, extra map[string]any, steps ...any) jsResult {
	t.Helper()
	sc := map[string]any{"dom": themeDOM(), "scripts": []string{scriptTheme}, "steps": steps}
	for k, v := range extra {
		sc[k] = v
	}
	return runJS(t, sc)
}

func (r jsResult) themeOps() []string {
	var out []string
	for _, s := range r.Log.Storage {
		out = append(out, s.Op+" "+s.Key+" "+s.Value)
	}
	return out
}

func TestS3bThemeScriptAppliesOnlyADarkOrLightStoredValueBeforeFirstPaint(t *testing.T) {
	for _, v := range []string{"dark", "light"} {
		// noReady: the document is not parsed yet, as when a script of the head runs
		res := themeRun(t, map[string]any{"stored": map[string]string{"cirak-theme": v}, "noReady": true})
		if res.HTMLAttrs["data-theme"] != v {
			t.Errorf("stored %q: data-theme = %q before the document is ready", v, res.HTMLAttrs["data-theme"])
		}
		for _, op := range res.themeOps() {
			if strings.HasPrefix(op, "set") || strings.HasPrefix(op, "remove") {
				t.Errorf("stored %q: a valid value was rewritten: %s", v, op)
			}
		}
	}
	for _, bad := range []string{"", "Dark", "LIGHT", "dark ", "auto", "system", "<script>", "javascript:alert(1)", "dark;light", "0", "null", "undefined", "x\x00"} {
		res := themeRun(t, map[string]any{"stored": map[string]string{"cirak-theme": bad}})
		if v, ok := res.HTMLAttrs["data-theme"]; ok {
			t.Errorf("stored %q was used: data-theme = %q", bad, v)
		}
		if !strings.Contains(strings.Join(res.themeOps(), "|"), "remove cirak-theme") {
			t.Errorf("stored %q was not removed: %v", bad, res.themeOps())
		}
		if _, still := res.Store["cirak-theme"]; still {
			t.Errorf("stored %q is still in the store", bad)
		}
	}
	// nothing stored: the system preference applies (no attribute), nothing is written
	res := themeRun(t, nil)
	if _, ok := res.HTMLAttrs["data-theme"]; ok {
		t.Errorf("nothing stored but data-theme = %q", res.HTMLAttrs["data-theme"])
	}
	for _, op := range res.themeOps() {
		if !strings.HasPrefix(op, "get cirak-theme") {
			t.Errorf("an unexpected storage operation with nothing stored: %s", op)
		}
	}
}

func TestS3bThemeChoiceIsHiddenUntilTheScriptRunsAndChoosesAndRemembers(t *testing.T) {
	read := []string{"theme-pick", "theme-now"}
	// nothing stored: the row says it follows the device, the choices appear
	res := themeRun(t, map[string]any{"prefersLight": true}, map[string]any{"read": read}, map[string]any{"click": "theme-dark", "read": read}, map[string]any{"click": "theme-light", "read": read},
		map[string]any{"click": "theme-sys", "read": read})
	if e := res.el(t, 0, "theme-pick"); e.Hidden {
		t.Error("the choices stay hidden although the script ran")
	}
	for i, want := range []string{"Follows your device", "Dark", "Light", "Follows your device"} {
		if got := res.el(t, i, "theme-now").Text; got != want {
			t.Errorf("step %d: the row says %q, want %q", i, got, want)
		}
	}
	if _, ok := res.HTMLAttrs["data-theme"]; ok {
		t.Errorf("after Follows your device the theme is still set: %q", res.HTMLAttrs["data-theme"])
	}
	ops := strings.Join(res.themeOps(), "|")
	if !strings.Contains(ops, "set cirak-theme dark") || !strings.Contains(ops, "set cirak-theme light") || !strings.HasSuffix(ops, "remove cirak-theme ") {
		t.Errorf("the choices were not stored, or the device's was not a removal: %v", res.themeOps())
	}
	// a choice is kept for the page and the store
	res = themeRun(t, nil, map[string]any{"click": "theme-light"})
	if res.HTMLAttrs["data-theme"] != "light" || res.Store["cirak-theme"] != "light" {
		t.Errorf("Light: theme %q, stored %q", res.HTMLAttrs["data-theme"], res.Store["cirak-theme"])
	}
	// a stored choice is what the row says when the page opens
	res = themeRun(t, map[string]any{"stored": map[string]string{"cirak-theme": "dark"}}, map[string]any{"read": read})
	if res.el(t, 0, "theme-now").Text != "Dark" || res.HTMLAttrs["data-theme"] != "dark" {
		t.Errorf("stored dark: %q %q", res.el(t, 0, "theme-now").Text, res.HTMLAttrs["data-theme"])
	}
	// only the theme key is ever touched, and the script makes no request
	for _, op := range res.themeOps() {
		if !strings.Contains(op, " cirak-theme") {
			t.Errorf("a storage operation on another key: %s", op)
		}
	}
	if res.fetchCount() != 0 {
		t.Errorf("the theme script made %d requests", res.fetchCount())
	}
}

func TestS3bThemeScriptSurvivesBlockedFullAndAbsentStorage(t *testing.T) {
	for _, mode := range []string{"blocked", "full", "absent"} {
		res := themeRun(t, map[string]any{"storage": mode}, map[string]any{"click": "theme-light", "read": []string{"theme-pick", "theme-now"}})
		if e := res.el(t, 0, "theme-pick"); e.Hidden {
			t.Errorf("%s storage: the choices stayed hidden", mode)
		}
		if res.HTMLAttrs["data-theme"] != "light" || res.el(t, 0, "theme-now").Text != "Light" {
			t.Errorf("%s storage: the click did not choose the theme for this page (%q)", mode, res.HTMLAttrs["data-theme"])
		}
	}
}

// A script that is not there (no JS) leaves the toggle hidden: the page without the script is the no-JS render.
func TestS3bToggleStaysHiddenWithoutTheScript(t *testing.T) {
	res := runJS(t, map[string]any{"dom": themeDOM(), "scripts": []string{scriptCore}, "steps": []any{map[string]any{"read": []string{"theme-pick"}}}})
	if e := res.el(t, 0, "theme-pick"); !e.Hidden {
		t.Error("the core alone showed the theme toggle")
	}
}

// JS-2 and #585 P3-2: the page namespace is frozen, so no script can replace a helper another script uses.
func TestS3bTheScriptNamespaceIsFrozen(t *testing.T) {
	res := runJS(t, map[string]any{"dom": themeDOM(), "scripts": []string{scriptCore},
		"probes": []string{
			"Object.isFrozen(window.cirakDash)",
			"(function () { 'use strict'; try { window.cirakDash.el = null; return 'assigned'; } catch (e) { return 'refused'; } })()",
			"(function () { 'use strict'; try { window.cirakDash.extra = 1; return 'added'; } catch (e) { return 'refused'; } })()",
			"typeof window.cirakDash.poll",
		}})
	want := []any{true, "refused", "refused", "function"}
	for i, w := range want {
		if i >= len(res.Probes) || res.Probes[i] != w {
			t.Errorf("probe %d = %v, want %v (all %v)", i, res.Probes, w, res.Probes)
			break
		}
	}
	raw, _ := os.ReadFile("assets/" + scriptCore)
	if !strings.Contains(string(raw), "Object.freeze(") {
		t.Error("the core does not freeze its namespace")
	}
}

// ---- the scheme detector of the no-inline tests (#585 P3-1) -------------------------------------------------------

// urlScheme is the form of an attribute value a browser acts on: the HTML entities decoded, every ASCII tab, CR and LF
// removed (browsers strip them anywhere in a URL), leading and trailing C0 controls and spaces trimmed, lower case.
func urlScheme(v string) string {
	v = html.UnescapeString(v)
	v = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(v)
	v = strings.TrimFunc(v, func(r rune) bool { return r <= 0x20 })
	return strings.ToLower(v)
}

func runsScript(v string) bool { return strings.HasPrefix(urlScheme(v), "javascript:") }

func TestS3bTheJavascriptSchemeDetectorSeesTheFormsABrowserRuns(t *testing.T) {
	for _, bad := range []string{
		"javascript:alert(1)", " JaVaScRiPt:alert(1)", "jav&#x09;ascript:alert(1)", "jav&#9;ascript:alert(1)", "jav&#10;ascript:alert(1)",
		"java&#13;script:alert(1)", "j\ta\nv\ra\tscript:alert(1)", "\x01javascript:alert(1)", "&#x20;javascript:alert(1)", "javascript&colon;alert(1)x",
	} {
		// "javascript&colon;" is the one entity form html.UnescapeString turns into the colon
		if !runsScript(bad) {
			t.Errorf("the detector accepts %q", bad)
		}
	}
	for _, good := range []string{"/session/opencode/ses_x", "#content", "https://example.test/javascript:", "javascript", "java script:x", ""} {
		if runsScript(good) {
			t.Errorf("the detector refuses %q", good)
		}
	}
}

// A page whose markup carries a javascript: URL with a control character in the scheme is refused by the detectors the
// no-inline tests use (the real pages carry none).
func TestS3bNoInlineAttributeScanRefusesAControlCharacterInTheScheme(t *testing.T) {
	page := `<a href="jav&#x09;ascript:alert(1)">x</a>`
	bad := 0
	for _, a := range htmlAttrs(page) {
		if runsScript(a.value) {
			bad++
		}
	}
	if bad != 1 {
		t.Errorf("the attribute scan found %d javascript: URLs in %q, want 1", bad, page)
	}
}

// ---- #580 P3-1: the audit page parameter is digits only ---------------------------------------------------------

// With the full ring (1000 entries, 10 pages) the characters between '9' and 'z' must not select a page: a parser
// that accepts them would map ":" to page 10.
func TestS3bAuditPageParameterIsDigitsOnlyOnAFullRing(t *testing.T) {
	o := v2Opts()
	o.Audit = fakeAuditOf(auditEntries(AuditRingSize, "interrupt", "accepted")...)
	h := NewHandlerOptions(&fakeSource{}, nil, o)
	_, first, _ := getBody(t, h, "/audit")
	for _, v := range []string{":", ";", "<", "0:", "1:", "a", "z", "%3A", "٣", "+1", "%201", "1%20", "10x"} {
		code, body, _ := getBody(t, h, "/audit?page="+v)
		if code != http.StatusOK || body != first {
			t.Errorf("page=%q: %d, the page is not page 1", v, code)
		}
	}
	if _, body, _ := getBody(t, h, "/audit?page=10"); body == first {
		t.Error("page=10 of a full ring shows page 1")
	}
}

// ---- the P3 follow-ups of #576 ------------------------------------------------------------------------------------

// #576 P3-2: the label rules, one character at a time (a "return true for any one-byte value" mutation must fail).
func TestS3bLabelSingleCharacterCases(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == EnvLabel {
				return v
			}
			return ""
		}
	}
	for _, ok := range []string{"a", "Z", "0", "-", ".", "_"} {
		if !ValidLabel(ok) {
			t.Errorf("%q was refused", ok)
		}
		if _, err := ConfigFromEnv(env(ok)); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"<", ">", "&", "'", `"`, "=", ":", "\\", "(", ")", "/", "é", "\t", "\n", "\r", "\x00", ";", "`", "%", "#", "?", "{", "$"} {
		if ValidLabel(bad) {
			t.Errorf("%q was accepted", bad)
		}
		if _, err := ConfigFromEnv(env(bad)); err == nil || !strings.Contains(err.Error(), EnvLabel) || strings.Contains(err.Error(), bad) {
			t.Errorf("%q: error %v must name the variable and never echo the value", bad, err)
		}
	}
}

// #576 P3-4: a 503 page keeps the top bar: the label is process configuration and is known when the Source is down;
// the token badge comes from Health, which is memory only, so it stays too (unless Health itself fails).
func TestS3bUnavailablePagesKeepTheTopBar(t *testing.T) {
	for _, c := range []struct {
		target string
		set    func(*s3Src)
		badge  bool
	}{
		{"/", func(s *s3Src) { s.rowsErr = errors.New("SECRET-BACKEND-DOWN-7f3a") }, true},
		{"/catalog", func(s *s3Src) { s.rowsErr = errors.New("SECRET-BACKEND-DOWN-7f3a") }, true},
		{"/executions", func(s *s3Src) { s.execsErr = errors.New("SECRET-BACKEND-DOWN-7f3a") }, true},
		{"/health", func(s *s3Src) { s.healthErr = errors.New("SECRET-BACKEND-DOWN-7f3a") }, false},
	} {
		src := newS3Src()
		c.set(src)
		code, body, hdr := getBody(t, s3Handler(src, "bridge-a"), c.target)
		if code != http.StatusServiceUnavailable || hdr.Get("Retry-After") == "" {
			t.Fatalf("%s = %d, want 503 with Retry-After", c.target, code)
		}
		bar := between(t, body, `<header class="topbar">`, `</header>`)
		if got := strings.Contains(bar, "Token expires in"); got && !c.badge { // the badge is in the header only when it is due within a week (CONSOLE-FIT-1: the rest is a row of Settings)
			t.Errorf("%s: token badge shown although its source failed", c.target)
		}
		if !strings.Contains(bar, `<nav aria-label="Main">`) {
			t.Errorf("%s: the 503 page lost the header", c.target)
		}
		if strings.Contains(body, "SECRET-BACKEND-DOWN-7f3a") {
			t.Errorf("%s: the 503 page carries the Source's error text (#591 P3-4)", c.target)
		}
	}
}

// #576 P3-5: the build row shows the whole revision (the VCS revision is 40 hex characters), in the page and in the
// JSON twin, so an operator can compare it with a commit; it stays bounded.
func TestS3bHealthShowsTheWholeBuildRevision(t *testing.T) {
	src := newS3Src()
	rev := "0123456789abcdef0123456789abcdef01234567"
	_, body, _ := getBody(t, s3Handler(src, ""), "/health")
	if !strings.Contains(body, "<code>"+rev+"</code>") {
		t.Errorf("the page does not show the whole revision")
	}
	_, twin, _ := getBody(t, s3Handler(src, ""), "/api/state/health")
	if !strings.Contains(twin, rev) {
		t.Errorf("the twin does not carry the whole revision")
	}
	src.health.Build = strings.Repeat("a", 500)
	_, long, _ := getBody(t, s3Handler(src, ""), "/health")
	if strings.Contains(long, strings.Repeat("a", 65)) {
		t.Error("an over-long revision is not bounded")
	}
}

// #576 P3-6: the page says that the list is capped (the Source caps at 200, so the page can never count more).
func TestS3bExecutionsFootnoteSaysTheListIsCapped(t *testing.T) {
	_, body, _ := getBody(t, s3Handler(newS3Src(), ""), "/executions")
	if !strings.Contains(body, "at most the newest 200 executions") {
		t.Error("the executions page does not say that the list is capped at 200")
	}
}
