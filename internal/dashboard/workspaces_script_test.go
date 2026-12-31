package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// WS-CLEAN-2 (ADR-038 A12 section 4, D112): dashboard-workspaces.js run unmodified in node with a fake DOM. The button asks the person first (with the workspace's name and the size);
// a refusal sends nothing; a yes sends ONE POST of `{}` to /workspaces/{id}/clear-cache with the console's action header, and reloads on success; a refusal shows its sentence.

const wsNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = []; const asked = []; const labels = []; let reloads = 0;
function el(id, attrs) {
  return { id, attrs: attrs || {}, disabled: false, textContent: '', handlers: {},
    getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
const els = {};
if (cfg.button) { els['ws-clear'] = el('ws-clear', cfg.button); }
els['ws-clear-out'] = el('ws-clear-out', {});
const document = { getElementById(id) { return els[id] || null; } };
const window = { location: { reload() { reloads++; } }, cirakAsk(btn, q, yes, said, o, go, no) { asked.push(q); labels.push([yes, no]); if (cfg.yes) { go(); } else { o.textContent = said; } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const b = els['ws-clear'];
  const handled = !!(b && b.handlers.click);
  if (handled) { b.handlers.click(); }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, asked, labels, reloads, handled, out: els['ws-clear-out'].textContent, disabled: b ? b.disabled : false }));
})();
`

type wsScriptRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Asked    []string
	Labels   [][]string
	Reloads  int
	Handled  bool
	Out      string
	Disabled bool
}

func runWsScript(t *testing.T, cfg map[string]any) wsScriptRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the workspace script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(wsNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptWorkspaces, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r wsScriptRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func wsButton() map[string]any {
	return map[string]any{"data-ws": wsB, "data-name": "notes", "data-size": "1.5 GiB"}
}

func TestTheClearButtonAsksFirstAndSendsNothingOnNo(t *testing.T) {
	r := runWsScript(t, map[string]any{"button": wsButton(), "yes": false})
	if !r.Handled || len(r.Asked) != 1 || len(r.Calls) != 0 || r.Reloads != 0 {
		t.Fatalf("a no: %+v", r)
	}
	for _, want := range []string{"notes", "1.5 GiB", "download them again", "Nothing else of the workspace is removed"} {
		if !strings.Contains(r.Asked[0], want) {
			t.Errorf("the question lacks %q: %s", want, r.Asked[0])
		}
	}
	if len(r.Labels) != 1 || r.Labels[0][0] != "Clear" || r.Labels[0][1] != "Keep them" || r.Out != "The downloads were not cleared." {
		t.Errorf("the answers or the word of a no: %v %q", r.Labels, r.Out)
	}
}

func TestTheClearButtonSendsOnePostOfAnEmptyBodyAndReloads(t *testing.T) {
	r := runWsScript(t, map[string]any{"button": wsButton(), "yes": true})
	if len(r.Calls) != 1 || r.Reloads != 1 {
		t.Fatalf("a yes: %+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/workspaces/"+wsB+"/clear-cache" || c.Opts.Method != "POST" || c.Opts.Body != "{}" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("the request: %+v", c)
	}
	if len(c.Opts.Headers) != 2 || c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Headers["X-Cirak-Console-Action"] != "1" {
		t.Errorf("headers: %v", c.Opts.Headers)
	}
}

func TestARefusedClearShowsItsSentenceAndReloadsNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response map[string]any
		want     string
	}{
		{"busy", map[string]any{"status": 409, "body": `{"error_code":"CONFLICT","reason":"workspace_busy"}`}, "Stop it first"},
		{"storage", map[string]any{"status": 503, "body": `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_storage"}`}, "could not be removed"},
		{"another closed word", map[string]any{"status": 409, "body": `{"reason":"workspace_cache_full"}`}, "Not cleared (409, workspace_cache_full)."},
		{"a word of another shape", map[string]any{"status": 500, "body": `{"reason":"<img src=x>"}`}, "Not cleared (500)."},
		{"no answer", map[string]any{"network": true}, "did not answer"},
		// FIX-1978 (review #1989 P3-3): the gate cannot reach the Bridge's socket (configured but not opened): the person is pointed to the command
		{"the socket not opened (502)", map[string]any{"status": 502, "body": `{"error_code":"UPSTREAM_FAILURE"}`}, "cirak workspace cache clear " + wsB},
		{"the socket not opened (503)", map[string]any{"status": 503, "body": `not json`}, "as the service user"},
	} {
		r := runWsScript(t, map[string]any{"button": wsButton(), "yes": true, "response": tc.response})
		if r.Reloads != 0 || r.Disabled || !strings.Contains(r.Out, tc.want) {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
}

func TestTheClearScriptDoesNothingWithoutAWorkspaceOfTheClosedShape(t *testing.T) {
	for name, b := range map[string]map[string]any{
		"no button": nil,
		"a bad id":  {"data-ws": "ws_../../x", "data-name": "n", "data-size": "1"},
		"no id":     {"data-name": "n"},
	} {
		cfg := map[string]any{"yes": true}
		if b != nil {
			cfg["button"] = b
		}
		if r := runWsScript(t, cfg); r.Handled || len(r.Calls) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
