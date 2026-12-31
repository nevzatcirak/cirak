package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// AGENT-ARCHIVE-BTN (ADR-022 A2 6), as ARCHIVE-PAGES (#2722, D213) left it: the project's page offers no archive of its own (G-Archive and G-Cleanup do, archive_pages_test.go), and
// dashboard-agents.js archives the rows of those pages one after another, nothing typed.

const archWS = "ws_abcdefghijklmnopqrstuvwxyz"

func archModel(on bool, ws ...ProjectWorkspaceRow) ProjectPagesModel {
	m := agentsModel(ws...)
	m.ArchiveOn = on
	return m
}

func TestNoArchiveColumnWithoutTheSocketOrAnIDOfItsShapeAndNoScriptWithoutAButton(t *testing.T) {
	for name, m := range map[string]ProjectPagesModel{
		"the socket off":         archModel(false, ProjectWorkspaceRow{Name: "main", State: "stopped", ID: archWS, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}}),
		"no ID":                  archModel(true, ProjectWorkspaceRow{Name: "main", State: "stopped", Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}}),
		"an ID of another shape": archModel(true, ProjectWorkspaceRow{Name: "main", State: "stopped", ID: `ws_x" onclick="1`, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}}),
	} {
		_, body := getProjects(t, m, "/projects/api")
		if strings.Contains(body, `<th scope="col">Archive</th>`) || strings.Contains(body, "data-arch") || strings.Contains(body, "dashboard-agents.js") || strings.Contains(body, "onclick") {
			t.Errorf("%s: an archive column or script", name)
		}
	}
	_, body := getProjects(t, archModel(true, ProjectWorkspaceRow{Name: "b", State: "running", ID: archWS, Agents: []ProjectAgentRow{{Name: "a2", Directory: "/work/a2"}}}), "/projects/api")
	if strings.Contains(body, "dashboard-agents.js") || strings.Contains(body, "data-arch") {
		t.Error("a running workspace: an archive or its script on the project's page")
	}
	_, body = getProjects(t, archModel(true, ProjectWorkspaceRow{Name: "b", State: "stopped", ID: archWS}), "/projects/api")
	if !strings.Contains(body, `<li class="arow"><span class="label">No agent yet.</span></li>`) {
		t.Error("an empty workspace says it has no agent")
	}
	_, list := getProjects(t, archModel(true, ProjectWorkspaceRow{Name: "main", State: "stopped", ID: archWS, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}}), "/projects")
	if strings.Contains(list, "data-arch") || strings.Contains(list, "dashboard-agents.js") {
		t.Error("the list of projects offers an archive")
	}
}

const archNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
function el(attrs) { return { attrs: attrs || {}, disabled: false, textContent: '', handlers: {}, kids: {},
  getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; },
  querySelector(s) { return this.kids[s] || null; } }; }
const rows = (cfg.rows || []).map((a, i) => { const li = el(a); li.kids['[data-arch-out]'] = el({});
  if (cfg.ticks) { const t = el({}); t.checked = !!cfg.ticks[i]; li.kids['[data-arch-tick]'] = t; } return li; });
const list = el({ 'data-words': JSON.stringify(cfg.words || {}) });
list.querySelectorAll = s => s === '[data-arch-row]' ? rows : [];
const go = el({}), end = el({});
const document = { querySelector(s) { return s === 'button[data-arch-go]' ? (cfg.noButton ? null : go) : s === '[data-arch-list]' ? list : s === '[data-arch-end]' ? end : null; } };
let n = 0;
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = (cfg.responses || [])[n++] || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, {}, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const handled = !!go.handlers.click;
  (cfg.flip || []).forEach(i => { const t = rows[i].kids['[data-arch-tick]']; t.checked = !t.checked; if (t.handlers.change) { t.handlers.change(); } });
  const before = { text: go.textContent, disabled: go.disabled };
  if (handled && !cfg.noClick) { go.handlers.click(); if (cfg.twice) { go.handlers.click(); } }
  await new Promise(r => setTimeout(r, 50));
  console.log(JSON.stringify({ calls, handled, outs: rows.map(r => r.kids['[data-arch-out]'].textContent), end: end.textContent, disabled: go.disabled, before, ticksOff: rows.map(r => (r.kids['[data-arch-tick]'] || {}).disabled === true) }));
})();
`

type archRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Handled  bool
	Outs     []string
	End      string
	Disabled bool
	Before   struct {
		Text     string
		Disabled bool
	}
	TicksOff []bool
}

func runArchScript(t *testing.T, cfg map[string]any) archRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the archive script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(archNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptAgents, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r archRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

var (
	archTestWords = map[string]string{"working": "W", "done": "Archived", "no": "Not archived", "quiet": "No answer", "bridge": "No Bridge", "end": "Done.",
		"workspace_agent_nested_repo": "It has work that git does not see: a repository inside its folder.", "workspace_not_stopped": "Stop it first."}
	archTwo = []map[string]string{{"data-ws": archWS, "data-agent": "a1"}, {"data-ws": archWS, "data-agent": "a2"}}
)

// One click archives the rows one after another, each with ONE POST of {"confirm":<agent>} to its archive path with the console's action header; nothing is typed.
func TestTheArchiveScriptArchivesTheRowsOneAfterAnother(t *testing.T) {
	r := runArchScript(t, map[string]any{"rows": archTwo, "words": archTestWords, "twice": true})
	if !r.Handled || len(r.Calls) != 2 || !r.Disabled {
		t.Fatalf("%+v", r)
	}
	for i, ag := range []string{"a1", "a2"} {
		c := r.Calls[i]
		if c.URL != "/workspaces/"+archWS+"/agents/"+ag+"/archive" || c.Opts.Method != "POST" || c.Opts.Body != `{"confirm":"`+ag+`"}` || c.Opts.Headers["X-Cirak-Console-Action"] != "1" ||
			c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
			t.Errorf("call %d %+v", i, c)
		}
	}
	if r.Outs[0] != "Archived" || r.Outs[1] != "Archived" || r.End != "Done." {
		t.Errorf("after: %+v", r)
	}
	for _, bad := range []map[string]string{{"data-ws": "ws_x", "data-agent": "a1"}, {"data-ws": archWS, "data-agent": "A1"}, {"data-ws": archWS, "data-agent": "../x"}} {
		if r := runArchScript(t, map[string]any{"rows": []map[string]string{bad}, "words": archTestWords}); r.Handled || len(r.Calls) != 0 {
			t.Errorf("a row of another shape %v: %+v", bad, r)
		}
	}
	if r := runArchScript(t, map[string]any{"rows": archTwo, "words": archTestWords, "noButton": true}); r.Handled || len(r.Calls) != 0 {
		t.Error("no button, yet a call")
	}
}

// A refused agent says why beside its name, in the page's words, and the next goes on; an unknown reason is named, one of another shape is not echoed; no answer stops the rest.
func TestTheArchiveScriptSaysEachRefusalAndGoesOn(t *testing.T) {
	r := runArchScript(t, map[string]any{"rows": archTwo, "words": archTestWords, "responses": []map[string]any{{"status": 409, "body": `{"reason":"workspace_agent_nested_repo"}`}, {"status": 200, "body": "{}"}}})
	if len(r.Calls) != 2 || r.Outs[0] != "It has work that git does not see: a repository inside its folder." || r.Outs[1] != "Archived" || r.End != "Done." {
		t.Errorf("a refusal and the next: %+v", r)
	}
	for body, want := range map[string]string{`{"reason":"workspace_new_word"}`: "Not archived (409, workspace_new_word)", `{"reason":"<b>x</b>"}`: "Not archived (409)", `{"reason":"done"}`: "Not archived (409)"} {
		if r := runArchScript(t, map[string]any{"rows": archTwo[:1], "words": archTestWords, "responses": []map[string]any{{"status": 409, "body": body}}}); r.Outs[0] != want {
			t.Errorf("%s: %q", body, r.Outs[0])
		}
	}
	if r := runArchScript(t, map[string]any{"rows": archTwo[:1], "words": archTestWords, "responses": []map[string]any{{"status": 502, "body": ""}}}); r.Outs[0] != "No Bridge" {
		t.Errorf("the Bridge unreachable: %q", r.Outs[0])
	}
	r = runArchScript(t, map[string]any{"rows": archTwo, "words": archTestWords, "responses": []map[string]any{{"network": true}}})
	if len(r.Calls) != 1 || r.Outs[0] != "No answer" || r.Outs[1] != "" || r.End != "" {
		t.Errorf("no answer: %+v", r)
	}
}

// FIX-2847 (D235): the yes covers exactly the ticked rows. A row without a box (the one agent of G-Archive) is archived as before; a box that is not ticked is left; the button's words
// count the ticked ones as the person ticks, and with none it waits; once started, the boxes no longer change.
func TestTheArchiveScriptArchivesOnlyTheTickedRows(t *testing.T) {
	words := map[string]string{"done": "Archived", "end": "Done.", "go0": "Tick some", "go1": "Archive 1 agent", "goN": "Archive {n} agents"}
	three := append(append([]map[string]string{}, archTwo...), map[string]string{"data-ws": archWS, "data-agent": "a3"})
	r := runArchScript(t, map[string]any{"rows": three, "words": words, "ticks": []bool{true, false, true}})
	if len(r.Calls) != 2 || r.Calls[0].URL != "/workspaces/"+archWS+"/agents/a1/archive" || r.Calls[1].URL != "/workspaces/"+archWS+"/agents/a3/archive" {
		t.Fatalf("not the ticked ones: %+v", r.Calls)
	}
	if r.Outs[1] != "" || r.Outs[0] != "Archived" || r.Outs[2] != "Archived" || r.End != "Done." {
		t.Errorf("after: %+v", r)
	}
	if r.TicksOff[0] != true || r.TicksOff[1] != true {
		t.Errorf("the boxes still change after the start: %v", r.TicksOff)
	}
	// ticking and unticking say the count; none ticked: the button waits and a click does nothing
	r = runArchScript(t, map[string]any{"rows": three, "words": words, "ticks": []bool{true, false, false}, "flip": []int{1, 2}, "noClick": true})
	if r.Before.Text != "Archive 3 agents" || r.Before.Disabled {
		t.Errorf("three ticked: %+v", r.Before)
	}
	r = runArchScript(t, map[string]any{"rows": three, "words": words, "ticks": []bool{true, false, false}, "flip": []int{0}, "noClick": true})
	if r.Before.Text != "Tick some" || !r.Before.Disabled {
		t.Errorf("none ticked: %+v", r.Before)
	}
	r = runArchScript(t, map[string]any{"rows": three, "words": words, "ticks": []bool{false, true, true}, "flip": []int{2}, "noClick": true})
	if r.Before.Text != "Archive 1 agent" || r.Before.Disabled {
		t.Errorf("one ticked: %+v", r.Before)
	}
	if r := runArchScript(t, map[string]any{"rows": three, "words": words, "ticks": []bool{false, false, false}}); len(r.Calls) != 0 || r.End != "" || r.Disabled {
		t.Errorf("none ticked, yet a call: %+v", r.Calls)
	}
}
