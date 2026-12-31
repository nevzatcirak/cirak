package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// LOGIN-L2b-page: the Sign-in page says the state in plain words, offers the one next step, names the exact keys when the login socket or the login is not configured, and shows a sign-in only as a
// fingerprint. Nothing on it is inline; its script is loaded only when its buttons are there.

type fakeSignin struct {
	m      LoginPageModel
	err    error
	inMenu bool
}

func (f fakeSignin) LoginPage(context.Context) (LoginPageModel, error) { return f.m, f.err }
func (f fakeSignin) InMenu() bool                                      { return f.inMenu }

func signinGet(t *testing.T, f fakeSignin) (int, string) {
	t.Helper()
	code, body, _ := v2Get(t, NewHandlerOptions(NullSource{}, nil, Options{Signin: f}), "/signin")
	return code, body
}

func base(mod func(*LoginPageModel)) fakeSignin {
	m := LoginPageModel{Mode: "both", ReadAs: "both", State: "draft", Issuer: "id.example.test", TestAgeSeconds: -1, SocketOn: true, LinkRoom: true}
	if mod != nil {
		mod(&m)
	}
	return fakeSignin{m: m, inMenu: true}
}

func TestSigninWithoutASourceIs404AndTheMenuHasNoEntry(t *testing.T) {
	code, _, _ := v2Get(t, NewHandlerOptions(NullSource{}, nil, Options{}), "/signin")
	if code != 404 {
		t.Fatalf("%d", code)
	}
	_, home, _ := v2Get(t, NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{inMenu: false}}), "/")
	if strings.Contains(home, `href="/signin"`) {
		t.Error("the menu has Sign-in although the login is not configured")
	}
	_, home, _ = v2Get(t, NewHandlerOptions(NullSource{}, nil, Options{Signin: fakeSignin{inMenu: true}}), "/")
	if !strings.Contains(oldNav(home), `<li><a href="/settings">Settings</a></li>`) {
		t.Error("the menu lacks Settings, the page whose row is Sign-in") // CONSOLE-S2: Settings is its own page
	}
	_, page := signinGet(t, base(nil))
	if !strings.Contains(oldNav(page), `<a href="/settings" aria-current="page">Settings</a>`) || strings.Count(topOf(page), ` aria-current="page"`) != 1 {
		t.Error("Settings is not the one current place")
	}
}

func TestSigninNamesTheExactKeysWhenTheLoginIsNotSetUpAndOffersNothing(t *testing.T) {
	code, b := signinGet(t, fakeSignin{inMenu: true, m: LoginPageModel{Mode: "proxy", Missing: []string{"console.login", "console.login_providers", "console.login_state_file", "console.hosts"}}})
	if code != 200 {
		t.Fatalf("%d", code)
	}
	for _, w := range []string{"not set up", "<code>console.login</code>", "<code>console.login_providers</code>", "<code>console.login_state_file</code>", "<code>console.hosts</code>"} {
		if !strings.Contains(b, w) {
			t.Errorf("lacks %q", w)
		}
	}
	for _, no := range []string{"<form", `type="submit"`, "dashboard-signin.js", "error", "Error"} {
		if strings.Contains(b, no) {
			t.Errorf("an unconfigured page has %q", no)
		}
	}
}

func TestSigninWithoutTheSocketNamesItsKeyAndShowsNoButton(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.SocketOn = false; m.Linked = []string{"0123456789ab"} }))
	if !strings.Contains(b, "Set <code>console.login_socket</code> to an absolute path") || !strings.Contains(b, `<details class="rest"><summary>How to switch the buttons on</summary>`) || strings.Contains(b, "<form") || strings.Contains(b, `type="submit"`) || strings.Contains(b, "dashboard-signin.js") {
		t.Errorf("no socket:\n%s", b)
	}
	if !strings.Contains(b, "0123456789ab") || strings.Contains(b, "Unlink") {
		t.Error("the linked fingerprint is shown, with no unlink button")
	}
}

func TestSigninEachStateHasOneNextStep(t *testing.T) {
	for name, c := range map[string]struct {
		mod    func(*LoginPageModel)
		step   string
		button string
		code   bool
		says   string
	}{
		"draft":        {nil, "test", "Test the sign-in", false, "saved but not tested"},
		"tested":       {func(m *LoginPageModel) { m.State = "tested"; m.TestGood = true; m.TestAgeSeconds = 125 }, "on", "Turn the sign-in on", true, "tested and ready"},
		"tested stale": {func(m *LoginPageModel) { m.State = "tested"; m.TestAgeSeconds = 900 }, "test", "Test the sign-in", false, "older than ten minutes"},
		"on":           {func(m *LoginPageModel) { m.State = "on"; m.SignIn = true }, "off", "Turn the sign-in off", false, "is on, beside the GitHub path"},
		"on oidc":      {func(m *LoginPageModel) { m.State = "on"; m.SignIn = true; m.ReadAs = "oidc"; m.Mode = "oidc" }, "off", "Turn the sign-in off", false, "the only way in"},
		"reset":        {func(m *LoginPageModel) { m.Forced = true; m.State = "draft" }, "test", "Test the sign-in", false, "off since a reset"},
	} {
		_, b := signinGet(t, base(c.mod))
		if strings.Count(b, `data-step="`) != 1 || !strings.Contains(b, `data-step="`+c.step+`"`) || !strings.Contains(b, `action="/login/`+c.step+`"`) || !strings.Contains(b, c.button) || !strings.Contains(b, c.says) {
			t.Errorf("%s: step/button/words:\n%s", name, b)
		}
		if got := strings.Contains(b, `id="si-code"`); got != c.code {
			t.Errorf("%s: code field %v", name, got)
		}
		if c.code && (!strings.Contains(b, "cirak console login code") || !strings.Contains(b, "works once, for ten minutes")) {
			t.Errorf("%s: the command and why are not said", name)
		}
		if !strings.Contains(b, `src="/dashboard-signin.js"`) || !strings.Contains(b, `id="si-go" hidden`) {
			t.Errorf("%s: the script and the hidden button", name)
		}
	}
}

func TestSigninLinkedFingerprintsAreTheOnlyIdentityShownAndEachHasAnUnlink(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.Linked = []string{"0123456789ab", "ba9876543210", "not-a-hash", "abc"} }))
	for _, w := range []string{"0123456789ab", "ba9876543210", `id="si-unlink-0" data-hash="0123456789ab" hidden`, `id="si-unlink-1" data-hash="ba9876543210" hidden`, `action="/login/link"`, `action="/login/link/confirm"`, "Link another sign-in", "Confirm the link"} {
		if !strings.Contains(b, w) {
			t.Errorf("lacks %q", w)
		}
	}
	if strings.Contains(b, "not-a-hash") || strings.Contains(b, `id="si-unlink-2"`) || strings.Contains(b, "<code>abc</code>") {
		t.Error("a value that is not a fingerprint was shown")
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.LinkRoom = false }))
	if strings.Contains(b, `action="/login/link"`) || strings.Contains(b, `si-confirm-form`) {
		t.Error("link forms although there is no room")
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.Mode = "oidc"; m.ReadAs = "oidc" }))
	if strings.Contains(b, `action="/login/link"`) {
		t.Error("link under oidc")
	}
}

func TestSigninProblemAndAnErrorOfTheSourceOfferNoChange(t *testing.T) {
	code, b := signinGet(t, base(func(m *LoginPageModel) { m.Problem = true }))
	if code != 200 || !strings.Contains(b, "could not be read just now") || strings.Contains(b, "<form") || strings.Contains(b, "dashboard-signin.js") {
		t.Errorf("%d %s", code, b)
	}
	code, b = signinGet(t, fakeSignin{err: errors.New("boom /etc/secret"), inMenu: true})
	if code != 503 || strings.Contains(b, "boom") || strings.Contains(b, "/etc") || strings.Contains(b, "<form") {
		t.Errorf("%d %s", code, b)
	}
}

func TestSigninPageIsAPhonePageWithNothingInlineAndTheScriptOnlyWithButtons(t *testing.T) {
	for _, f := range []fakeSignin{base(nil), base(func(m *LoginPageModel) { m.State = "tested"; m.TestGood = true; m.Linked = []string{"0123456789ab"} }), base(func(m *LoginPageModel) { m.SocketOn = false })} {
		code, b, h := v2Get(t, NewHandlerOptions(NullSource{}, nil, Options{Signin: f}), "/signin")
		if code != 200 || !strings.Contains(b, `name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover"`) || !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%d %v", code, h)
		}
		for _, bad := range []string{" style=", " onclick=", " onsubmit=", " onload=", "javascript:", "<style", "<script>", "<script type"} {
			if strings.Contains(strings.ToLower(b), bad) {
				t.Errorf("inline %q in the page", bad)
			}
		}
		if n := strings.Count(b, "<script src="); (n == 2) != strings.Contains(b, "<form") || n > 2 {
			t.Errorf("%d scripts for a page with forms=%v", n, strings.Contains(b, "<form"))
		}
	}
}

func TestSigninEverythingFromTheSourceIsEscapedAndCapped(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.Issuer = `<script>alert(1)</script>` + strings.Repeat("x", 500) }))
	if strings.Contains(b, "<script>alert") || strings.Count(b, "x") > 400 {
		t.Error("the issuer is not escaped or capped")
	}
	_, b = signinGet(t, fakeSignin{inMenu: true, m: LoginPageModel{Missing: []string{"console.login", "<b>x</b>", "Console.Login", "", "console.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}})
	if strings.Contains(b, "<b>x</b>") || strings.Contains(b, "Console.Login") || strings.Contains(b, strings.Repeat("a", 60)) || strings.Count(b, "<li><code>") != 1 {
		t.Error("a key name of an odd shape was shown")
	}
}

// ---- the script, in node with a fake DOM

const signinHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [], assigns = []; let reloads = 0;
const els = {};
function el(id, o) { o = o || {}; return { id, attrs: o.attrs || {}, value: o.value === undefined ? '' : o.value, hidden: true, textContent: o.text || '', handlers: {},
  getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } }; }
Object.keys(cfg.elements || {}).forEach(id => { els[id] = el(id, cfg.elements[id]); });
const document = { getElementById(id) { return els[id] || null; } };
const window = { location: { reload() { reloads++; }, assign(u) { assigns.push(u); } } };
let n = 0;
function fetch(url, opts) {
  const field = els['si-code'] ? els['si-code'].value : null, field2 = els['si-link-code'] ? els['si-link-code'].value : null;
  calls.push({ url, opts, fieldAtCall: field, field2AtCall: field2 });
  const r = (cfg.responses || [])[n++] || cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', 'setTimeout', src)(document, window, fetch, { log() {}, error() {}, warn() {} }, (f) => { f(); });
(async () => {
  let prevented = 0;
  for (const a of (cfg.actions || [])) {
    const e = els[a.id];
    if (e && e.handlers[a.event]) { e.handlers[a.event]({ preventDefault() { prevented++; } }); }
    await new Promise(r => setTimeout(r, 30));
  }
  const text = {}, hidden = {}, value = {};
  Object.keys(els).forEach(id => { text[id] = els[id].textContent; hidden[id] = els[id].hidden; value[id] = els[id].value; });
  console.log(JSON.stringify({ calls, assigns, reloads, prevented, text, hidden, value }));
})();
`

type sgRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
		FieldAtCall, Field2AtCall *string
	}
	Assigns   []string
	Reloads   int
	Prevented int
	Text      map[string]string
	Hidden    map[string]bool
	Value     map[string]string
}

func runSignin(t *testing.T, cfg map[string]any) sgRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the sign-in script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(signinHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptSignin, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r sgRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

type jm = map[string]any

const goodCode = "0123456789abcdef0123"
const goodTicket = "0123456789abcdef0123456789abcdef"

func sgEls(step string, extra jm) jm {
	e := jm{"si-result": jm{}, "si-form": jm{"attrs": jm{"data-step": step}}, "si-go": jm{}, "si-code": jm{"value": " " + strings.ToUpper(goodCode) + " "}}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

func TestSigninTestSendsOneEmptyPostAndGoesToTheProviderWithTheTicketOnly(t *testing.T) {
	r := runSignin(t, jm{"elements": sgEls("test", nil), "response": jm{"status": 200, "body": `{"ticket":"` + goodTicket + `"}`}, "actions": []jm{{"id": "si-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Prevented != 1 || r.Reloads != 0 {
		t.Fatalf("%+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/login/test" || c.Opts.Method != "POST" || c.Opts.Body != "{}" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" || len(c.Opts.Headers) != 2 || c.Opts.Headers["X-Cirak-Console-Action"] != "1" || c.Opts.Headers["Content-Type"] != "application/json" {
		t.Errorf("request %+v", c)
	}
	if len(r.Assigns) != 1 || r.Assigns[0] != "/login/oidc/test?ticket="+goodTicket {
		t.Errorf("went to %v", r.Assigns)
	}
	if r.Hidden["si-go"] {
		t.Error("the button was not shown")
	}
}

func TestSigninATicketOfAnotherShapeIsNotFollowed(t *testing.T) {
	for _, body := range []string{`{"ticket":"../../x"}`, `{"ticket":"` + goodTicket + `&x=1"}`, `{"ticket":123}`, `{}`, `not json`, `{"ticket":"` + strings.ToUpper(goodTicket) + `"}`} {
		r := runSignin(t, jm{"elements": sgEls("test", nil), "response": jm{"status": 200, "body": body}, "actions": []jm{{"id": "si-form", "event": "submit"}}})
		if len(r.Assigns) != 0 || !strings.Contains(r.Text["si-result"], "no ticket") {
			t.Errorf("%q: %v %q", body, r.Assigns, r.Text["si-result"])
		}
	}
}

func TestSigninOnSendsTheCodeOnceClearsTheFieldAndNeverShowsIt(t *testing.T) {
	r := runSignin(t, jm{"elements": sgEls("on", nil), "actions": []jm{{"id": "si-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Reloads != 1 || r.Calls[0].URL != "/login/on" || r.Calls[0].Opts.Body != `{"code":"`+goodCode+`"}` {
		t.Fatalf("%+v", r)
	}
	if r.Calls[0].FieldAtCall == nil || *r.Calls[0].FieldAtCall != "" || r.Value["si-code"] != "" || strings.Contains(r.Text["si-result"], goodCode) {
		t.Errorf("the code stayed in the field or was shown: %+v %q", r.Calls[0].FieldAtCall, r.Text["si-result"])
	}
	for _, bad := range []string{"", "xyz", goodCode[:19], goodCode + "0", "0123456789abcdef012g"} {
		r := runSignin(t, jm{"elements": sgEls("on", jm{"si-code": jm{"value": bad}}), "actions": []jm{{"id": "si-form", "event": "submit"}}})
		if len(r.Calls) != 0 || !strings.Contains(r.Text["si-result"], "Nothing was changed") {
			t.Errorf("%q: %+v", bad, r)
		}
	}
}

func TestSigninOffLinkConfirmAndUnlinkEachSendOnePost(t *testing.T) {
	r := runSignin(t, jm{"elements": sgEls("off", nil), "actions": []jm{{"id": "si-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/login/off" || r.Calls[0].Opts.Body != "{}" || r.Reloads != 1 {
		t.Errorf("off %+v", r)
	}
	r = runSignin(t, jm{"elements": jm{"si-result": jm{}, "si-link-form": jm{}, "si-link-go": jm{}, "si-link-code": jm{"value": goodCode}}, "response": jm{"status": 200, "body": `{"ticket":"` + goodTicket + `"}`}, "actions": []jm{{"id": "si-link-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/login/link" || r.Calls[0].Opts.Body != `{"code":"`+goodCode+`"}` || len(r.Assigns) != 1 || r.Assigns[0] != "/login/oidc/link?ticket="+goodTicket || r.Calls[0].Field2AtCall == nil || *r.Calls[0].Field2AtCall != "" {
		t.Errorf("link %+v", r)
	}
	r = runSignin(t, jm{"elements": jm{"si-result": jm{}, "si-confirm-form": jm{}, "si-confirm-go": jm{}}, "actions": []jm{{"id": "si-confirm-form", "event": "submit"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/login/link/confirm" || r.Calls[0].Opts.Body != "{}" || r.Reloads != 1 {
		t.Errorf("confirm %+v", r)
	}
	u := jm{"si-result": jm{}, "si-unlink-0": jm{"attrs": jm{"data-hash": "0123456789ab"}}, "si-unlink-1": jm{"attrs": jm{"data-hash": "../../etc/pas"}}}
	r = runSignin(t, jm{"elements": u, "actions": []jm{{"id": "si-unlink-0", "event": "click"}}})
	if len(r.Calls) != 0 || r.Hidden["si-unlink-0"] {
		t.Errorf("one click must only arm it: %+v", r)
	}
	r = runSignin(t, jm{"elements": u, "actions": []jm{{"id": "si-unlink-0", "event": "click"}, {"id": "si-unlink-0", "event": "click"}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/login/unlink/0123456789ab" || r.Calls[0].Opts.Body != "{}" || r.Reloads != 1 {
		t.Errorf("unlink %+v", r)
	}
	if !strings.Contains(r.Text["si-result"], "every sign-in made through it has ended") { // NITS-26 (#2259 P3-5): the answer says what the unlink cost
		t.Errorf("the unlink answer does not say that the sign-ins ended: %q", r.Text["si-result"])
	}
	if !r.Hidden["si-unlink-1"] {
		t.Error("a button with a bad hash was shown")
	}
}

func TestSigninRefusalsAreSaidInPlainWordsAndNothingIsReloaded(t *testing.T) {
	for reason, want := range map[string]string{"stepup": "GitHub sign-in", "login_no_code": "wrong, used or older", "login_not_tested": "Test it first", "login_last_way_in": "no way in", "no_pending_link": "no link to confirm", "login_link_full": "most that can be linked"} {
		r := runSignin(t, jm{"elements": sgEls("on", nil), "response": jm{"status": 409, "body": `{"error_code":"CONFLICT","reason":"` + reason + `"}`}, "actions": []jm{{"id": "si-form", "event": "submit"}}})
		if r.Reloads != 0 || len(r.Assigns) != 0 || !strings.Contains(r.Text["si-result"], want) || !strings.Contains(r.Text["si-result"], "Nothing was changed") {
			t.Errorf("%s: %q", reason, r.Text["si-result"])
		}
	}
	r := runSignin(t, jm{"elements": sgEls("off", nil), "response": jm{"status": 502, "body": ""}, "actions": []jm{{"id": "si-form", "event": "submit"}}})
	if !strings.Contains(r.Text["si-result"], "cannot reach the Bridge") || r.Reloads != 0 {
		t.Errorf("%q", r.Text["si-result"])
	}
	r = runSignin(t, jm{"elements": sgEls("off", nil), "response": jm{"network": true}, "actions": []jm{{"id": "si-form", "event": "submit"}}})
	if !strings.Contains(r.Text["si-result"], "did not answer") {
		t.Errorf("%q", r.Text["si-result"])
	}
	r = runSignin(t, jm{"elements": jm{}, "actions": nil})
	if len(r.Calls) != 0 {
		t.Error("a page without the result element did something")
	}
}

func TestSigninScriptWritesOnlyTextContentAndHasItsOwnCap(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptSignin)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacent", "document.write", "eval(", "new Function", "localStorage", "sessionStorage", "document.cookie", "XMLHttpRequest", "location.href", "location.replace"} {
		if strings.Contains(s, bad) {
			t.Errorf("the script uses %q", bad)
		}
	}
	if len(s) > scriptCap(scriptSignin) || strings.Count(s, "fetch(") != 1 {
		t.Errorf("%d bytes, %d fetch calls", len(s), strings.Count(s, "fetch("))
	}
}

// The pages of the Sign-in page in the states a person meets it in are golden files of their own (the shell pages' goldens say every page loads the core script, which this page, like the other form
// pages, does not). Rewrite them with: go test ./internal/dashboard -run TestSigninGolden -update-golden
func signinGoldenPages(t *testing.T) map[string]string {
	t.Helper()
	page := func(f fakeSignin) string {
		_, b, _ := v2Get(t, NewHandlerOptions(NullSource{}, nil, Options{Now: func() time.Time { return v2Now }, Signin: f}), "/signin")
		return b
	}
	return map[string]string{
		"signin-missing": page(fakeSignin{inMenu: true, m: LoginPageModel{Mode: "proxy", Missing: []string{"console.login", "console.login_providers", "console.login_state_file", "console.hosts"}}}),
		"signin-draft":   page(base(nil)),
		"signin-tested-linked": page(base(func(m *LoginPageModel) {
			m.State = "tested"
			m.TestGood = true
			m.TestAgeSeconds = 125
			m.Linked = []string{"0123456789ab"}
		})),
		"signin-setup": page(base(func(m *LoginPageModel) { m.Setup, m.State, m.SettingsOn, m.Issuer = true, "", true, "" })),
		"signin-settings": page(base(func(m *LoginPageModel) {
			m.SettingsOn, m.HasSettings, m.ClientID = true, true, "cirak-console"
		})),
		"signin-two-sources":  page(base(func(m *LoginPageModel) { m.TwoSources, m.Problem, m.State, m.Issuer = true, true, "", "" })),
		"signin-on-no-socket": page(base(func(m *LoginPageModel) { m.State = "on"; m.SignIn = true; m.SocketOn = false })),
	}
}

func TestSigninGolden(t *testing.T) {
	dir := filepath.Join("testdata", "golden-signin")
	pages := signinGoldenPages(t)
	if *updateGolden {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range pages {
			if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	for name, body := range pages {
		want, err := os.ReadFile(filepath.Join(dir, name+".html"))
		if err != nil {
			t.Fatalf("%s: %v (run with -update-golden)", name, err)
		}
		if string(want) != body {
			t.Errorf("%s differs from its golden file (run with -update-golden if the change is meant)", name)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != len(pages) {
		t.Errorf("%d golden files for %d pages", len(entries), len(pages))
	}
}

// LOGIN-L2b-3 (task #2262, D161 item 1): the settings card of the Sign-in page.

func TestSigninSettingsFormAppearsOnlyWhereTheConsoleWritesTheSettingsAndHasNoSecretValue(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.SettingsOn = true; m.HasSettings = true; m.ClientID = "cirak-console" }))
	for _, w := range []string{`id="si-settings"`, `id="si-settings-form"`, `id="si-issuer"`, `id="si-client"`, `id="si-secret"`, `type="password"`, `autocomplete="new-password"`, `id="si-sub"`, `id="si-set-code"`, "cirak console login code", "restart the console", "no redirect", "(leave empty to keep the one that is kept; a changed issuer needs a new one)", "<code>cirak-console</code>", "dashboard-signin.js"} {
		if !strings.Contains(b, w) {
			t.Errorf("lacks %q", w)
		}
	}
	if strings.Contains(b, `id="si-secret" type="password" autocomplete="new-password" spellcheck="false" maxlength="256" class="input" value`) || strings.Contains(b, ` value=`) {
		t.Error("an input has a value: the secret is write-only")
	}
	for name, mod := range map[string]func(*LoginPageModel){
		"a key source":    func(m *LoginPageModel) { m.SettingsOn = false },
		"no socket":       func(m *LoginPageModel) { m.SettingsOn = true; m.SocketOn = false },
		"a state problem": func(m *LoginPageModel) { m.SettingsOn = true; m.Problem = true },
	} {
		_, b := signinGet(t, base(mod))
		if strings.Contains(b, `id="si-settings"`) || strings.Contains(b, "si-secret") {
			t.Errorf("%s: the form is there", name)
		}
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.SettingsOn = true }))
	if strings.Contains(b, "leave empty") {
		t.Error("the first setup offers to keep a secret that does not exist")
	}
}

func TestSigninSetupAndTwoSourcesSayWhatToDo(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.Setup, m.State, m.SettingsOn, m.Issuer = true, "", true, "" }))
	if !strings.Contains(b, "No provider is set up yet") || strings.Contains(b, "saved but not tested") || !strings.Contains(b, `id="si-settings-form"`) || strings.Contains(b, `id="si-form"`) {
		t.Errorf("setup:\n%s", b)
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.TwoSources, m.Problem, m.State = true, true, "" }))
	if !strings.Contains(b, "Two places name the sign-in provider") || !strings.Contains(b, "console.login_providers") || !strings.Contains(b, "console.login_settings_file") || strings.Contains(b, "<form") {
		t.Errorf("two sources:\n%s", b)
	}
}

func TestSigninScriptClearsTheSecretAndTheCodeBeforeItSendsAndKeepsThemOutOfTheDocument(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("assets", "dashboard-signin.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	i := strings.Index(js, "si-settings-form")
	if i < 0 {
		t.Fatal("no settings handler")
	}
	h := js[i:]
	clr := strings.Index(h, "clear('si-secret')")
	snd := strings.Index(h, "post('/login/settings'")
	if clr < 0 || snd < 0 || clr > snd || !strings.Contains(h[:snd], "clear('si-set-code')") {
		t.Errorf("the secret and the code are cleared after the send, or not at all (%d, %d)", clr, snd)
	}
	for _, bad := range []string{"innerHTML", "document.write", "localStorage", "sessionStorage", "console.log(", "eval(", "location.href", "client_secret'] ="} {
		if strings.Contains(js, bad) {
			t.Errorf("the script has %q", bad)
		}
	}
	if len(b) > scriptCap(scriptSignin) {
		t.Errorf("%d bytes", len(b))
	}
}

// NITS-26 (review #2260 P3-1): after a reset (`Forced`) the page offers no link form even if the source says there is room: a link needs a provider that is not reset.
func TestSigninOffersNoLinkFormAfterAReset(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.Linked = []string{"0123456789ab"}; m.LinkRoom = true; m.Forced = true }))
	if strings.Contains(b, `action="/login/link"`) || strings.Contains(b, `si-confirm-form`) {
		t.Error("a link form although a reset is in force")
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.Linked = []string{"0123456789ab"}; m.LinkRoom = true }))
	if !strings.Contains(b, `action="/login/link"`) {
		t.Error("the control: no link form without a reset")
	}
}

// NITS-26 (reviews #2259 P3-5, #2260 P3-4, #2247 P3-1): the page says, where there is an Unlink button, that unlinking ends every sign-in made through the provider, and, at the link form,
// that it is done from the console's login host. The sentence about unlinking is not there when there is no button.
func TestSigninSaysWhatUnlinkingAndLinkingFromAnotherHostCost(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.Linked = []string{"0123456789ab"}; m.LinkRoom = true }))
	for _, w := range []string{"every sign-in made through it ends at once, yours included", "needs a new test and a new code", "from the console&#39;s login host (the first of its hosts)", "the code is spent for nothing"} {
		if !strings.Contains(b, w) {
			t.Errorf("the page does not say %q", w)
		}
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.SocketOn = false; m.Linked = []string{"0123456789ab"} }))
	if strings.Contains(b, "every sign-in made through it ends") {
		t.Error("the unlink sentence is on a page with no unlink button")
	}
}

// FIX-2269 (review #2271 P2-1, #2272 P3-2): the page says provider_address, and says what to change.
func TestSigninNamesTheProviderAddressReasonOnlyWhenThereIsOne(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) { m.Reason = "provider_address" }))
	for _, w := range []string{`id="si-reason"`, "provider_address", "console.login_allow_private_issuer", "public address"} {
		if !strings.Contains(b, w) {
			t.Errorf("lacks %q", w)
		}
	}
	_, b = signinGet(t, base(nil))
	if strings.Contains(b, "si-reason") || strings.Contains(b, "provider_address") {
		t.Error("a reason without one")
	}
}

// LOGIN-KEYCLOAK (task #2296): the page gives the redirect address to register and says where the subject is.
func TestSigninGivesTheRedirectAddressAndSaysWhereToFindTheSubject(t *testing.T) {
	_, b := signinGet(t, base(func(m *LoginPageModel) {
		m.RedirectURI = "https://console.example.test/login/oidc/callback"
		m.SettingsOn = true
	}))
	for _, w := range []string{`id="si-redirect"`, "https://console.example.test/login/oidc/callback", "Redirect address to register at the provider", "your user&#39;s ID there, not the e-mail", "Users, your user, ID"} {
		if !strings.Contains(b, w) {
			t.Errorf("lacks %q", w)
		}
	}
	_, b = signinGet(t, base(func(m *LoginPageModel) { m.RedirectURI = "" }))
	if strings.Contains(b, "si-redirect") {
		t.Error("an address without a host")
	}
}
