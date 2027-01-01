package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A2 HP1/HP4, D90, D94 (task #1529): the profile pages carry the forms and their one script. The pages hold no secret value; the script sends a value only
// in the body of its one POST and clears the field at once; a stale version is a 409 with a "reload" message; a deployment the Bridge refuses shows the forms
// disabled with the reason and loads no script.

const pfFormCanary = "CANARY-pf-form-value-7c1d"

func TestTheProfilePageCarriesTheFormsAndItsScript(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/default").Body.String()
	for _, want := range []string{
		`<form id="pf-fields" data-profile="default" data-version="4"`, `id="pf-description" name="description" maxlength="200" value="the default"`,
		`id="pf-model" name="model" maxlength="64" value="claude-opus-5-5"`, `id="pf-git-name" name="git_name" maxlength="100" value="Cirak Worker"`,
		`id="pf-git-email" name="git_email" type="email" maxlength="100" value="w@users.noreply.github.com"`,
		`<form id="pf-secret" data-profile="default" data-secrets="github_token claude_oauth_token old_key no_expiry far"`,
		`id="pf-svalue" name="value" type="password" autocomplete="new-password"`, `id="pf-sexp" name="expires" type="date"`,
		`<button class="btn btn--danger" type="button" data-delete="github_token" aria-label="Delete the secret github_token" hidden>Delete</button>`, `id="pf-result" role="status"`,
		`<script src="/dashboard-profiles.js"></script>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{"read-only in this build", " disabled", " style=", " onclick=", " onsubmit=", "javascript:", "0a1b2c3d\""} {
		if strings.Contains(body, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
}

func TestADeploymentTheBridgeRefusesShowsTheFormsDisabledWithTheReason(t *testing.T) {
	for word, sentence := range map[string]string{"same_user": "the same user as the Bridge", "owner_unknown": "could not be determined"} {
		m := pfModel()
		m.Blocked = word
		for _, target := range []string{"/profiles/default", "/profiles"} {
			body := pfGet(t, &fakeProfiles{model: m}, target).Body.String()
			if !strings.Contains(body, "Changes from the console are off in this deployment") || !strings.Contains(body, sentence) {
				t.Errorf("%s %s: the reason is missing", word, target)
			}
			if strings.Contains(body, "dashboard-profiles.js") || strings.Contains(body, " hidden>Delete") {
				t.Errorf("%s %s: a disabled page loads the script or offers a control", word, target)
			}
			if forms, off := strings.Count(body, "<fieldset"), strings.Count(body, "<fieldset disabled>"); forms == 0 || off != forms {
				t.Errorf("%s %s: %d of %d forms disabled", word, target, off, forms)
			}
		}
	}
}

func TestTheProfileListOffersToCreateAProfile(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles").Body.String()
	for _, want := range []string{`<form id="pf-create" data-version="0"`, `id="pf-name" name="name" maxlength="32" pattern="[a-z0-9-]{1,32}" required`, `<script src="/dashboard-profiles.js"></script>`, `id="pf-result" role="status"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
}

func TestTheProfileScriptIsServedAndInTheTable(t *testing.T) {
	found := false
	for _, n := range allScripts {
		found = found || n == "dashboard-profiles.js"
	}
	if !found {
		t.Fatal("dashboard-profiles.js is not in the script table")
	}
	rec := pfGet(t, &fakeProfiles{model: pfModel()}, "/dashboard-profiles.js")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Errorf("%d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// D94 (2026-12-22): the sum of the page scripts is 40 KiB (40 960 bytes), still pinned.
func TestD94TheScriptSumIs40KiB(t *testing.T) {
	if got := scriptCapFailures(map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, "dashboard-detail.js": 8192}); len(got) != 0 {
		t.Errorf("40 960 bytes: %v", got)
	}
	if got := scriptCapFailures(map[string]int{"dashboard.js": 16384, "dashboard-list.js": 16384, "dashboard-detail.js": 8193}); len(got) != 1 {
		t.Errorf("40 961 bytes: %v", got)
	}
}

// ---- the script, run unmodified in node with a fake DOM ----

const pfNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [], timers = [], asked = []; let reloads = 0;
function el(id, attrs, value) {
  return { id, attrs: attrs || {}, value: value === undefined ? '' : value, hidden: !!(attrs && attrs.hidden), disabled: false, textContent: '', handlers: {}, selectionStart: 0, selectionEnd: 0,
    setRangeText(t, s0, e0) { this.value = this.value.slice(0, s0) + t + this.value.slice(e0); },
    hasAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n); },
    getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
const els = {};
for (const id of Object.keys(cfg.els)) { els[id] = el(id, cfg.els[id].attrs, cfg.els[id].value); }
for (const id of Object.keys(cfg.caret || {})) { els[id].selectionStart = els[id].selectionEnd = cfg.caret[id]; }
const dels = (cfg.deletes || []).map(n => el('del-' + n, { 'data-delete': n, hidden: true }));
const document = { getElementById(id) { return els[id] || null; }, querySelectorAll(sel) { return sel === 'button[data-delete]' ? dels : []; } };
const window = { location: { reload() { reloads++; } }, cirakAsk(btn, q, yes, said, o, go) { asked.push(q + ' | ' + yes); if (cfg.confirm !== false) { go(); } else { o.textContent = said; } }, setTimeout(f, ms) { timers.push(ms); if (cfg.fireTimers) { f(); } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  if (cfg.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: cfg.status < 300, status: cfg.status, text() { return Promise.resolve(cfg.body); } });
}
const logged = [];
const console2 = { log(...a) { logged.push(a.join(' ')); }, error(...a) { logged.push(a.join(' ')); }, warn(...a) { logged.push(a.join(' ')); } };
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, console2);
(async () => {
  const ev = { prevented: false, preventDefault() { this.prevented = true; } };
  const t = cfg.target ? (cfg.target.startsWith('del-') ? dels.find(d => d.id === cfg.target) : els[cfg.target]) : null;
  const h = t && t.handlers[cfg.event || 'submit'];
  if (h) { h(ev); }
  await new Promise(r => setTimeout(r, 20));
  const snap = {};
  for (const id of Object.keys(els)) { snap[id] = { value: els[id].value, text: els[id].textContent, hidden: els[id].hidden, disabled: els[id].disabled }; }
  for (const d of dels) { snap[d.id] = { value: '', text: '', hidden: d.hidden, disabled: d.disabled }; }
  console.log(JSON.stringify({ calls, timers, asked, reloads, prevented: ev.prevented, handled: !!h, els: snap, logged }));
})();
`

type pfRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Reloads            int
	Asked              []string
	Timers             []int
	Prevented, Handled bool
	Els                map[string]struct {
		Value, Text      string
		Hidden, Disabled bool
	}
	Logged []string
	raw    string
}

func runProfileScript(t *testing.T, cfg map[string]any) pfRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the profile script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(pfNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/dashboard-profiles.js", string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r pfRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	r.raw = string(out)
	return r
}

type pfEl struct {
	Attrs map[string]any `json:"attrs,omitempty"`
	Value string         `json:"value"`
}

func fieldsEls(form string, attrs map[string]any) map[string]pfEl {
	return map[string]pfEl{form: {Attrs: attrs}, form + "-go": {Attrs: map[string]any{"hidden": true}}, "pf-result": {}, "pf-name": {Value: "work2"},
		"pf-description": {Value: "d"}, "pf-model": {Value: "claude-opus-5-5"}, "pf-git-name": {Value: "N"}, "pf-git-email": {Value: "n@e.example"}}
}

func secretEls(name, value, exp string) map[string]pfEl {
	return map[string]pfEl{"pf-secret": {Attrs: map[string]any{"data-profile": "default", "data-secrets": "github_token old_key"}}, "pf-secret-go": {Attrs: map[string]any{"hidden": true}},
		"pf-result": {}, "pf-sname": {Value: name}, "pf-svalue": {Value: value}, "pf-sexp": {Value: exp}}
}

func pinnedPost(t *testing.T, r pfRun, url, body string) {
	t.Helper()
	if len(r.Calls) != 1 {
		t.Fatalf("%d calls: %s", len(r.Calls), r.raw)
	}
	c := r.Calls[0]
	if c.URL != url || c.Opts.Method != "POST" || c.Opts.Body != body || c.Opts.Headers["X-Cirak-Console-Action"] != "1" || c.Opts.Headers["Content-Type"] != "application/json" ||
		c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("request %+v, want %s %s", c, url, body)
	}
}

func TestTheProfileScriptSavesTheFieldsWithTheVersion(t *testing.T) {
	r := runProfileScript(t, map[string]any{"els": fieldsEls("pf-fields", map[string]any{"data-profile": "default", "data-version": "4"}), "target": "pf-fields", "status": 200, "body": `{"version":5}`})
	pinnedPost(t, r, "/profiles/default", `{"version":4,"description":"d","model":"claude-opus-5-5","git_name":"N","git_email":"n@e.example"}`)
	if !r.Prevented || r.Reloads != 1 || r.Els["pf-fields-go"].Hidden {
		t.Errorf("run %s", r.raw)
	}
}

func TestTheProfileScriptCreatesAProfileWithVersionZero(t *testing.T) {
	r := runProfileScript(t, map[string]any{"els": fieldsEls("pf-create", map[string]any{"data-version": "0"}), "target": "pf-create", "status": 200, "body": `{"version":1}`})
	pinnedPost(t, r, "/profiles/work2", `{"version":0,"description":"d","model":"claude-opus-5-5","git_name":"N","git_email":"n@e.example"}`)
	for _, bad := range []string{"Work", "a/b", "", "a.b", strings.Repeat("a", 33)} {
		els := fieldsEls("pf-create", map[string]any{"data-version": "0"})
		els["pf-name"] = pfEl{Value: bad}
		if r := runProfileScript(t, map[string]any{"els": els, "target": "pf-create", "status": 200, "body": `{}`}); len(r.Calls) != 0 || r.Els["pf-result"].Text == "" {
			t.Errorf("name %q: %s", bad, r.raw)
		}
	}
}

func TestAStaleVersionSaysReloadAndSavesNothing(t *testing.T) {
	r := runProfileScript(t, map[string]any{"els": fieldsEls("pf-fields", map[string]any{"data-profile": "default", "data-version": "4"}), "target": "pf-fields", "status": 409, "body": `{"error_code":"CONFLICT","reason":"stale"}`})
	if len(r.Calls) != 1 || r.Reloads != 0 || !strings.Contains(r.Els["pf-result"].Text, "Reload the page") || r.Els["pf-fields-go"].Disabled {
		t.Errorf("run %s", r.raw)
	}
}

func TestASecretValueIsSentOnlyInTheBodyAndClearedAtOnce(t *testing.T) {
	for _, status := range []int{200, 409, 400, 500, 0} {
		cfg := map[string]any{"els": secretEls("claude_key", pfFormCanary, "2027-03-04"), "target": "pf-secret", "status": status, "body": `{"error_code":"X","reason":"value"}`}
		if status == 0 {
			cfg["network"] = true
		}
		r := runProfileScript(t, cfg)
		pinnedPost(t, r, "/profiles/default/secrets/claude_key", `{"action":"set","value":"`+pfFormCanary+`","expires":"2027-03-04"}`)
		if r.Els["pf-svalue"].Value != "" {
			t.Errorf("%d: the value stays in the field", status)
		}
		snap, _ := json.Marshal(struct {
			E any
			L []string
			U string
		}{r.Els, r.Logged, r.Calls[0].URL})
		if strings.Contains(string(snap), pfFormCanary) {
			t.Errorf("%d: the value is outside the request body: %s", status, snap)
		}
	}
	// an existing name is a replace; no expiry is no key
	r := runProfileScript(t, map[string]any{"els": secretEls("github_token", "v2", ""), "target": "pf-secret", "status": 200, "body": `{}`})
	pinnedPost(t, r, "/profiles/default/secrets/github_token", `{"action":"replace","value":"v2"}`)
}

func TestABadSecretFormSendsNothingAndClearsTheValue(t *testing.T) {
	for name, c := range map[string][3]string{"bad name": {"Key", "v", ""}, "hex run": {"k0123456789abcdef", "v", ""}, "no value": {"k", "", ""}, "space in value": {"k", "a b", ""}, "bad date": {"k", "v", "2027-3-4"}} {
		r := runProfileScript(t, map[string]any{"els": secretEls(c[0], c[1], c[2]), "target": "pf-secret", "status": 200, "body": `{}`})
		if len(r.Calls) != 0 || r.Els["pf-result"].Text == "" || r.Els["pf-svalue"].Value != "" {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
}

func TestDeletingASecretAsksFirst(t *testing.T) {
	els := map[string]pfEl{"pf-secret": {Attrs: map[string]any{"data-profile": "default", "data-secrets": "github_token"}}, "pf-result": {}}
	r := runProfileScript(t, map[string]any{"els": els, "deletes": []string{"github_token"}, "target": "del-github_token", "event": "click", "status": 200, "body": `{}`})
	pinnedPost(t, r, "/profiles/default/secrets/github_token", `{"action":"delete"}`)
	if r.Els["del-github_token"].Hidden || r.Reloads != 1 {
		t.Errorf("run %s", r.raw)
	}
	r = runProfileScript(t, map[string]any{"els": els, "deletes": []string{"github_token"}, "target": "del-github_token", "event": "click", "confirm": false, "status": 200, "body": `{}`})
	if len(r.Calls) != 0 || len(r.Asked) != 1 || r.Asked[0] != "Delete the secret github_token of profile default? | Delete" || r.Els["pf-result"].Text != "The secret github_token was not deleted." {
		t.Errorf("a declined delete was sent, or did not say so: %s", r.raw)
	}
}

func TestARefusalOfTheDeploymentIsSaid(t *testing.T) {
	r := runProfileScript(t, map[string]any{"els": fieldsEls("pf-fields", map[string]any{"data-profile": "default", "data-version": "4"}), "target": "pf-fields", "status": 403, "body": `{"error_code":"FORBIDDEN","reason":"same_user"}`})
	if !strings.Contains(r.Els["pf-result"].Text, "off in this deployment") || r.Reloads != 0 {
		t.Errorf("run %s", r.raw)
	}
	r = runProfileScript(t, map[string]any{"els": fieldsEls("pf-fields", map[string]any{"data-profile": "default", "data-version": "4"}), "target": "pf-fields", "status": 403, "body": `{"error_code":"FORBIDDEN","reason":"csrf"}`})
	if !strings.Contains(r.Els["pf-result"].Text, "Refused (403)") {
		t.Errorf("run %s", r.raw)
	}
}

var _ = httptest.NewRecorder
var _ = http.MethodGet

// The profile forms' script is the second writing script of the dashboard: one fetch, POST only, the gate's header, the two profile templates and nothing else.
func TestTheProfileScriptIsOnePinnedPostSite(t *testing.T) {
	raw, err := os.ReadFile("assets/" + scriptProfiles)
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Errorf("%d fetch calls", n)
	}
	for _, want := range []string{"method: 'POST'", "'X-Cirak-Console-Action': '1'", "'Content-Type': 'application/json'", "credentials: 'same-origin'", "redirect: 'error'",
		"'/profiles/' + p", "'/profiles/' + prof + '/secrets/' + n", "'/profiles/' + op + '/opencode'", "field.value = ''"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	for _, bad := range []string{"innerHTML", "document.write", "eval(", "localStorage", "sessionStorage", "http:", "https:", "location.href", "location.assign", "window.open",
		"sendBeacon", "WebSocket", "EventSource", "XMLHttpRequest", "console.log", "console.error", "console.warn", "history.", "URLSearchParams"} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	if m := regexp.MustCompile(`\?[a-z_]+=`).FindString(js); m != "" {
		t.Errorf("the script builds a query string: %q", m)
	}
	// and only the profile pages load it
	for target, body := range goldenPages(t) {
		if strings.Contains(body, scriptProfiles) {
			t.Errorf("%s loads the profile script", target)
		}
	}
}

// ---- task #1545: the OpenCode body editor on the profile page ----

const ocEditorCanary = "sk-CANARY-1545-editor-literal-key-NEVER-SHOWN"

func ocEls(text string) map[string]pfEl {
	return map[string]pfEl{"pf-oc": {Attrs: map[string]any{"data-profile": "default", "data-version": "4"}}, "pf-ocbody": {Value: text}, "pf-ocmsg": {}, "pf-result": {},
		"pf-oc-go": {Attrs: map[string]any{"hidden": true}}, "pf-occlear": {Attrs: map[string]any{"hidden": true}}, "pf-ocins": {Attrs: map[string]any{"hidden": true}}, "pf-ocref": {Value: "acme_key"}}
}

const ocGoodBody = `{"provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"}},"models":{"m":{}}}}}`

func TestTheProfilePageCarriesTheOpenCodeEditorAndOffersTheSecretNames(t *testing.T) {
	m := pfModel()
	m.Profiles[0].OpenCode = "{\n  \"agent\": {\n    \"a\": {\n      \"description\": \"</textarea><script>alert(1)</script>\"\n    }\n  }\n}\n"
	body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
	card := body[strings.Index(body, `id="pf-opencode"`):]
	card = card[:strings.Index(card, "</form>")]
	for _, want := range []string{`<form id="pf-oc" data-profile="default" data-version="4"`, `<legend>Edit the OpenCode body</legend>`, `<label for="pf-ocbody">`, `<textarea id="pf-ocbody"`,
		`aria-describedby="pf-ocmsg pf-ochint"`, `&lt;/textarea&gt;&lt;script&gt;`, `<label for="pf-ocref">`, `<select id="pf-ocref"`, `<option>github_token</option>`, `<option>old_key</option>`,
		`type="button" id="pf-ocins" hidden`, `type="submit" id="pf-oc-go" hidden`, `type="button" id="pf-occlear" hidden`, `id="pf-ocmsg" aria-live="polite"`} {
		if !strings.Contains(card, want) {
			t.Errorf("the editor lacks %q", want)
		}
	}
	for _, bad := range []string{"<script>alert", "<pre", " style=", " onclick=", " onsubmit=", "<option>claude_oauth_token", "<option>claude_credentials"} {
		if strings.Contains(card, bad) {
			t.Errorf("the editor holds %q", bad)
		}
	}
	if strings.Count(body, `role="status"`) != 1 {
		t.Errorf("%d status regions, want one", strings.Count(body, `role="status"`))
	}
	// no body: the field is empty and says so; the page still holds no secret value
	body = pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/work").Body.String()
	if !strings.Contains(body, `<textarea id="pf-ocbody"`) || strings.Contains(body, "0a1b2c3d\"") {
		t.Error("the empty editor")
	}
}

func TestADeploymentTheBridgeRefusesShowsTheOpenCodeEditorDisabled(t *testing.T) {
	m := pfModel()
	m.Blocked = "same_user"
	body := pfGet(t, &fakeProfiles{model: m}, "/profiles/default").Body.String()
	i := strings.Index(body, `<form id="pf-oc"`)
	if i < 0 || !strings.Contains(body[i:i+220], "<fieldset disabled>") || strings.Contains(body, "dashboard-profiles.js") || strings.Contains(body[i:], "pf-ocins\" hidden") {
		t.Errorf("the editor of a refused deployment: %.200s", body[max(i, 0):])
	}
}

func TestTheEditorSavesTheBodyWithTheVersionAsItsParse(t *testing.T) {
	r := runProfileScript(t, map[string]any{"els": ocEls(" \n" + ocGoodBody + "\n"), "target": "pf-oc", "status": 200, "body": `{"version":5}`})
	pinnedPost(t, r, "/profiles/default/opencode", `{"version":4,"body":`+ocGoodBody+`}`)
	if !r.Prevented || r.Reloads != 1 {
		t.Errorf("run %s", r.raw)
	}
	// an empty field clears the body
	r = runProfileScript(t, map[string]any{"els": ocEls("  "), "target": "pf-oc", "status": 200, "body": `{"version":5}`})
	pinnedPost(t, r, "/profiles/default/opencode", `{"version":4,"body":null}`)
	// the clear button asks first and sends null; declining sends nothing
	r = runProfileScript(t, map[string]any{"els": ocEls(ocGoodBody), "target": "pf-occlear", "event": "click", "status": 200, "body": `{}`})
	pinnedPost(t, r, "/profiles/default/opencode", `{"version":4,"body":null}`)
	r = runProfileScript(t, map[string]any{"els": ocEls(ocGoodBody), "target": "pf-occlear", "event": "click", "confirm": false, "status": 200, "body": `{}`})
	if len(r.Calls) != 0 || len(r.Asked) != 1 || r.Asked[0] != "Clear the OpenCode body of profile default? | Clear" || r.Els["pf-ocmsg"].Text != "The OpenCode body was not cleared." {
		t.Errorf("a declined clear sent a request, or did not say so: %s", r.raw)
	}
	// a body that is not JSON sends nothing and says so next to the field
	r = runProfileScript(t, map[string]any{"els": ocEls(`{"model": `), "target": "pf-oc", "status": 200, "body": `{}`})
	if len(r.Calls) != 0 || !strings.Contains(r.Els["pf-ocmsg"].Text, "not valid JSON") || r.Els["pf-ocbody"].Value != `{"model": ` {
		t.Errorf("run %s", r.raw)
	}
}

func TestALiteralKeyIsRefusedBeforeAnyRequestAndRemovedFromTheField(t *testing.T) {
	// task #1568 (review #1564 P3-1, P3-2): the guard checks the PARSED body, so every spelling of the key that parses to apiKey is caught, and the literal is removed
	// from the field structurally, whatever it holds (a quote, a backslash, a number), and the request body is the re-serialised parse, never the typed text.
	for name, text := range map[string]string{
		"plain":            `{"provider":{"acme":{"options":{"apiKey":"` + ocEditorCanary + `"}}}}`,
		"spaced":           "{\"provider\":{\"acme\":{\"options\":{\"apiKey\" :\n \"" + ocEditorCanary + "\"}}}}",
		"escaped key":      `{"provider":{"acme":{"options":{"api\u004bey":"` + ocEditorCanary + `"}}}}`,
		"escaped quote":    `{"provider":{"acme":{"options":{"apiKey":"abc\"` + ocEditorCanary + `"}}}}`,
		"a backslash tail": `{"provider":{"acme":{"options":{"apiKey":"a\\` + ocEditorCanary + `"}}}}`,
		"a number":         `{"provider":{"acme":{"options":{"apiKey":` + "1234567890123" + `}}}}`,
		"a null":           `{"provider":{"acme":{"options":{"apiKey":null}}}}`,
		"an array":         `{"provider":{"acme":{"options":{"apiKey":["` + ocEditorCanary + `"]}}}}`,
		"a duplicate key":  `{"provider":{"acme":{"options":{"apiKey":"` + ocEditorCanary + `","apiKey":{"secret":"acme_key"}}}}}`,
	} {
		r := runProfileScript(t, map[string]any{"els": ocEls(text), "target": "pf-oc", "status": 200, "body": `{}`})
		elsSeen := r.Els
		if name == "a duplicate key" {
			elsSeen = nil // the parse keeps the last key, so the first value stays only in the field, the operator's own text; the request and the log must be clean
		}
		snap, _ := json.Marshal(struct {
			E any
			L []string
			C any
		}{elsSeen, r.Logged, r.Calls})
		if strings.Contains(string(snap), ocEditorCanary) || strings.Contains(string(snap), "1234567890123") {
			t.Errorf("%s: the literal is in a request, an element or a log: %s", name, r.raw)
		}
		if name == "a duplicate key" {
			// the parse keeps the last key, so the request is the clean body and nothing else; the field is left as typed (it holds the user's own text, never sent)
			continue
		}
		var field struct {
			Provider map[string]struct {
				Options map[string]map[string]string `json:"options"`
			} `json:"provider"`
		}
		if len(r.Calls) != 0 || !strings.Contains(r.Els["pf-ocmsg"].Text, "never typed here") || json.Unmarshal([]byte(r.Els["pf-ocbody"].Value), &field) != nil ||
			field.Provider["acme"].Options["apiKey"]["secret"] != "" || len(field.Provider["acme"].Options["apiKey"]) != 1 {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
	// the duplicate-key body sends the parsed (clean) value only
	r := runProfileScript(t, map[string]any{"els": ocEls(`{"provider":{"acme":{"options":{"apiKey":"` + ocEditorCanary + `","apiKey":{"secret":"acme_key"}}}}}`), "target": "pf-oc", "status": 200, "body": `{}`})
	if len(r.Calls) != 1 || strings.Contains(r.Calls[0].Opts.Body, ocEditorCanary) || r.Calls[0].Opts.Body != `{"version":4,"body":{"provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"}}}}}}` {
		t.Errorf("duplicate key: %s", r.raw)
	}
}

// A body that parses to a scalar or a list at the top (a key pasted between quotes, a number) is refused in the page, nothing is sent, and the field is emptied.
func TestAScalarBodyIsRefusedBeforeAnyRequestAndEmptiedFromTheField(t *testing.T) {
	for name, text := range map[string]string{"a quoted key": `"` + ocEditorCanary + `"`, "a number": "123456789012345", "a list": `["` + ocEditorCanary + `"]`, "true": "true"} {
		r := runProfileScript(t, map[string]any{"els": ocEls(text), "target": "pf-oc", "status": 200, "body": `{}`})
		if len(r.Calls) != 0 || r.Els["pf-ocbody"].Value != "" || !strings.Contains(r.Els["pf-ocmsg"].Text, "closed shape") || strings.Contains(r.raw, ocEditorCanary) {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
}

func TestAReservedSecretNameIsRefusedBeforeAnyRequest(t *testing.T) {
	for _, n := range []string{"claude_oauth_token", "claude_credentials", `claude\u005foauth_token`, `claude_cred\u0065ntials`} {
		for _, text := range []string{`{"provider":{"acme":{"options":{"apiKey":{"secret": "` + n + `"}}}}}`, `{"provider":{"acme":{"options":{"api\u004bey":{"se\u0063ret":"` + n + `"}}}}}`} {
			r := runProfileScript(t, map[string]any{"els": ocEls(text), "target": "pf-oc", "status": 200, "body": `{}`})
			if len(r.Calls) != 0 || !strings.Contains(r.Els["pf-ocmsg"].Text, "harness login") {
				t.Errorf("%s: %s", n, r.raw)
			}
		}
	}
}

func TestTheEditorSaysEachRefusalNextToTheFieldInPlainWords(t *testing.T) {
	for _, c := range []struct {
		status        int
		body, want    string
		reloads       int
		unsavedNotice bool
	}{
		{409, `{"error_code":"CONFLICT","reason":"stale"}`, "Reload the page", 0, true},
		{404, `{"error_code":"NOT_FOUND","reason":"no_such_secret"}`, "not held by this profile", 0, true},
		{400, "bad request", "closed shape", 0, true},
		{400, `{"error_code":"INVALID_INPUT","reason":"opencode_invalid"}`, "closed shape", 0, true},
		{403, `{"error_code":"FORBIDDEN","reason":"same_user"}`, "off in this deployment", 0, true},
		{500, `{"error_code":"INTERNAL","reason":"store_unusable"}`, "Refused (500)", 0, true},
	} {
		r := runProfileScript(t, map[string]any{"els": ocEls(ocGoodBody), "target": "pf-oc", "status": c.status, "body": c.body})
		if strings.Contains(r.Els["pf-ocmsg"].Text, "cleared") { // the body stays in the field: the editor never says a value was cleared (review #1573 P3-1)
			t.Errorf("%d %s: the editor says a value was cleared: %s", c.status, c.body, r.Els["pf-ocmsg"].Text)
		}
		if len(r.Calls) != 1 || r.Reloads != c.reloads || !strings.Contains(r.Els["pf-ocmsg"].Text, c.want) || !strings.Contains(r.Els["pf-ocmsg"].Text, "Nothing was saved") ||
			r.Els["pf-result"].Text != "" || r.Els["pf-ocbody"].Value != ocGoodBody || r.Els["pf-oc-go"].Disabled {
			t.Errorf("%d %s: %s", c.status, c.body, r.raw)
		}
	}
	r := runProfileScript(t, map[string]any{"els": ocEls(ocGoodBody), "target": "pf-oc", "network": true, "status": 0})
	if !strings.Contains(r.Els["pf-ocmsg"].Text, "did not answer") || r.Reloads != 0 || strings.Contains(r.Els["pf-ocmsg"].Text, "cleared") {
		t.Errorf("network: %s", r.raw)
	}
}

func TestTheEditorInsertsAReferenceToTheChosenSecretAtTheCursor(t *testing.T) {
	els := ocEls(`{"provider":{"acme":{"options":{"apiKey":}}}}`)
	for k, v := range map[string]string{"pf-ocref": "github_token"} {
		e := els[k]
		e.Value = v
		els[k] = e
	}
	r := runProfileScript(t, map[string]any{"els": els, "target": "pf-ocins", "event": "click", "status": 200, "body": `{}`, "caret": map[string]any{"pf-ocbody": 41}})
	if len(r.Calls) != 0 || r.Els["pf-ocbody"].Value != `{"provider":{"acme":{"options":{"apiKey":{"secret":"github_token"}}}}}` {
		t.Errorf("run %s", r.raw)
	}
}

// review #1579 P3-2: the walk goes into arrays and into objects inside arrays.
func TestALiteralKeyInsideAnArrayIsRefusedAndRemoved(t *testing.T) {
	for name, text := range map[string]string{
		"an object in an array":      `{"x":[{"apiKey":"` + ocEditorCanary + `"}]}`,
		"an array in an array":       `{"x":[[{"apiKey":"` + ocEditorCanary + `"}]]}`,
		"under a provider in a list": `{"provider":{"acme":{"options":{"y":[{"z":{"apiKey":"` + ocEditorCanary + `"}}]}}}}`,
	} {
		r := runProfileScript(t, map[string]any{"els": ocEls(text), "target": "pf-oc", "status": 200, "body": `{}`})
		if len(r.Calls) != 0 || !strings.Contains(r.Els["pf-ocmsg"].Text, "never typed here") || strings.Contains(r.raw, ocEditorCanary) {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
}

// review #1579 P3-4: a version that is not a whole number sends nothing (it would be sent as NaN, which is not JSON).
func TestTheEditorWithAVersionThatIsNotANumberSendsNothing(t *testing.T) {
	for _, v := range []string{"x", "-1", "1.5"} {
		els := ocEls(ocGoodBody)
		e := els["pf-oc"]
		e.Attrs = map[string]any{"data-profile": "default", "data-version": v}
		els["pf-oc"] = e
		r := runProfileScript(t, map[string]any{"els": els, "target": "pf-oc", "status": 200, "body": `{}`})
		if len(r.Calls) != 0 {
			t.Errorf("version %q: %s", v, r.raw)
		}
	}
}

// ADR-038 A4 CN5: the GitHub buttons. A press is one POST with the body `{}` to the profile's connect route; the page reloads on success; while a code is shown (data-waiting) the page
// reloads itself every five seconds; a profile name that is not a name makes no handler and leaves the buttons hidden.
func ghEls(attrs map[string]any) map[string]pfEl {
	return map[string]pfEl{"pf-connect": {Attrs: attrs}, "pf-gh-go": {Attrs: map[string]any{"hidden": true}}, "pf-gh-cancel": {Attrs: map[string]any{"hidden": true}}, "pf-result": {}}
}

func TestTheProfileScriptStartsAndCancelsAGitHubConnectWithTheEmptyBody(t *testing.T) {
	for _, tc := range []struct{ target, url string }{{"pf-gh-go", "/profiles/default/connect/github"}, {"pf-gh-cancel", "/profiles/default/connect/github/cancel"}} {
		r := runProfileScript(t, map[string]any{"els": ghEls(map[string]any{"data-profile": "default"}), "target": tc.target, "event": "click", "status": 200, "body": `{}`})
		pinnedPost(t, r, tc.url, `{}`)
		if r.Reloads != 1 || r.Els[tc.target].Hidden || len(r.Timers) != 0 {
			t.Errorf("%s: run %s", tc.target, r.raw)
		}
	}
	r := runProfileScript(t, map[string]any{"els": ghEls(map[string]any{"data-profile": "default"}), "target": "pf-gh-go", "event": "click", "status": 409, "body": `{"error_code":"CONFLICT","reason":"connect_busy"}`})
	if r.Reloads != 0 || r.Els["pf-result"].Text != "Another profile is connecting GitHub right now. Nothing was saved." {
		t.Errorf("busy: %s", r.raw)
	}
}

func TestTheProfileScriptReloadsEveryFiveSecondsOnlyWhileACodeIsShown(t *testing.T) {
	r := runProfileScript(t, map[string]any{"els": ghEls(map[string]any{"data-profile": "default", "data-waiting": "1"}), "fireTimers": true})
	if len(r.Timers) != 1 || r.Timers[0] != 5000 || r.Reloads != 1 || len(r.Calls) != 0 {
		t.Errorf("waiting: %s", r.raw)
	}
	r = runProfileScript(t, map[string]any{"els": ghEls(map[string]any{"data-profile": "default"}), "fireTimers": true})
	if len(r.Timers) != 0 || r.Reloads != 0 {
		t.Errorf("not waiting: %s", r.raw)
	}
}

func TestTheProfileScriptIgnoresAGitHubCardWithoutAValidProfileName(t *testing.T) {
	for _, bad := range []string{"Default", "a/b", "", strings.Repeat("a", 33)} {
		r := runProfileScript(t, map[string]any{"els": ghEls(map[string]any{"data-profile": bad, "data-waiting": "1"}), "target": "pf-gh-go", "event": "click", "status": 200, "body": `{}`, "fireTimers": true})
		if r.Handled || len(r.Calls) != 0 || len(r.Timers) != 0 || !r.Els["pf-gh-go"].Hidden || !r.Els["pf-gh-cancel"].Hidden {
			t.Errorf("profile %q: %s", bad, r.raw)
		}
	}
}
