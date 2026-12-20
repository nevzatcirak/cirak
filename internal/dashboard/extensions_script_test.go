package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// nodeHarness runs the extension script against a fake DOM and a fake fetch and prints one JSON line.
const extNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
let reloaded = 0;
const btn = { hidden: true, disabled: false, handlers: {}, attrs: { 'data-worker': cfg.worker, 'data-digest': cfg.digest },
  getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
const out = { textContent: '' };
const document = { getElementById(id) { return cfg.noButton ? null : (id === 'ext-approve' ? btn : out); } };
const window = { location: { reload() { reloaded++; } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  if (cfg.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: cfg.status < 300, status: cfg.status, text() { return Promise.resolve(cfg.body); } });
}
new Function('document', 'window', 'fetch', src)(document, window, fetch);
(async () => {
  if (btn.handlers.click) { btn.handlers.click(); }
  await new Promise(r => setTimeout(r, 20));
  console.log(JSON.stringify({ hidden: btn.hidden, disabled: btn.disabled, calls, text: out.textContent, reloaded, registered: !!btn.handlers.click }));
})();
`

type nodeRun struct {
	Hidden, Disabled, Registered bool
	Calls                        []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Text     string
	Reloaded int
}

func runExtScript(t *testing.T, cfg map[string]any) nodeRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the extension script would go unpinned") // F3 of the review of #1349: never a silent skip in CI
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	dir := t.TempDir()
	h := dir + "/h.js"
	if err := os.WriteFile(h, []byte(extNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptExtensions, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r nodeRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestExtensionsScriptPostsOnceAndReloadsOnSuccess(t *testing.T) {
	r := runExtScript(t, map[string]any{"worker": "w1", "digest": goodDigest, "status": 200, "body": `{"ok":true}`})
	if r.Hidden || !r.Registered || len(r.Calls) != 1 {
		t.Fatalf("run: %+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/workers/w1/extensions/approve" || c.Opts.Method != "POST" || c.Opts.Body != `{"digest":"`+goodDigest+`"}` ||
		c.Opts.Headers["X-Cirak-Console-Action"] != "1" || c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("request: %+v", c)
	}
	if r.Reloaded != 1 {
		t.Errorf("reloaded %d", r.Reloaded)
	}
}

func TestExtensionsScriptShowsClosedWordsAndReenablesOnRefusal(t *testing.T) {
	r := runExtScript(t, map[string]any{"worker": "w1", "digest": goodDigest, "status": 409, "body": `{"error_code":"REFUSED","reason":"stale"}`})
	if r.Reloaded != 0 || r.Disabled || !strings.Contains(r.Text, "changed since this page loaded") {
		t.Errorf("stale: %+v", r)
	}
	// an unknown reason, or text that is not JSON, never reaches the page as the answer's own text
	for _, body := range []string{`{"reason":"<img src=x>"}`, `<html>boom</html>`, ``} {
		r = runExtScript(t, map[string]any{"worker": "w1", "digest": goodDigest, "status": 502, "body": body})
		if r.Disabled || r.Reloaded != 0 || !strings.Contains(r.Text, "Refused (502). Nothing was approved.") || strings.Contains(r.Text, "boom") || strings.Contains(r.Text, "<img") {
			t.Errorf("body %q: %+v", body, r)
		}
	}
	r = runExtScript(t, map[string]any{"worker": "w1", "digest": goodDigest, "network": true})
	if r.Disabled || r.Reloaded != 0 || !strings.Contains(r.Text, "did not answer") {
		t.Errorf("network: %+v", r)
	}
}

// A button whose data is not of the closed shape does nothing: no listener, no request, never shown.
func TestExtensionsScriptRefusesMalformedData(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"worker too long":   {"worker": "abcdefghi", "digest": goodDigest},
		"worker upper":      {"worker": "W1", "digest": goodDigest},
		"worker path":       {"worker": "../x", "digest": goodDigest},
		"digest short":      {"worker": "w1", "digest": goodDigest[:63]},
		"digest upper":      {"worker": "w1", "digest": strings.ToUpper(goodDigest)},
		"digest with quote": {"worker": "w1", "digest": goodDigest[:63] + `"`},
		"empty":             {"worker": "", "digest": ""},
		"no button":         {"worker": "w1", "digest": goodDigest, "noButton": true},
	} {
		cfg["status"] = 200
		cfg["body"] = "{}"
		r := runExtScript(t, cfg)
		if !r.Hidden && name != "no button" || r.Registered || len(r.Calls) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
