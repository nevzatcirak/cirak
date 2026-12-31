package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// SETTINGS-S5: dashboard-settings.js run unmodified in node with a fake DOM. A Change sends ONE POST of {"key","value"} with the value of the setting's kind and the console's action header;
// the words it says are the page's (its language), and a refusal says nothing was changed.

const skNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
function el(id, attrs) { return { id, attrs: attrs || {}, disabled: false, value: '', textContent: '', handlers: {},
  getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } }; }
const words = cfg.words === undefined ? { saving: 'S', saved: 'OK', nothing: ' N.', network: 'NET', unreachable: 'UP', refused: 'R({0})', 'r.second_yes_needed': 'TWO', 'r.invalid_value': 'BAD' } : cfg.words;
const els = { 'sk-words': el('sk-words', { 'data-words': typeof words === 'string' ? words : JSON.stringify(words) }) };
const forms = [];
(cfg.forms || [{ key: 'liveness.tool_long_s', kind: 'int', value: '300' }]).forEach((f, i) => {
  const form = el('sk' + i + '-form', { 'data-key': f.key, 'data-kind': f.kind });
  const v = el('sk' + i + '-v'); v.value = f.value;
  const go = el('sk' + i + '-go');
  form.querySelector = (q) => q === '[name="v"]' ? v : q === 'button' ? go : null;
  els['sk' + i + '-out'] = el('sk' + i + '-out');
  form.go = go;
  forms.push(form);
});
const document = { getElementById(id) { return els[id] || null; }, querySelectorAll(q) { return q === 'form.skform' ? forms : []; } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{"restart_needed":true}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'fetch', src)(document, fetch);
(async () => {
  const handled = forms.map(f => !!f.handlers.submit);
  for (const i of (cfg.submit || [0])) { if (forms[i] && forms[i].handlers.submit) { forms[i].handlers.submit({ preventDefault() {} }); } }
  await new Promise(r => setTimeout(r, 30));
  if (cfg.again && forms[0].handlers.submit) { forms[0].handlers.submit({ preventDefault() {} }); await new Promise(r => setTimeout(r, 30)); }
  console.log(JSON.stringify({ calls, handled, outs: forms.map((f, i) => els['sk' + i + '-out'].textContent), disabled: forms.map(f => f.go.disabled) }));
})();
`

type skRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Handled, Disabled []bool
	Outs              []string
}

func runSkScript(t *testing.T, cfg map[string]any) skRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the settings script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(skNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptSettings, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r skRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestAChangeSendsOnePostWithTheValueOfItsKind(t *testing.T) {
	for _, c := range []struct{ kind, value, body string }{
		{"int", " 300 ", `{"key":"k.a","value":300}`},
		{"int", "-5", `{"key":"k.a","value":-5}`},
		{"int", "4294967296", `{"key":"k.a","value":4294967296}`},
		{"bool", "1", `{"key":"k.a","value":true}`},
		{"bool", "0", `{"key":"k.a","value":false}`},
		{"text", " claude-x ", `{"key":"k.a","value":"claude-x"}`},
		{"text", "", `{"key":"k.a","value":""}`},
		{"list", "a\n\n  b \r\nc", `{"key":"k.a","value":["a","b","c"]}`},
		{"list", "\n", `{"key":"k.a","value":[]}`},
	} {
		r := runSkScript(t, map[string]any{"forms": []map[string]string{{"key": "k.a", "kind": c.kind, "value": c.value}}})
		if len(r.Calls) != 1 {
			t.Errorf("%s %q: %d calls", c.kind, c.value, len(r.Calls))
			continue
		}
		o := r.Calls[0]
		if o.URL != "/settings/change" || o.Opts.Method != "POST" || o.Opts.Body != c.body || o.Opts.Credentials != "same-origin" || o.Opts.Redirect != "error" || len(o.Opts.Headers) != 2 ||
			o.Opts.Headers["X-Cirak-Console-Action"] != "1" || o.Opts.Headers["Content-Type"] != "application/json" {
			t.Errorf("%s %q: %+v", c.kind, c.value, o)
		}
		if r.Outs[0] != "OK" || !r.Disabled[0] {
			t.Errorf("%s: after a change: %q disabled=%v", c.kind, r.Outs[0], r.Disabled[0])
		}
	}
}

func TestAValueOfTheWrongShapeIsNeverSent(t *testing.T) {
	for _, c := range []struct{ kind, value string }{{"int", "abc"}, {"int", "1.5"}, {"int", ""}, {"int", "1e3"}, {"int", "12345678901234567"}, {"bool", "yes"}, {"a kind", "x"}} {
		r := runSkScript(t, map[string]any{"forms": []map[string]string{{"key": "k.a", "kind": c.kind, "value": c.value}}})
		if len(r.Calls) != 0 || r.Outs[0] != "BAD N." || r.Disabled[0] {
			t.Errorf("%s %q: %+v", c.kind, c.value, r)
		}
	}
	if r := runSkScript(t, map[string]any{"forms": []map[string]string{{"key": "Bad/Key", "kind": "int", "value": "1"}}}); r.Handled[0] {
		t.Error("a key of another shape is handled")
	}
	if r := runSkScript(t, map[string]any{"words": "not json"}); r.Handled[0] {
		t.Error("the script runs without its words")
	}
}

func TestARefusalIsSaidInThePagesWordsAndNothingWasChanged(t *testing.T) {
	for body, want := range map[string]string{
		`{"error_code":"REFUSED","reason":"second_yes_needed"}`:  "TWO N.",
		`{"error_code":"REFUSED","reason":"invalid_value"}`:      "BAD N.",
		`{"error_code":"REFUSED","reason":"locked_by_operator"}`: "R(403, locked_by_operator) N.",
		`{"reason":"<b>Open</b>"}`:                               "R(403) N.",
		`nonsense`:                                               "R(403) N.",
	} {
		r := runSkScript(t, map[string]any{"response": map[string]any{"status": 403, "body": body}})
		if r.Outs[0] != want || r.Disabled[0] {
			t.Errorf("%s: %q disabled=%v", body, r.Outs[0], r.Disabled[0])
		}
	}
	if r := runSkScript(t, map[string]any{"response": map[string]any{"status": 502, "body": `{}`}}); r.Outs[0] != "UP N." {
		t.Errorf("an unreachable Bridge: %q", r.Outs[0])
	}
	if r := runSkScript(t, map[string]any{"response": map[string]any{"network": true}}); r.Outs[0] != "NET" || r.Disabled[0] {
		t.Errorf("no answer: %+v", r)
	}
}

func TestOneChangeAtATime(t *testing.T) {
	two := []map[string]string{{"key": "k.a", "kind": "int", "value": "1"}, {"key": "k.b", "kind": "bool", "value": "1"}}
	r := runSkScript(t, map[string]any{"forms": two, "submit": []int{0, 1, 0}})
	if len(r.Calls) != 1 || !r.Handled[0] || !r.Handled[1] {
		t.Errorf("%d calls while one waits: %+v", len(r.Calls), r)
	}
	if r = runSkScript(t, map[string]any{"forms": two, "submit": []int{0, 1}, "response": map[string]any{"status": 409, "body": `{"reason":"restart_pending"}`}}); len(r.Calls) != 1 {
		t.Errorf("a second change was sent before the first was answered: %d", len(r.Calls))
	}
	// after a refusal, or no answer, the person may try again; after a change nothing more is sent
	for name, resp := range map[string]any{"refused": map[string]any{"status": 409, "body": `{"reason":"unchanged"}`}, "no answer": map[string]any{"network": true}} {
		if r = runSkScript(t, map[string]any{"again": true, "response": resp}); len(r.Calls) != 2 {
			t.Errorf("%s: %d calls after a second try", name, len(r.Calls))
		}
	}
	if r = runSkScript(t, map[string]any{"again": true}); len(r.Calls) != 1 {
		t.Errorf("a second change was sent after a change: %d", len(r.Calls))
	}
}
