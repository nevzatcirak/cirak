package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// CLEAN-UP-REQUEST: dashboard-cleanup.js run unmodified in node with a fake DOM. A press sends ONE POST of `{}` to the path of the button's kind, request and word, with the console's action
// header; a button whose attributes are not of the closed shapes is left hidden and sends nothing; the answers are said as text.

const clNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
function el(attrs, closest) { return { attrs, hidden: true, textContent: '', handlers: {}, getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; },
  addEventListener(e, f) { this.handlers[e] = f; }, closest() { return closest; } }; }
const out = { textContent: '' };
const card = { querySelector() { return cfg.noResult ? null : out; } };
const btns = cfg.buttons.map(a => el(a, card));
const document = { querySelectorAll() { return btns; } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{"state":"done"}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
const window = { location: { reload() {} } };
new Function('document', 'fetch', 'window', src)(document, fetch, window);
(async () => {
  const b = btns[0];
  if (b.handlers.click) { b.handlers.click(); if (cfg.twice) { b.handlers.click(); } }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, hidden: btns.map(x => x.hidden), out: out.textContent }));
})();
`

type clRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Hidden []bool
	Out    string
}

func runClScript(t *testing.T, cfg map[string]any) clRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the clean-up script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(clNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	o, err := exec.Command(node, h, "assets/"+scriptCleanup, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, o)
	}
	var r clRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(o))), &r); err != nil {
		t.Fatalf("output %q: %v", o, err)
	}
	return r
}

func clBtn(kind, word string) map[string]string {
	return map[string]string{"data-cleanup": word, "data-kind": kind, "data-request": askID}
}

func TestAPressSendsOneEmptyObjectToThePathOfItsKindAndSaysWhatHappened(t *testing.T) {
	for _, c := range []struct{ kind, word, body, say string }{
		{"project", "yes", `{"state":"done"}`, "Removed."},
		{"workspace", "no", `{"state":"declined"}`, "nothing was removed"},
		{"agent", "yes", `{"state":"changed"}`, "changed since Chat asked"},
		{"project", "yes", `{"state":"failed","word":"workspaces_exist"}`, "still has workspaces"},
		{"project", "yes", `{"state":"<b>x</b>","word":"../x"}`, "Done."},
	} {
		r := runClScript(t, map[string]any{"buttons": []any{clBtn(c.kind, c.word)}, "response": map[string]any{"status": 200, "body": c.body}})
		if len(r.Calls) != 1 || r.Hidden[0] {
			t.Fatalf("%+v: %+v", c, r)
		}
		k := r.Calls[0]
		if k.URL != "/requests/"+c.kind+"/"+askID+"/"+c.word || k.Opts.Method != "POST" || k.Opts.Body != "{}" || k.Opts.Credentials != "same-origin" || k.Opts.Redirect != "error" ||
			len(k.Opts.Headers) != 2 || k.Opts.Headers["X-Cirak-Console-Action"] != "1" || k.Opts.Headers["Content-Type"] != "application/json" {
			t.Errorf("the request: %+v", k)
		}
		if !strings.Contains(r.Out, c.say) {
			t.Errorf("%+v said %q", c, r.Out)
		}
	}
}

func TestARefusalIsSaidInClosedWordsAndTwoPressesSendOne(t *testing.T) {
	r := runClScript(t, map[string]any{"buttons": []any{clBtn("project", "yes")}, "twice": true, "response": map[string]any{"status": 409, "body": `{"error_code":"CONFLICT","reason":"cleanup_not_pending"}`}})
	if len(r.Calls) != 1 || !strings.Contains(r.Out, "already answered") {
		t.Errorf("%+v", r)
	}
	r = runClScript(t, map[string]any{"buttons": []any{clBtn("project", "yes")}, "response": map[string]any{"status": 500, "body": `{"reason":"<script>"}`}})
	if strings.Contains(r.Out, "<script>") || !strings.Contains(r.Out, "Not done (500") {
		t.Errorf("an open word: %q", r.Out)
	}
	r = runClScript(t, map[string]any{"buttons": []any{clBtn("project", "yes")}, "response": map[string]any{"network": true}})
	if !strings.Contains(r.Out, "did not answer") {
		t.Errorf("%q", r.Out)
	}
}

func TestAButtonThatIsNotOfTheClosedShapesStaysHiddenAndSendsNothing(t *testing.T) {
	bad := []map[string]string{
		clBtn("disk", "yes"), clBtn("project", "approve"), {"data-cleanup": "yes", "data-kind": "project", "data-request": "../x"},
		{"data-cleanup": "yes", "data-kind": "project", "data-request": strings.ToUpper(askID)}, {"data-cleanup": "yes", "data-kind": "project"},
	}
	for _, b := range bad {
		r := runClScript(t, map[string]any{"buttons": []any{b}})
		if len(r.Calls) != 0 || !r.Hidden[0] {
			t.Errorf("%v: %+v", b, r)
		}
	}
	if r := runClScript(t, map[string]any{"buttons": []any{clBtn("project", "yes")}, "noResult": true}); len(r.Calls) != 0 || !r.Hidden[0] {
		t.Errorf("a card with no place for the answer: %+v", r)
	}
}
