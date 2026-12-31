package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// STOP-BTN (task #2123): dashboard-wsactions.js run unmodified in node with a fake DOM. Start sends one POST of {} at once; Stop asks first (with the name, and what is lost and what is
// kept); a Stop that is refused as busy says why and, when no session runs, shows Stop anyway, which asks a second time and sends its own POST; every refusal shows its sentence.

const wsActHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = []; const asked = []; const labels = []; let reloads = 0;
function el(attrs) {
  return { attrs: attrs || {}, disabled: false, hidden: !!(attrs && attrs.hidden), textContent: '', handlers: {}, parentNode: null,
    getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
const out = el({}); const group = el({});
const buttons = (cfg.buttons || []).map(a => { const b = el(a); b.parentNode = group; return b; });
group.querySelector = (sel) => {
  if (sel === '[data-out]') { return cfg.noOut ? null : out; }
  const m = /data-act="([a-z-]+)"/.exec(sel);
  return m ? buttons.find(b => b.attrs['data-act'] === m[1]) || null : null;
};
const document = { querySelectorAll() { return buttons; } };
const answers = cfg.confirms || [];
const window = { location: { reload() { reloads++; } }, cirakAsk(btn, q, yes, said, o, go, no) { asked.push(q); labels.push([yes, no || 'Keep it']); if (answers.length ? !!answers.shift() : !!cfg.yes) { go(); } else { o.textContent = said; } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const click = cfg.click || 0;
  const b = buttons[click];
  const handled = !!(b && b.handlers.click);
  if (handled) { b.handlers.click(); }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, asked, labels, reloads, handled, out: out.textContent, disabled: b ? b.disabled : false, anyHidden: buttons.map(x => x.hidden) }));
})();
`

type wsActRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Asked     []string
	Labels    [][]string
	Reloads   int
	Handled   bool
	Out       string
	Disabled  bool
	AnyHidden []bool
}

func runWsAct(t *testing.T, cfg map[string]any) wsActRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the workspace buttons would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(wsActHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptWsActions, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r wsActRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func actButtons(running string) []map[string]any {
	return []map[string]any{
		{"data-act": "stop", "data-ws": wsB, "data-name": "notes", "data-running": running},
		{"data-act": "stop-anyway", "data-ws": wsB, "data-name": "notes", "hidden": "hidden"},
		{"data-act": "start", "data-ws": wsB, "data-name": "notes"},
	}
}

func TestStartSendsOneEmptyPostAtOnceAndReloads(t *testing.T) {
	r := runWsAct(t, map[string]any{"buttons": actButtons("0"), "click": 2})
	if len(r.Asked) != 0 || len(r.Calls) != 1 || r.Reloads != 1 {
		t.Fatalf("start: %+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/workspaces/"+wsB+"/start" || c.Opts.Method != "POST" || c.Opts.Body != "{}" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" ||
		len(c.Opts.Headers) != 2 || c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Headers["X-Cirak-Console-Action"] != "1" {
		t.Errorf("the request: %+v", c)
	}
}

func TestStopAsksFirstSaysWhatIsLostAndKeptAndSendsNothingOnNo(t *testing.T) {
	r := runWsAct(t, map[string]any{"buttons": actButtons("0"), "yes": false})
	if !r.Handled || len(r.Asked) != 1 || len(r.Calls) != 0 || r.Reloads != 0 {
		t.Fatalf("a no: %+v", r)
	}
	for _, want := range []string{"notes", "/tmp", "process", "lost", "files, sessions and downloads are kept"} {
		if !strings.Contains(r.Asked[0], want) {
			t.Errorf("the question lacks %q: %s", want, r.Asked[0])
		}
	}
	if len(r.Labels) != 1 || r.Labels[0][0] != "Stop" || r.Labels[0][1] != "Keep it running" || r.Out != "notes was not stopped." || r.Disabled {
		t.Errorf("the answers, the word of a no, or the button: %v %q %v", r.Labels, r.Out, r.Disabled)
	}
	r = runWsAct(t, map[string]any{"buttons": actButtons("0"), "yes": true})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/workspaces/"+wsB+"/stop" || r.Reloads != 1 {
		t.Errorf("a yes: %+v", r)
	}
}

func TestABusyStopSaysWhySessionsRunningNeverOffersStopAnywayAndOtherwiseShowsIt(t *testing.T) {
	busy := map[string]any{"status": 409, "body": `{"error_code":"CONFLICT","reason":"workspace_busy"}`}
	r := runWsAct(t, map[string]any{"buttons": actButtons("2"), "yes": true, "response": busy})
	if r.Reloads != 0 || r.Disabled || !strings.Contains(r.Out, "A session is running in it") || !r.AnyHidden[1] {
		t.Errorf("a session running: %+v", r)
	}
	r = runWsAct(t, map[string]any{"buttons": actButtons("0"), "yes": true, "response": busy})
	if r.Reloads != 0 || r.Disabled || !strings.Contains(r.Out, "cannot tell from a person") || r.AnyHidden[1] {
		t.Errorf("nothing running: %+v", r)
	}
}

func TestStopAnywayAsksASecondTimeAndSendsItsOwnPost(t *testing.T) {
	r := runWsAct(t, map[string]any{"buttons": actButtons("0"), "click": 1, "yes": false})
	if !r.Handled || len(r.Asked) != 1 || len(r.Calls) != 0 {
		t.Fatalf("a no: %+v", r)
	}
	for _, want := range []string{"notes", "cannot account for", "cut off", "Files, sessions and downloads are kept", "never stopped this way"} {
		if !strings.Contains(r.Asked[0], want) {
			t.Errorf("the second question lacks %q: %s", want, r.Asked[0])
		}
	}
	r = runWsAct(t, map[string]any{"buttons": actButtons("0"), "click": 1, "yes": true})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/workspaces/"+wsB+"/stop-anyway" || r.Calls[0].Opts.Body != "{}" || r.Reloads != 1 {
		t.Errorf("a yes: %+v", r)
	}
}

func TestARefusedActionShowsItsSentenceAndReloadsNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		click    int
		response map[string]any
		want     string
	}{
		{"host full", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_host_full"}`}, "Stop another workspace first"},
		{"start cap", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota"}`}, "Too many starts"},
		{"start cap with its number", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota","detail":{"quota":"starts","max":10}}`}, "10 starts in the last hour are used up"},
		{"no room for a start, in GB", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota","detail":{"quota":"free","free_gib":1,"need_gib":2,"for_start":true}}`}, "The server has 1 GB free; starting this needs 2 GB."},
		{"no room, the count", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota","detail":{"quota":"count","count":8,"max":8}}`}, "The server already has 8 workspaces, the most it may have (8)"},
		{"a detail of a bad shape falls back", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota","detail":{"quota":"free","free_gib":"x","need_gib":2}}`}, "Too many starts"},
		{"a number sent as text falls back", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota","detail":{"quota":"free","free_gib":"5","need_gib":2}}`}, "Too many starts"},
		{"a detail with markup is not shown as markup", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_quota","detail":{"quota":"<img src=x>","max":3}}`}, "Too many starts"},
		{"dormant", 2, map[string]any{"status": 409, "body": `{"reason":"workspace_dormant"}`}, "dormant"},
		{"unavailable", 2, map[string]any{"status": 503, "body": `{"reason":"workspace_unavailable"}`}, "Nothing was changed"},
		{"in use", 1, map[string]any{"status": 409, "body": `{"reason":"workspace_in_use"}`}, "A run Cirak started"},
		{"another closed word", 2, map[string]any{"status": 409, "body": `{"reason":"workspace_cache_full"}`}, "Not done (409, workspace_cache_full)."},
		{"a word of another shape", 2, map[string]any{"status": 500, "body": `{"reason":"<img src=x>"}`}, "Not done (500)."},
		{"no answer", 2, map[string]any{"network": true}, "did not answer"},
		{"the socket not opened", 2, map[string]any{"status": 502, "body": `{"error_code":"UPSTREAM_FAILURE"}`}, "cannot reach the Bridge"},
	} {
		r := runWsAct(t, map[string]any{"buttons": actButtons("0"), "click": tc.click, "yes": true, "response": tc.response})
		if r.Reloads != 0 || r.Disabled || !strings.Contains(r.Out, tc.want) {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
}

func TestTheActionsScriptDoesNothingWithoutAWorkspaceOfTheClosedShapeAnActionOfTheClosedSetOrAnOutput(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"a bad id":    {"buttons": []map[string]any{{"data-act": "start", "data-ws": "ws_../../x", "data-name": "n"}}},
		"no id":       {"buttons": []map[string]any{{"data-act": "start", "data-name": "n"}}},
		"another act": {"buttons": []map[string]any{{"data-act": "delete", "data-ws": wsB, "data-name": "n"}}},
		"clear-cache": {"buttons": []map[string]any{{"data-act": "clear-cache", "data-ws": wsB, "data-name": "n"}}},
		"no output":   {"buttons": actButtons("0"), "noOut": true, "click": 2},
		"no button":   {"buttons": []map[string]any{}},
	} {
		cfg["yes"] = true
		if r := runWsAct(t, cfg); r.Handled || len(r.Calls) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
