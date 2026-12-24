package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// ADR-038 A4 CN6 (D107): dashboard-connections.js run unmodified in node with a fake DOM. Add a provider makes two requests (the secret, then the body); the key is in the first
// request's body only; a failed second request leaves the secret and says so.

const connNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = []; let reloads = 0, focused = '';
function el(id, attrs, value) {
  return { id, attrs: attrs || {}, value: value === undefined ? '' : value, defaultValue: (attrs && attrs.default) || '', hidden: !!(attrs && attrs.hidden), disabled: false, textContent: '', handlers: {},
    focus() { focused = this.id; }, getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
const els = {};
for (const id of Object.keys(cfg.els)) { els[id] = el(id, cfg.els[id].attrs, cfg.els[id].value); }
const sets = (cfg.sets || []).map(n => el('set-' + n, { 'data-setkey': n, hidden: true }));
const document = { getElementById(id) { return els[id] || null; }, querySelectorAll(sel) { return sel === 'button[data-setkey]' ? sets : []; } };
const window = { location: { reload() { reloads++; } } };
let n = 0;
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = (cfg.responses || [])[n++] || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const ev = { prevented: false, preventDefault() { this.prevented = true; } };
  let handled = false;
  if (cfg.click) { const b = sets.find(s => s.id === 'set-' + cfg.click); if (b && b.handlers.click) { b.handlers.click(); handled = true; } }
  if (cfg.submit) { const f = els['pf-addprov']; for (let i = 0; i < cfg.submit; i++) { if (i > 0 && els['pf-apkey']) { els['pf-apkey'].value = cfg.els['pf-apkey'].value; } if (f && f.handlers.submit) { f.handlers.submit(ev); handled = true; } } }
  await new Promise(r => setTimeout(r, 30));
  const snap = {};
  for (const id of Object.keys(els)) { snap[id] = { value: els[id].value, text: els[id].textContent, hidden: els[id].hidden, disabled: els[id].disabled }; }
  for (const s of sets) { snap[s.id] = { value: '', text: '', hidden: s.hidden, disabled: false }; }
  console.log(JSON.stringify({ calls, reloads, focused, prevented: ev.prevented, handled, els: snap }));
})();
`

type connRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Reloads            int
	Focused            string
	Prevented, Handled bool
	Els                map[string]struct {
		Value, Text      string
		Hidden, Disabled bool
	}
	raw string
}

func runConnScript(t *testing.T, cfg map[string]any) connRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the connections script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(connNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptConnections, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r connRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	r.raw = string(out)
	return r
}

const canaryKey = "sk-CANARY-0123456789"

func addEls(name, custom, key, exp, body string) map[string]pfEl {
	return map[string]pfEl{
		"pf-addprov": {Attrs: map[string]any{"data-profile": "default", "data-secrets": "github_token openai_key", "hidden": true}}, "pf-apmsg": {}, "pf-ap-go": {},
		"pf-apname": {Value: name}, "pf-apcustom": {Value: custom}, "pf-apkey": {Value: key}, "pf-apexp": {Value: exp}, "pf-ocbody": {Attrs: map[string]any{"default": body}},
	}
}

func okAnswer(v int) map[string]any {
	return map[string]any{"status": 200, "body": `{"version":` + itoa(v) + `,"fingerprint":"0a1b2c3d"}`}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

const connBody = `{"model":"x/y","provider":{"zed":{"options":{"baseURL":"http://127.0.0.1:1/v1"}}}}`

func wantCall(t *testing.T, r connRun, i int, url, body string) {
	t.Helper()
	if len(r.Calls) <= i {
		t.Fatalf("%d calls, want call %d: %s", len(r.Calls), i, r.raw)
	}
	c := r.Calls[i]
	if c.URL != url || c.Opts.Method != "POST" || c.Opts.Body != body || c.Opts.Headers["X-Cirak-Console-Action"] != "1" || c.Opts.Headers["Content-Type"] != "application/json" ||
		c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("call %d = %+v, want POST %s %s", i, c, url, body)
	}
}

func TestSetTheKeyPointsTheSecretFormAtTheNameAndFocusesTheValue(t *testing.T) {
	r := runConnScript(t, map[string]any{"els": map[string]pfEl{"pf-sname": {}, "pf-svalue": {}}, "sets": []string{"openai_key"}, "click": "openai_key"})
	if r.Els["pf-sname"].Value != "openai_key" || r.Focused != "pf-svalue" || r.Els["set-openai_key"].Hidden || len(r.Calls) != 0 {
		t.Errorf("%s", r.raw)
	}
	// a name that is not a secret name is never put in the field, and without the secret form the button stays hidden
	r = runConnScript(t, map[string]any{"els": map[string]pfEl{"pf-sname": {}, "pf-svalue": {}}, "sets": []string{"Bad Name"}, "click": "Bad Name"})
	if r.Els["pf-sname"].Value != "" || r.Handled || !r.Els["set-Bad Name"].Hidden {
		t.Errorf("a bad name: %s", r.raw)
	}
	r = runConnScript(t, map[string]any{"els": map[string]pfEl{}, "sets": []string{"openai_key"}, "click": "openai_key"})
	if r.Handled || !r.Els["set-openai_key"].Hidden {
		t.Errorf("no secret form: %s", r.raw)
	}
}

func TestAddAProviderMakesTheSecretThenTheBodyAndTheKeyIsInTheFirstRequestOnly(t *testing.T) {
	r := runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "2027-03-01", connBody), "submit": 1, "responses": []any{okAnswer(5), okAnswer(6)}})
	if !r.Prevented || r.Els["pf-addprov"].Hidden {
		t.Errorf("the form was not taken over: %s", r.raw)
	}
	wantCall(t, r, 0, "/profiles/default/secrets/anthropic_key", `{"action":"set","value":"`+canaryKey+`","expires":"2027-03-01"}`)
	// the body keeps what it had and names the key by reference, with the version the first answer gave
	wantCall(t, r, 1, "/profiles/default/opencode", `{"version":5,"body":{"model":"x/y","provider":{"zed":{"options":{"baseURL":"http://127.0.0.1:1/v1"}},"anthropic":{"options":{"apiKey":{"secret":"anthropic_key"}}}}}}`)
	if len(r.Calls) != 2 || r.Reloads != 1 {
		t.Errorf("calls %d reloads %d", len(r.Calls), r.Reloads)
	}
	if strings.Count(r.raw, canaryKey) != 1 {
		t.Errorf("the key is in %d places of the run (only the first request's body)", strings.Count(r.raw, canaryKey))
	}
	if r.Els["pf-apkey"].Value != "" || strings.Contains(r.Els["pf-apmsg"].Text, canaryKey) {
		t.Errorf("the key stayed on the page: %s", r.raw)
	}
}

func TestAnExistingKeyIsReplacedACustomIdBecomesASecretNameAndABodyOfNoneIsStarted(t *testing.T) {
	r := runConnScript(t, map[string]any{"els": addEls("openai", "", "k1", "", ""), "submit": 1, "responses": []any{okAnswer(2), okAnswer(3)}})
	wantCall(t, r, 0, "/profiles/default/secrets/openai_key", `{"action":"replace","value":"k1"}`)
	wantCall(t, r, 1, "/profiles/default/opencode", `{"version":2,"body":{"provider":{"openai":{"options":{"apiKey":{"secret":"openai_key"}}}}}}`)
	r = runConnScript(t, map[string]any{"els": addEls("custom", "my-co", "k2", "", connBody), "submit": 1, "responses": []any{okAnswer(2), okAnswer(3)}})
	wantCall(t, r, 0, "/profiles/default/secrets/my_co_key", `{"action":"set","value":"k2"}`)
	if len(r.Calls) != 2 || !strings.Contains(r.Calls[1].Opts.Body, `"my-co":{"options":{"apiKey":{"secret":"my_co_key"}}}`) {
		t.Errorf("the provider id keeps its dash in the body: %s", r.raw)
	}
}

func TestAFailedSecondRequestLeavesTheSecretAndSaysSo(t *testing.T) {
	r := runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "", connBody), "submit": 1,
		"responses": []any{okAnswer(5), map[string]any{"status": 400, "body": `{"error_code":"INVALID_INPUT","reason":"json"}`}}})
	if len(r.Calls) != 2 || r.Reloads != 0 {
		t.Fatalf("calls %d reloads %d: %s", len(r.Calls), r.Reloads, r.raw)
	}
	if got := r.Els["pf-apmsg"].Text; !strings.Contains(got, "Key stored, not yet used by the body") || strings.Contains(got, "Nothing was saved") || strings.Contains(got, canaryKey) {
		t.Errorf("message %q", got)
	}
	r = runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "", connBody), "submit": 1, "responses": []any{okAnswer(5), map[string]any{"network": true}}})
	if got := r.Els["pf-apmsg"].Text; !strings.Contains(got, "did not answer") || !strings.Contains(got, "Secrets card") {
		t.Errorf("a second request that never answers: %q", got)
	}
}

func TestAFailedFirstRequestSavesNothingAndNeverAsksForTheBody(t *testing.T) {
	for name, resp := range map[string]map[string]any{
		"refused":    {"status": 403, "body": `{"error_code":"PERMISSION_DENIED","reason":"same_user"}`},
		"unreadable": {"status": 200, "body": `not json`},
		"network":    {"network": true},
	} {
		r := runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "", connBody), "submit": 1, "responses": []any{resp}})
		if len(r.Calls) != 1 || r.Reloads != 0 {
			t.Errorf("%s: calls %d reloads %d", name, len(r.Calls), r.Reloads)
		}
		if got := r.Els["pf-apmsg"].Text; got == "" || strings.Contains(got, "Key stored") || strings.Contains(got, canaryKey) {
			t.Errorf("%s: message %q", name, got)
		}
		if r.Els["pf-ap-go"].Disabled {
			t.Errorf("%s: the button stays disabled", name)
		}
	}
	r := runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "", connBody), "submit": 1, "responses": []any{map[string]any{"status": 403, "body": `{"reason":"same_user"}`}}})
	if !strings.Contains(r.Els["pf-apmsg"].Text, "off in this deployment") {
		t.Errorf("the closed word has its sentence: %q", r.Els["pf-apmsg"].Text)
	}
}

func TestABadInputMakesNoRequestAndClearsTheKey(t *testing.T) {
	for name, els := range map[string]map[string]pfEl{
		"custom id with a capital": addEls("custom", "Bad", canaryKey, "", connBody),
		"custom id empty":          addEls("custom", "", canaryKey, "", connBody),
		"custom id too long":       addEls("custom", strings.Repeat("a", 25), canaryKey, "", connBody),
		"key with a space":         addEls("anthropic", "", "sk bad", "", connBody),
		"key empty":                addEls("anthropic", "", "", "", connBody),
		"date not a date":          addEls("anthropic", "", canaryKey, "tomorrow", connBody),
	} {
		r := runConnScript(t, map[string]any{"els": els, "submit": 1})
		if len(r.Calls) != 0 || r.Els["pf-apkey"].Value != "" || !strings.Contains(r.Els["pf-apmsg"].Text, "Nothing was saved") || strings.Contains(r.raw, canaryKey+"\"") && strings.Contains(r.Els["pf-apmsg"].Text, canaryKey) {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
}

func TestADoubleSubmitMakesOneRequestAndABodyThatIsNotAnObjectIsNotTouched(t *testing.T) {
	r := runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "", connBody), "submit": 2, "responses": []any{okAnswer(5), okAnswer(6)}})
	if len(r.Calls) != 2 {
		t.Errorf("a second submit while busy started another: %d calls", len(r.Calls))
	}
	r = runConnScript(t, map[string]any{"els": addEls("anthropic", "", canaryKey, "", `[1,2]`), "submit": 1, "responses": []any{okAnswer(5), okAnswer(6)}})
	if len(r.Calls) != 1 || !strings.Contains(r.Els["pf-apmsg"].Text, "Key stored, not yet used by the body") {
		t.Errorf("a body that is not an object: %s", r.raw)
	}
}

func TestTheScriptDoesNothingOnAPageWithoutItsElements(t *testing.T) {
	r := runConnScript(t, map[string]any{"els": map[string]pfEl{}, "submit": 1})
	if r.Handled || len(r.Calls) != 0 {
		t.Errorf("%s", r.raw)
	}
	els := addEls("anthropic", "", canaryKey, "", connBody)
	els["pf-addprov"] = pfEl{Attrs: map[string]any{"data-profile": "Bad Name", "hidden": true}}
	r = runConnScript(t, map[string]any{"els": els, "submit": 1})
	if r.Handled || len(r.Calls) != 0 || !r.Els["pf-addprov"].Hidden {
		t.Errorf("a profile name that is not one: %s", r.raw)
	}
}
