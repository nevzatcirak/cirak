package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// LIMITS-FORM: dashboard-projects.js run unmodified in node with a fake DOM. One submit sends ONE POST of the five whole numbers (an empty field is 0) with the console's action header, and
// reloads on success; a refusal shows plain words with the numbers the Bridge named, and says that nothing was saved; a bad field sends nothing.

const plNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = []; let reloads = 0;
function el(id, attrs) {
  return { id, attrs: attrs || {}, disabled: false, hidden: true, value: '', textContent: '', handlers: {},
    getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
const els = {};
els['pl-form'] = el('pl-form', cfg.noProject ? {} : { 'data-project': cfg.project === undefined ? 'api' : cfg.project });
els['pl-result'] = el('pl-result'); els['pl-go'] = el('pl-go');
const names = ['memory_mib', 'cpus', 'pids', 'disk_gib', 'max_runs', 'max_workspaces'];
els['pl-form'].elements = {};
names.forEach(n => { const e = el('f-' + n); e.value = (cfg.values || {})[n] === undefined ? '' : String(cfg.values[n]); els['pl-form'].elements[n] = e; });
const document = { getElementById(id) { return els[id] || null; } };
const window = { location: { reload() { reloads++; } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const f = els['pl-form'];
  const handled = !!f.handlers.submit;
  let prevented = false;
  if (handled) { f.handlers.submit({ preventDefault() { prevented = true; } }); }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, reloads, handled, prevented, shown: !els['pl-go'].hidden, out: els['pl-result'].textContent, disabled: els['pl-go'].disabled }));
})();
`

type plRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Reloads            int
	Handled, Prevented bool
	Shown, Disabled    bool
	Out                string
}

func runPlScript(t *testing.T, cfg map[string]any) plRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the projects script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(plNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptProjects, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r plRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestTheLimitsFormSendsOnePostOfTheSixNumbersAndReloads(t *testing.T) {
	r := runPlScript(t, map[string]any{"values": map[string]any{"memory_mib": 3072, "cpus": 2, "disk_gib": " 10 ", "max_workspaces": 2}})
	if !r.Handled || !r.Prevented || !r.Shown || len(r.Calls) != 1 || r.Reloads != 1 {
		t.Fatalf("%+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/projects/api/limits" || c.Opts.Method != "POST" || c.Opts.Body != `{"memory_mib":3072,"cpus":2,"pids":0,"disk_gib":10,"max_runs":0,"max_workspaces":2}` || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("the request: %+v", c)
	}
	if len(c.Opts.Headers) != 2 || c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Headers["X-Cirak-Console-Action"] != "1" {
		t.Errorf("headers: %v", c.Opts.Headers)
	}
}

func TestAFieldThatIsNotAWholeNumberSendsNothing(t *testing.T) {
	for _, v := range []any{"1.5", "-1", "1e3", "abc", "0x10", "1234567890"} {
		r := runPlScript(t, map[string]any{"values": map[string]any{"cpus": v}})
		if len(r.Calls) != 0 || r.Reloads != 0 || !strings.Contains(r.Out, "Nothing was saved") {
			t.Errorf("%v: %+v", v, r)
		}
	}
}

func TestARefusalIsSaidInPlainWordsWithTheNumbers(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		must   []string
	}{
		{400, `{"error_code":"INVALID_INPUT","reason":"over_ceiling","field":"memory_mib","limit":6144}`, []string{"memory", "ceiling of 6144 MiB"}},
		{400, `{"error_code":"INVALID_INPUT","reason":"over_ceiling","field":"cpus","limit":4}`, []string{"CPUs", "ceiling of 4."}},
		{400, `{"error_code":"INVALID_INPUT","reason":"below_floor","field":"memory_mib","limit":512}`, []string{"The memory must be at least 512 MiB for a workspace to work"}},
		{400, `{"error_code":"INVALID_INPUT","reason":"below_floor","field":"pids","limit":64}`, []string{"The processes must be at least 64 for a workspace to work"}},
		{400, `{"error_code":"INVALID_INPUT","reason":"host_full","limit":12288,"need":14336}`, []string{"would need 14336 MiB of memory together and the host allows 12288 MiB", "reaches only a workspace made afterwards"}},
		{400, `{"error_code":"INVALID_INPUT","reason":"disk_full","field":"disk_gib","limit":90,"need":120}`, []string{"would have 120 GiB of disk; the host allows 90 GiB", "delete a workspace"}}, // SPLIT-1
		{400, `{"error_code":"INVALID_INPUT","reason":"no_template"}`, []string{"workspace.default_template"}},
		{403, `{"error_code":"FORBIDDEN","reason":"limits_disabled"}`, []string{"no limits to set"}},
		{404, `{"error_code":"NOT_FOUND","reason":"project_unknown"}`, []string{"Reload"}},
		{400, `{"error_code":"INVALID_INPUT","reason":"range"}`, []string{"whole number"}},
		{502, ``, []string{"cannot reach the Bridge"}},
		{403, `{"reason":"csrf"}`, []string{"Refused (403, csrf)"}},
		{400, `{"error_code":"INVALID_INPUT","reason":"over_ceiling","field":"<b>x</b>","limit":"<b>"}`, []string{"Refused (400, over_ceiling)"}},
	} {
		r := runPlScript(t, map[string]any{"response": map[string]any{"status": c.status, "body": c.body}})
		if len(r.Calls) != 1 || r.Reloads != 0 || r.Disabled || !strings.Contains(r.Out, "Nothing was saved") {
			t.Errorf("%s: %+v", c.body, r)
		}
		for _, m := range c.must {
			if !strings.Contains(r.Out, m) {
				t.Errorf("%s: %q lacks %q", c.body, r.Out, m)
			}
		}
	}
	r := runPlScript(t, map[string]any{"response": map[string]any{"network": true}})
	if !strings.Contains(r.Out, "did not answer") || r.Disabled {
		t.Errorf("a network error: %+v", r)
	}
}

func TestTheScriptDoesNothingWithoutAGoodProjectName(t *testing.T) {
	for _, p := range []string{"../x", "API", "a b", ""} {
		r := runPlScript(t, map[string]any{"project": p})
		if r.Handled {
			t.Errorf("%q handled the form", p)
		}
	}
	if r := runPlScript(t, map[string]any{"noProject": true}); r.Handled {
		t.Error("no project name: handled")
	}
}

// Review #2036 P2-1: the script takes the registry's names (dots, underscores, up to 64 characters) and nothing else.
func TestTheScriptTakesTheNamesOfTheRegistryAndNoOther(t *testing.T) {
	for _, n := range []string{"my.repo", "my_repo", "a", "a..b", "a" + strings.Repeat("b", 63)} {
		r := runPlScript(t, map[string]any{"project": n, "values": map[string]any{"cpus": 1}})
		if !r.Handled || len(r.Calls) != 1 || r.Calls[0].URL != "/projects/"+n+"/limits" {
			t.Errorf("%q: %+v", n, r)
		}
	}
	for _, n := range []string{"", ".x", "-x", "A", "a b", "a/b", "..", "a" + strings.Repeat("b", 64)} {
		if r := runPlScript(t, map[string]any{"project": n, "values": map[string]any{"cpus": 1}}); r.Handled || len(r.Calls) != 0 {
			t.Errorf("%q: %+v", n, r)
		}
	}
}
