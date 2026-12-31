package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// PUB-3: dashboard-publish.js run unmodified in node with a fake DOM. Each form or button sends ONE POST with the console's action header; a bad value sends nothing; the token's value is gone from the
// field as soon as it is sent; a refusal is said in plain words and ends with "Nothing was changed"; nothing but textContent is written.

const pubNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = []; let reloads = 0;
const els = {};
function el(id, o) {
  o = o || {};
  return { id, attrs: o.attrs || {}, value: o.value === undefined ? '' : o.value, checked: !!o.checked, hidden: true, textContent: o.text || '', handlers: {},
    getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
Object.keys(cfg.elements || {}).forEach(id => { els[id] = el(id, cfg.elements[id]); });
const document = { getElementById(id) { return els[id] || null; } };
const window = { location: { reload() { reloads++; } } };
function fetch(url, opts) {
  calls.push({ url, opts, valueAtCall: els['pub-token'] ? els['pub-token'].value : null });
  const r = (!opts || !opts.method) && cfg.pages && cfg.pages[url] !== undefined ? { status: 200, body: cfg.pages[url] } : (cfg.response || { status: 200, body: '{}' });
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', 'setTimeout', src)(document, window, fetch, { log() {}, error() {}, warn() {} }, (f) => { f(); });
(async () => {
  const outs = {}; let prevented = 0; let bound = {};
  Object.keys(els).forEach(id => { bound[id] = Object.keys(els[id].handlers); });
  for (const a of (cfg.actions || [])) {
    const e = els[a.id];
    if (e && e.handlers[a.event]) { e.handlers[a.event]({ preventDefault() { prevented++; } }); }
    await new Promise(r => setTimeout(r, 30));
  }
  const text = {}, hidden = {}, value = {}, checked = {};
  Object.keys(els).forEach(id => { text[id] = els[id].textContent; hidden[id] = els[id].hidden; value[id] = els[id].value; checked[id] = els[id].checked; });
  console.log(JSON.stringify({ calls, reloads, prevented, bound, text, hidden, value, checked }));
})();
`

type pubRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
		ValueAtCall *string
	}
	Reloads   int
	Prevented int
	Bound     map[string][]string
	Text      map[string]string
	Hidden    map[string]bool
	Value     map[string]string
	Checked   map[string]bool
}

func runPubScript(t *testing.T, cfg map[string]any) pubRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the publishing script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(pubNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	// the page carries the script's words (LANG-2a-2): the English ones unless the test says another language
	lang := i18n.EN
	if l, ok := cfg["lang"].(i18n.Lang); ok {
		lang = l
	}
	if els, ok := cfg["elements"].(m); ok {
		wj, _ := json.Marshal(pubWordsOf(lang))
		els["pub-words"] = m{"text": string(wj)}
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptPublish, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r pubRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

type m = map[string]any

const goodTok = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyzABCDEF"

func listEls(on bool, same bool, values m) m {
	e := m{"pub-result": m{}, "pub-token-form": m{}, "pub-token": m{"value": values["token"]}, "pub-expires": m{"value": values["expires"]}, "pub-token-go": m{}, "pub-token-clear": m{},
		"pub-op-form": m{"attrs": m{"data-on": map[bool]string{true: "1", false: "0"}[on]}}, "pub-op-go": m{}}
	if same {
		e["pub-one-repo"] = m{"checked": values["one"] == true}
		e["pub-ruleset"] = m{"checked": values["rule"] == true}
	}
	return e
}

func TestTheTokenFormSendsOnePostClearsTheFieldAndReloads(t *testing.T) {
	r := runPubScript(t, m{"elements": listEls(false, false, m{"token": " " + goodTok + " ", "expires": " 2027-01-31 "}), "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Reloads != 1 || r.Prevented != 1 {
		t.Fatalf("%+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/publish/token" || c.Opts.Method != "POST" || c.Opts.Body != `{"action":"set","value":"`+goodTok+`","expires":"2027-01-31"}` || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("the request: %+v", c)
	}
	if len(c.Opts.Headers) != 2 || c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Headers["X-Cirak-Console-Action"] != "1" {
		t.Errorf("headers: %v", c.Opts.Headers)
	}
	if c.ValueAtCall == nil || *c.ValueAtCall != "" || r.Value["pub-token"] != "" {
		t.Errorf("the token was still in the field when the request went out: %v / %q", c.ValueAtCall, r.Value["pub-token"])
	}
	if strings.Contains(r.Text["pub-result"], "github_pat") || !strings.Contains(r.Text["pub-result"], "not shown again") {
		t.Errorf("the result: %q", r.Text["pub-result"])
	}
	if r.Hidden["pub-token-go"] || r.Hidden["pub-token-clear"] {
		t.Error("the buttons stay hidden")
	}
}

// PUB-2 reads a token of at most 300 bytes: the script lets one of 300 go and stops one of 301.
func TestTheScriptLetsATokenOfThreeHundredBytesGoAndStopsOneOfThreeHundredAndOne(t *testing.T) {
	tok := func(n int) string { return "github_pat_" + strings.Repeat("A", n-len("github_pat_")) }
	r := runPubScript(t, m{"elements": listEls(false, false, m{"token": tok(300), "expires": "2027-01-31"}), "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if len(r.Calls) != 1 {
		t.Errorf("300 bytes: %+v", r)
	}
	r = runPubScript(t, m{"elements": listEls(false, false, m{"token": tok(301), "expires": "2027-01-31"}), "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if len(r.Calls) != 0 || !strings.Contains(r.Text["pub-result"], "fine-grained") {
		t.Errorf("301 bytes: %+v", r)
	}
}

func TestABadTokenOrDateSendsNothing(t *testing.T) {
	for _, c := range []struct{ tok, exp, say string }{
		{"ghp_" + strings.Repeat("a", 36), "2027-01-31", "fine-grained"},
		{"github_pat_short", "2027-01-31", "fine-grained"},
		{"", "2027-01-31", "fine-grained"},
		{goodTok + "\n x", "2027-01-31", "fine-grained"},
		{goodTok, "", "YYYY-MM-DD"},
		{goodTok, "2027-1-31", "YYYY-MM-DD"},
		{goodTok, "tomorrow", "YYYY-MM-DD"},
	} {
		r := runPubScript(t, m{"elements": listEls(false, false, m{"token": c.tok, "expires": c.exp}), "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
		if len(r.Calls) != 0 || r.Reloads != 0 || !strings.Contains(r.Text["pub-result"], c.say) || !strings.Contains(r.Text["pub-result"], "Nothing was changed") {
			t.Errorf("%q %q: %+v", c.tok, c.exp, r)
		}
	}
}

func TestRefusalsAreSaidInPlainWordsAndNeverWithTheBridgesText(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		must   string
	}{
		{400, `{"error_code":"INVALID_INPUT","reason":"classic_token"}`, "classic token"},
		{400, `{"error_code":"INVALID_INPUT","reason":"bad_expiry"}`, "within a year"},
		{400, `{"error_code":"INVALID_INPUT","reason":"same_user_unstated"}`, "Both statements"},
		{403, `{"error_code":"FORBIDDEN","reason":"no_store"}`, "no place to keep the key"},
		{403, `{"error_code":"FORBIDDEN","reason":"publish_disabled"}`, "Publishing is not switched on for this Bridge"},
		{500, `{"error_code":"INTERNAL","reason":"store"}`, "remove it on the host first"},
		{502, ``, "cannot reach the Bridge"},
		{403, `{"reason":"csrf"}`, "Refused (403, csrf)"},
		{400, `{"reason":"<b>x</b>"}`, "Refused (400)."},
	} {
		r := runPubScript(t, m{"elements": listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), "response": m{"status": c.status, "body": c.body}, "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
		if len(r.Calls) != 1 || r.Reloads != 0 || !strings.Contains(r.Text["pub-result"], c.must) || !strings.Contains(r.Text["pub-result"], "Nothing was changed") || strings.Contains(r.Text["pub-result"], "<b>") {
			t.Errorf("%s: %+v", c.body, r.Text)
		}
		if r.Value["pub-token"] != "" {
			t.Errorf("%s: the token stayed in the field", c.body)
		}
	}
	r := runPubScript(t, m{"elements": listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), "response": m{"network": true}, "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if !strings.Contains(r.Text["pub-result"], "did not answer") {
		t.Errorf("%q", r.Text["pub-result"])
	}
}

func TestTheOperatorsSwitchNeedsBothStatementsWhereTheyAreAskedAndSendsThemBoth(t *testing.T) {
	for _, c := range []struct{ one, rule bool }{{false, false}, {true, false}, {false, true}} {
		r := runPubScript(t, m{"elements": listEls(false, true, m{"one": c.one, "rule": c.rule}), "actions": []m{{"id": "pub-op-form", "event": "submit"}}})
		if len(r.Calls) != 0 || !strings.Contains(r.Text["pub-result"], "Tick both statements") {
			t.Errorf("%+v: %+v", c, r)
		}
	}
	r := runPubScript(t, m{"elements": listEls(false, true, m{"one": true, "rule": true}), "actions": []m{{"id": "pub-op-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/publish/switch" || r.Calls[0].Opts.Body != `{"on":true,"one_repository":true,"main_ruleset":true}` || r.Reloads != 1 {
		t.Errorf("%+v", r)
	}
	// no statements asked: a plain on
	r = runPubScript(t, m{"elements": listEls(false, false, m{}), "actions": []m{{"id": "pub-op-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Calls[0].Opts.Body != `{"on":true}` {
		t.Errorf("%+v", r)
	}
	// on: off, with nothing else
	r = runPubScript(t, m{"elements": listEls(true, false, m{}), "actions": []m{{"id": "pub-op-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Calls[0].Opts.Body != `{"on":false}` {
		t.Errorf("%+v", r)
	}
}

func TestTheTokenCanBeRemovedWithOneClick(t *testing.T) {
	r := runPubScript(t, m{"elements": listEls(false, false, m{}), "actions": []m{{"id": "pub-token-clear", "event": "click"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/publish/token" || r.Calls[0].Opts.Body != `{"action":"clear"}` || r.Reloads != 1 {
		t.Errorf("%+v", r)
	}
}

func projEls(on bool, public bool, forgets int) m {
	e := m{"pub-proj-result": m{}, "pub-proj-form": m{"attrs": m{"data-project": "api", "data-on": map[bool]string{true: "1", false: "0"}[on]}}, "pub-proj-go": m{}, "pub-public": m{"checked": public}}
	for i := 0; i < forgets; i++ {
		e["pub-forget-"+string(rune('0'+i))] = m{"attrs": m{"data-ws": "main", "data-agent": "a" + string(rune('1'+i))}}
	}
	return e
}

func TestAProjectsSwitchSendsItsOwnYesOnlyWhenTicked(t *testing.T) {
	for _, c := range []struct {
		on, public bool
		body       string
	}{{false, false, `{"on":true}`}, {false, true, `{"on":true,"public_ok":true}`}, {true, true, `{"on":false}`}} {
		r := runPubScript(t, m{"elements": projEls(c.on, c.public, 0), "actions": []m{{"id": "pub-proj-form", "event": "submit"}}})
		if len(r.Calls) != 1 || r.Calls[0].URL != "/projects/api/publish" || r.Calls[0].Opts.Body != c.body || r.Reloads != 1 {
			t.Errorf("%+v: %+v", c, r)
		}
	}
}

func TestForgetAsksTwiceAndSendsTheNamesItWasGiven(t *testing.T) {
	r := runPubScript(t, m{"elements": projEls(true, false, 2), "actions": []m{{"id": "pub-forget-0", "event": "click"}}})
	if len(r.Calls) != 0 || !strings.Contains(r.Text["pub-forget-0"], "Click again") || !strings.Contains(r.Text["pub-forget-0"], "cirak/main/a1") || r.Hidden["pub-forget-0"] {
		t.Fatalf("one click: %+v", r)
	}
	r = runPubScript(t, m{"elements": projEls(true, false, 2), "actions": []m{{"id": "pub-forget-0", "event": "click"}, {"id": "pub-forget-0", "event": "click"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/projects/api/publish/forget" || r.Calls[0].Opts.Body != `{"workspace":"main","agent":"a1"}` || r.Reloads != 1 || !strings.Contains(r.Text["pub-proj-result"], "untouched") {
		t.Errorf("two clicks: %+v", r)
	}
	// a click on another branch in between starts again
	r = runPubScript(t, m{"elements": projEls(true, false, 2), "actions": []m{{"id": "pub-forget-0", "event": "click"}, {"id": "pub-forget-1", "event": "click"}}})
	if len(r.Calls) != 0 {
		t.Errorf("%+v", r)
	}
	if r.Text["pub-forget-0"] != "Forget this branch" || !strings.Contains(r.Text["pub-forget-1"], "Click again") {
		t.Errorf("the first button is still armed: %q / %q", r.Text["pub-forget-0"], r.Text["pub-forget-1"])
	}
	r = runPubScript(t, m{"elements": projEls(true, false, 1), "response": m{"status": 404, "body": `{"error_code":"NOT_FOUND","reason":"not_recorded"}`}, "actions": []m{{"id": "pub-forget-0", "event": "click"}, {"id": "pub-forget-0", "event": "click"}}})
	if len(r.Calls) != 1 || r.Reloads != 0 || !strings.Contains(r.Text["pub-proj-result"], "no record of that branch") {
		t.Errorf("%+v", r)
	}
}

func TestTheScriptTakesOnlyNamesOfTheShapeThePublisherUses(t *testing.T) {
	e := projEls(true, false, 1)
	e["pub-forget-0"] = m{"attrs": m{"data-ws": "Main", "data-agent": "a1"}}
	if r := runPubScript(t, m{"elements": e, "actions": []m{{"id": "pub-forget-0", "event": "click"}}}); len(r.Bound["pub-forget-0"]) != 0 {
		t.Error("a bad workspace name was bound")
	}
	e = projEls(true, false, 1)
	e["pub-forget-0"] = m{"attrs": m{"data-ws": "main", "data-agent": "a/1"}}
	if r := runPubScript(t, m{"elements": e, "actions": []m{{"id": "pub-forget-0", "event": "click"}}}); len(r.Bound["pub-forget-0"]) != 0 {
		t.Error("a bad agent name was bound")
	}
	for _, p := range []string{"../x", "API", "a b", ""} {
		e = projEls(true, false, 1)
		e["pub-proj-form"] = m{"attrs": m{"data-project": p, "data-on": "1"}}
		r := runPubScript(t, m{"elements": e, "actions": []m{{"id": "pub-proj-form", "event": "submit"}, {"id": "pub-forget-0", "event": "click"}, {"id": "pub-forget-0", "event": "click"}}})
		if len(r.Calls) != 0 {
			t.Errorf("%q: a request went out: %+v", p, r.Calls)
		}
	}
}

func TestTheScriptDoesNothingOnAPageWithoutTheCard(t *testing.T) {
	r := runPubScript(t, m{"elements": m{"pl-form": m{}}, "actions": []m{{"id": "pl-form", "event": "submit"}}})
	if len(r.Calls) != 0 || r.Reloads != 0 {
		t.Errorf("%+v", r)
	}
}

func TestTheScriptWritesTextContentOnlyAndStaysUnderItsCap(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptPublish)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if len(js) > scriptCap(scriptPublish) {
		t.Errorf("%d bytes, the cap is %d", len(js), scriptCap(scriptPublish))
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "localStorage", "sessionStorage", "document.cookie", "XMLHttpRequest", "sendBeacon", "WebSocket",
		"http://", "https://", "location.href", "location.assign", "window.open", "console.", "'PUT'", "'DELETE'", "setInterval"} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Errorf("%d request sites, want exactly one", n)
	}
	// the three routes the script posts to are exactly the three of the gate
	for _, route := range []string{"'/publish/token'", "'/publish/switch'", "'/projects/' + pn + '/publish'", "'/projects/' + pn + '/publish/forget'"} {
		if !strings.Contains(js, route) {
			t.Errorf("the script does not post to %s", route)
		}
	}
}

// PUBLISH-PAGE (#2713): a switch of the list posts the project's own template; a refusal puts it back; the yes to a public repository is one more field of the same post; a saved key shows
// the way back instead of the script navigating.
func TestAProjectSwitchOfTheGitHubPagePostsAndAFailurePutsItBack(t *testing.T) {
	sw := func(checked bool, name string) m {
		return m{"pub-result": m{}, "pub-sw-0": m{"checked": checked, "attrs": m{"data-pubsw": name}}}
	}
	r := runPubScript(t, m{"elements": sw(true, "cirak"), "actions": []m{{"id": "pub-sw-0", "event": "change"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/projects/cirak/publish" || r.Calls[0].Opts.Method != "POST" || r.Calls[0].Opts.Body != `{"on":true}` || r.Reloads != 1 || r.Text["pub-result"] != "Agents may publish cirak." {
		t.Errorf("switch on: %+v reloads=%d %q", r.Calls, r.Reloads, r.Text["pub-result"])
	}
	r = runPubScript(t, m{"elements": sw(false, "cirak"), "actions": []m{{"id": "pub-sw-0", "event": "change"}}})
	if len(r.Calls) != 1 || r.Calls[0].Opts.Body != `{"on":false}` {
		t.Errorf("switch off: %+v", r.Calls)
	}
	r = runPubScript(t, m{"elements": sw(true, "cirak"), "response": m{"status": 403, "body": `{"reason":"publish_disabled"}`}, "actions": []m{{"id": "pub-sw-0", "event": "change"}}})
	if r.Checked["pub-sw-0"] || r.Reloads != 0 || !strings.Contains(r.Text["pub-result"], "Nothing was changed") {
		t.Errorf("a refused switch stayed on or reloaded: checked=%v reloads=%d %q", r.Checked["pub-sw-0"], r.Reloads, r.Text["pub-result"])
	}
	r = runPubScript(t, m{"elements": sw(true, "../etc"), "actions": []m{{"id": "pub-sw-0", "event": "change"}}})
	if len(r.Calls) != 0 || len(r.Bound["pub-sw-0"]) != 0 {
		t.Error("a switch with a name outside the closed shape was bound")
	}
}

func TestTheYesToAPublicRepositoryIsOneFieldOfThePost(t *testing.T) {
	yes := func(checked bool) m {
		return m{"pub-result": m{}, "pub-yes-0": m{"checked": checked, "attrs": m{"data-pubyes": "site"}}}
	}
	pages := m{"/settings/publishing/public": `<input id="pub-yes-0" type="checkbox" data-pubyes="site">`}
	for _, c := range []struct {
		checked bool
		body    string
	}{{true, `{"on":true,"public_ok":true}`}, {false, `{"on":true}`}} {
		r := runPubScript(t, m{"elements": yes(c.checked), "pages": pages, "actions": []m{{"id": "pub-yes-0", "event": "change"}}})
		if len(r.Calls) != 2 || r.Calls[0].URL != "/settings/publishing/public" || r.Calls[1].URL != "/projects/site/publish" || r.Calls[1].Opts.Body != c.body {
			t.Errorf("checked=%v: %+v", c.checked, r.Calls)
		}
	}
}

// FIX-2743 (P3-3): a stale tab never switches a project on: the yes is posted only while the project is on now.
func TestAStaleYesTabSendsNothingForAProjectThatIsOffNow(t *testing.T) {
	for _, checked := range []bool{true, false} {
		els := m{"pub-result": m{}, "pub-yes-0": m{"checked": checked, "attrs": m{"data-pubyes": "site"}}}
		pages := m{"/settings/publishing/public": `<input id="pub-yes-0" type="checkbox" data-pubyes="other">`}
		r := runPubScript(t, m{"elements": els, "pages": pages, "actions": []m{{"id": "pub-yes-0", "event": "change"}}})
		for _, c := range r.Calls {
			if c.Opts.Method == "POST" {
				t.Errorf("checked=%v: a POST went out for a project that is off: %+v", checked, c)
			}
		}
		if !strings.Contains(r.Text["pub-result"], "This project is off now") || r.Checked["pub-yes-0"] != !checked {
			t.Errorf("checked=%v: text %q, box %v", checked, r.Text["pub-result"], r.Checked["pub-yes-0"])
		}
	}
}

func TestASavedKeyShowsTheWayBackAndDoesNotNavigate(t *testing.T) {
	e := listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"})
	e["pub-token-form"] = m{"attrs": m{"data-next": "1"}}
	e["pub-back"] = m{}
	r := runPubScript(t, m{"elements": e, "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if r.Hidden["pub-back"] || r.Reloads != 0 || len(r.Calls) != 1 {
		t.Errorf("after a saved key: back hidden=%v reloads=%d calls=%d", r.Hidden["pub-back"], r.Reloads, len(r.Calls))
	}
	r = runPubScript(t, m{"elements": listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"}), "actions": []m{{"id": "pub-token-form", "event": "submit"}}})
	if r.Reloads != 1 {
		t.Error("a form without data-next no longer reloads")
	}
}

// CLONE-KEY: the same script on the page of the key for reading private projects: the form's own action is where the POST goes, for saving and for removing.
func TestTheReadingKeyFormPostsToItsOwnRouteAndNowhereElse(t *testing.T) {
	for _, c := range []struct {
		action, want string
	}{{"/clone-key", "/clone-key"}, {"/publish/token", "/publish/token"}, {"/other", "/publish/token"}} {
		e := listEls(false, false, m{"token": goodTok, "expires": "2027-01-31"})
		e["pub-token-form"] = m{"attrs": m{"action": c.action, "data-next": "1"}}
		e["pub-back"] = m{}
		r := runPubScript(t, m{"elements": e, "actions": []m{{"id": "pub-token-form", "event": "submit"}, {"id": "pub-token-clear", "event": "click"}}})
		if len(r.Calls) == 0 || r.Calls[0].URL != c.want {
			t.Errorf("form action %q: %+v", c.action, r.Calls)
		}
	}
	e := listEls(false, false, m{})
	e["pub-token-form"] = m{"attrs": m{"action": "/clone-key", "data-next": "1"}}
	e["pub-back"] = m{}
	r := runPubScript(t, m{"elements": e, "actions": []m{{"id": "pub-token-clear", "event": "click"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/clone-key" || r.Calls[0].Opts.Body != `{"action":"clear"}` {
		t.Errorf("removing the reading key: %+v", r.Calls)
	}
}
