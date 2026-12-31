package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// AGENT-ARCHIVE-BTN (ADR-022 A2 6): the agents card of one project's page offers the archive of an agent, only when the console's workspaces socket is on, only in a stopped workspace and
// only for an agent of its own directory. The confirm says what the export does not keep before the person types the name; the page loads dashboard-agents.js only when a button is there.

const archWS = "ws_abcdefghijklmnopqrstuvwxyz"

func archModel(on bool, ws ...ProjectWorkspaceRow) ProjectPagesModel {
	m := agentsModel(ws...)
	m.ArchiveOn = on
	return m
}

func TestTheArchiveButtonIsOfferedOnlyInAStoppedWorkspaceForAnAgentOfItsOwnDirectory(t *testing.T) {
	_, body := getProjects(t, archModel(true,
		ProjectWorkspaceRow{Name: "main", State: "stopped", ID: archWS, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}},
		ProjectWorkspaceRow{Name: "b", State: "running", ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Agents: []ProjectAgentRow{{Name: "a2", Directory: "/work/a2"}}},
		ProjectWorkspaceRow{Name: "c", State: "stopped", ID: "ws_cccccccccccccccccccccccccc", Agents: []ProjectAgentRow{{Name: "main", Directory: "/work"}}},
	), "/projects/api")
	for _, want := range []string{
		`<button class="btn" type="button" data-arch data-ws="` + archWS + `" data-agent="a1" disabled>Archive a1</button>`,
		`<label for="ar-` + archWS + `-a1">Type a1 to archive it</label>`,
		`<input id="ar-` + archWS + `-a1" class="input" type="text" data-arch-in`,
		`data-arch-out role="status"`,
		"<strong>Not kept:</strong> the files git ignores (an .env, build outputs, caches), linked worktrees, hooks, the reflog, the repository&#39;s own configuration", // LANG-2b: the apostrophe of a catalogue text is escaped
		`: Stop the workspace first.</p>`,
		`<script src="/dashboard-agents.js"></script>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "Made before agents") {
		t.Error("the sentence nobody understands is back")
	}
	if strings.Count(body, "data-arch ") != 1 || strings.Contains(body, `data-agent="a2"`) || strings.Contains(body, `data-agent="main"`) {
		t.Error("a button where none belongs")
	}
	// the not-kept list comes before the field the name is typed in
	if i, j := strings.Index(body, "<strong>Not kept:</strong>"), strings.Index(body, "data-arch-in"); i < 0 || j < 0 || i > j {
		t.Error("the list of what is not kept is not before the typed name")
	}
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
	if !strings.Contains(body, "Stop the workspace first.") || strings.Contains(body, "dashboard-agents.js") {
		t.Error("a running workspace: the sentence and no script")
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
function el(attrs) { return { attrs: attrs || {}, disabled: false, value: '', textContent: '', handlers: {}, parentNode: null,
  getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } }; }
const inp = el({}), out = el({});
const b = el(cfg.button); b.disabled = true;
const box = { querySelector(s) { return s === '[data-arch-in]' ? inp : s === '[data-arch-out]' ? out : null; } };
b.parentNode = box;
const document = { querySelectorAll(s) { return s === 'button[data-arch]' ? [b] : []; } };
const window = {};
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const handled = !!b.handlers.click;
  const states = [];
  if (handled) {
    for (const v of cfg.typed || []) { inp.value = v; inp.handlers.input(); states.push(b.disabled); }
    b.handlers.click();
  }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, handled, states, out: out.textContent, disabled: b.disabled }));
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
	States   []bool
	Out      string
	Disabled bool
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

var archButton = map[string]string{"data-ws": archWS, "data-agent": "a1"}

// The button stays disabled until the agent's name is typed exactly; a click then sends ONE POST of {"confirm":"a1"} to the agent's archive path with the console's action header.
func TestTheArchiveScriptSendsOnePOSTOnlyAfterTheNameIsTyped(t *testing.T) {
	r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a", "A1", "a1 ", "a1"}})
	if !r.Handled || len(r.States) != 4 || !r.States[0] || !r.States[1] || !r.States[2] || r.States[3] {
		t.Fatalf("the button's state while typing: %+v", r)
	}
	if len(r.Calls) != 1 {
		t.Fatalf("calls %+v", r.Calls)
	}
	c := r.Calls[0]
	if c.URL != "/workspaces/"+archWS+"/agents/a1/archive" || c.Opts.Method != "POST" || c.Opts.Body != `{"confirm":"a1"}` || c.Opts.Headers["X-Cirak-Console-Action"] != "1" ||
		c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("the call %+v", c)
	}
	if !strings.Contains(r.Out, "Archived.") || !strings.Contains(r.Out, "workspace.artifact_dir") || !strings.Contains(r.Out, archWS+"/") || !r.Disabled {
		t.Errorf("after the archive: %q disabled %v", r.Out, r.Disabled)
	}
	if r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a2"}}); len(r.Calls) != 0 {
		t.Errorf("another name sent: %+v", r.Calls)
	}
	for _, bad := range []map[string]string{{"data-ws": "ws_x", "data-agent": "a1"}, {"data-ws": archWS, "data-agent": "A1"}, {"data-ws": archWS, "data-agent": "../x"}} {
		if r := runArchScript(t, map[string]any{"button": bad, "typed": []string{bad["data-agent"]}}); r.Handled || len(r.Calls) != 0 {
			t.Errorf("a button of another shape %v: %+v", bad, r)
		}
	}
}

// A refusal says its reason in plain words, and lets the person try again; an unknown reason is named, an answer that is not of the closed shape is not echoed.
func TestTheArchiveScriptSaysEachRefusalInPlainWords(t *testing.T) {
	for reason, want := range map[string]string{
		"workspace_not_stopped":       "stop it first",
		"workspace_agent_changed":     "changed after the export",
		"workspace_agent_nested_repo": "repository inside it",
		"workspace_has_stashes":       "stashes",
		"workspace_receipt":           "30 minutes",
		"workspace_agent_layout":      "made before agents",
		"workspace_busy":              "busy",
		"workspace_export_off":        "workspace.artifact_dir",
	} {
		r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a1"}, "response": map[string]any{"status": 409, "body": `{"error_code":"CONFLICT","reason":"` + reason + `"}`}})
		if !strings.Contains(r.Out, want) || r.Disabled {
			t.Errorf("%s: %q disabled %v", reason, r.Out, r.Disabled)
		}
	}
	if r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a1"}, "response": map[string]any{"status": 409, "body": `{"reason":"workspace_new_word"}`}}); r.Out != "Not archived (409, workspace_new_word)." {
		t.Errorf("an unknown reason: %q", r.Out)
	}
	if r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a1"}, "response": map[string]any{"status": 409, "body": `{"reason":"<b>x</b>"}`}}); r.Out != "Not archived (409)." {
		t.Errorf("a reason of another shape: %q", r.Out)
	}
	if r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a1"}, "response": map[string]any{"status": 502, "body": ""}}); !strings.Contains(r.Out, "cannot reach the Bridge") {
		t.Errorf("the Bridge unreachable: %q", r.Out)
	}
	if r := runArchScript(t, map[string]any{"button": archButton, "typed": []string{"a1"}, "response": map[string]any{"network": true}}); !strings.Contains(r.Out, "may still be running") || !r.Disabled {
		t.Errorf("no answer: %q disabled %v", r.Out, r.Disabled)
	}
}
