package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// WS-DELETE-2 (ADR-038 A14 slice 3): the page of one workspace has a Remove part: the closed text of A14 section 3 and, when the console's removal is on, a field for the workspace's ID and
// a button that stays disabled until the ID is typed.

type removeWorkspaces struct {
	*fakeWorkspaces
	on      bool
	stashes int
	known   bool
	note    string
}

func (r *removeWorkspaces) WorkspaceStashes(string) (int, bool) { return r.stashes, r.known }
func (r *removeWorkspaces) RemovalNote(string) string           { return r.note }

func (r *removeWorkspaces) RemoveOn() bool { return r.on }

func removeSrc(on bool) *removeWorkspaces {
	return &removeWorkspaces{fakeWorkspaces: &fakeWorkspaces{model: wsModel()}, on: on}
}

var removeButtonRe = regexp.MustCompile(`<button class="btn btn--danger" type="button" id="ws-remove" data-ws="(ws_[a-z2-7]{26})" disabled>Remove workspace</button>`)

func TestThePageOfAWorkspaceShowsWhatARemovalKeepsAndLosesAndAFieldForTheID(t *testing.T) {
	body := wsGet(t, removeSrc(true), "/workspaces/"+wsB).Body.String()
	if m := removeButtonRe.FindStringSubmatch(body); m == nil || m[1] != wsB {
		t.Fatalf("no disabled remove button for the workspace:\n%s", body)
	}
	for _, want := range []string{"<h2>Remove this workspace</h2>", "<strong>Kept:</strong>", "git bundle of every branch", "the diff of the working tree", "session transcripts",
		"<strong>Lost:</strong>", "stashes", "the reflog", "caches and downloads", "The sessions of the workspace are archived.", "its clone and its registry entry stay",
		`id="ws-remove-id"`, "type its ID, <code>" + wsB + "</code>", `id="ws-remove-out" role="status"`, `<script src="/dashboard-workspaces.js"></script>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

func TestARunningWorkspaceMayBeRemovedToo(t *testing.T) {
	if body := wsGet(t, removeSrc(true), "/workspaces/"+wsA).Body.String(); !removeButtonRe.MatchString(body) {
		t.Errorf("a running workspace has no remove button (the removal stops it first)")
	}
}

func TestTheRemoveButtonIsAbsentWhenTheConsoleCannotRemoveOrTheDaemonDoesNotAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		src      WorkspacesSource
		note     string
	}{
		{"the socket is off", wsB, removeSrc(false), "cirak workspace delete " + wsB + " --ticket"},
		{"the daemon does not know the workspace", wsC, removeSrc(true), "cannot be removed from here"},
		{"a source without the switch", wsB, &fakeWorkspaces{model: wsModel()}, ""},
	} {
		body := wsGet(t, tc.src, "/workspaces/"+tc.id).Body.String()
		if strings.Contains(body, `id="ws-remove"`) || strings.Contains(body, `id="ws-remove-id"`) || strings.Contains(body, "dashboard-workspaces.js") {
			t.Errorf("%s: a button or a script is on the page", tc.name)
		}
		if tc.note != "" && !strings.Contains(body, tc.note) {
			t.Errorf("%s: the page lacks %q", tc.name, tc.note)
		}
		if tc.note == "" && strings.Contains(body, "Remove this workspace") {
			t.Errorf("%s: the part is on the page", tc.name)
		}
	}
}

func TestThePageNamesNoPathNorContainerInTheRemovePart(t *testing.T) {
	body := wsGet(t, removeSrc(true), "/workspaces/"+wsB).Body.String()
	i := strings.Index(body, "Remove this workspace")
	if i < 0 {
		t.Fatal("no remove part")
	}
	part := body[i:]
	for _, bad := range []string{"/var/", "/home/", "cirak-ws-", "docker", "/run/"} {
		if strings.Contains(part, bad) {
			t.Errorf("the remove part names %q", bad)
		}
	}
}

const removeNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = []; let reloads = 0; const assigned = []; let confirms = 0;
function el(id, attrs) {
  return { id, attrs: attrs || {}, disabled: !!(attrs && attrs.startDisabled), value: '', textContent: '', handlers: {},
    getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } };
}
const els = {};
els['ws-remove'] = el('ws-remove', cfg.button === undefined ? {} : cfg.button); els['ws-remove'].disabled = true;
els['ws-remove-id'] = el('ws-remove-id', {});
els['ws-remove-out'] = el('ws-remove-out', {});
const document = { getElementById(id) { return (id === 'ws-remove' && cfg.nobutton) ? null : (els[id] || null); } };
const window = { location: { reload() { reloads++; }, assign(u) { assigned.push(u); } }, confirm() { confirms++; return true; } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'window', 'fetch', 'console', src)(document, window, fetch, { log() {}, error() {}, warn() {} });
(async () => {
  const b = els['ws-remove'], i = els['ws-remove-id'];
  const states = [];
  for (const typed of (cfg.typed || [])) {
    i.value = typed; if (i.handlers.input) { i.handlers.input(); } states.push(b.disabled);
  }
  if (cfg.force && b.handlers.click) { b.handlers.click(); }
  else if (!b.disabled && b.handlers.click) { b.handlers.click(); }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, reloads, assigned, confirms, states, out: els['ws-remove-out'].textContent, disabled: b.disabled }));
})();
`

type removeRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Reloads  int
	Assigned []string
	Confirms int
	States   []bool
	Out      string
	Disabled bool
}

func runRemoveScript(t *testing.T, cfg map[string]any) removeRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the workspace script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(removeNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptWorkspaces, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r removeRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func removeButton() map[string]any { return map[string]any{"data-ws": wsB} }

func TestTheRemoveButtonIsEnabledOnlyWhileTheExactIDIsTyped(t *testing.T) {
	r := runRemoveScript(t, map[string]any{"button": removeButton(), "typed": []string{"x", wsB[:len(wsB)-1], wsB + " ", strings.ToUpper(wsB), wsB, wsB[1:], ""}})
	want := []bool{true, true, true, true, false, true, true}
	if len(r.States) != len(want) {
		t.Fatalf("states %v", r.States)
	}
	for i := range want {
		if r.States[i] != want[i] {
			t.Errorf("after typing #%d the button's disabled is %v, want %v (%v)", i, r.States[i], want[i], r.States)
		}
	}
}

func TestARemovalSendsOnePostWithTheTypedIDAsItsConfirmationAndGoesToTheList(t *testing.T) {
	r := runRemoveScript(t, map[string]any{"button": removeButton(), "typed": []string{wsB}})
	if len(r.Calls) != 1 || r.Reloads != 0 || len(r.Assigned) != 1 || r.Assigned[0] != "/workspaces" {
		t.Fatalf("a typed ID: %+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/workspaces/"+wsB+"/remove" || c.Opts.Method != "POST" || c.Opts.Body != `{"confirm":"`+wsB+`"}` || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("the request: %+v", c)
	}
	if len(c.Opts.Headers) != 2 || c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Headers["X-Cirak-Console-Action"] != "1" {
		t.Errorf("headers: %v", c.Opts.Headers)
	}
}

func TestARemovalWithAnotherIDTypedSendsNothingEvenIfTheClickIsForced(t *testing.T) {
	r := runRemoveScript(t, map[string]any{"button": removeButton(), "typed": []string{wsA}, "force": true})
	if len(r.Calls) != 0 || len(r.Assigned) != 0 {
		t.Errorf("a wrong ID sent a request: %+v", r)
	}
}

func TestARefusedRemovalShowsItsSentenceAndLeavesThePageAndTheButtonOffUntilTyped(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response map[string]any
		want     string
	}{
		{"stashes", map[string]any{"status": 409, "body": `{"error_code":"CONFLICT","reason":"workspace_has_stashes"}`}, "stashes"},
		{"over the bound", map[string]any{"status": 409, "body": `{"reason":"workspace_export_over_bound"}`}, "over its bound"},
		{"busy", map[string]any{"status": 409, "body": `{"reason":"workspace_busy"}`}, "Nothing was removed"},
		{"storage with a 503", map[string]any{"status": 503, "body": `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_storage"}`}, "Try again"},
		{"the export failed (FIX-OLD-REMOVE)", map[string]any{"status": 503, "body": `{"error_code":"UPSTREAM_FAILURE","reason":"export_failed"}`}, "No export could be made. Nothing was removed."},
		{"the sessions did not archive", map[string]any{"status": 503, "body": `{"reason":"archive_failed"}`}, "Sessions did not archive. Nothing was removed."},
		{"the record was not written", map[string]any{"status": 503, "body": `{"reason":"record_failed"}`}, "The record was not written. Nothing was removed."},
		{"another closed word", map[string]any{"status": 409, "body": `{"reason":"workspace_export_unverified"}`}, "Not removed (409, workspace_export_unverified)."},
		{"a word of another shape", map[string]any{"status": 500, "body": `{"reason":"<img src=x>"}`}, "Not removed (500)."},
		{"no answer", map[string]any{"network": true}, "may still be running"},
		{"the socket not opened", map[string]any{"status": 502, "body": `{"error_code":"UPSTREAM_FAILURE"}`}, "cirak workspace delete " + wsB},
	} {
		r := runRemoveScript(t, map[string]any{"button": removeButton(), "typed": []string{wsB}, "response": tc.response})
		if len(r.Assigned) != 0 || r.Reloads != 0 || !r.Disabled || !strings.Contains(r.Out, tc.want) {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
}

func TestARemovalRefusalWithAClosedReasonIsNeverTakenForAnUnreachableBridge(t *testing.T) {
	r := runRemoveScript(t, map[string]any{"button": removeButton(), "typed": []string{wsB}, "response": map[string]any{"status": 503, "body": `{"reason":"workspace_unavailable"}`}})
	if strings.Contains(r.Out, "cannot reach") || !strings.Contains(r.Out, "workspace_unavailable") {
		t.Errorf("a refusal the Bridge made is said as unreachable: %q", r.Out)
	}
}

func TestTheRemoveScriptDoesNothingWithoutAWorkspaceOfTheClosedShape(t *testing.T) {
	for name, b := range map[string]map[string]any{"a bad id": {"data-ws": "ws_../../x"}, "no id": {}} {
		r := runRemoveScript(t, map[string]any{"button": b, "typed": []string{wsB}, "force": true})
		if len(r.Calls) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestThePageSaysHowManyStashesAndWhatIsNotExportedBeforeTheIDIsTyped(t *testing.T) {
	for name, tc := range map[string]struct {
		n     int
		known bool
		want  string
	}{
		"none":    {0, true, "<strong>Stashes:</strong> none."},
		"one":     {1, true, "1 stash: a removal is refused until it is applied or dropped."},
		"several": {3, true, "3 stashes: a removal is refused until they are applied or dropped."},
		"unknown": {0, false, "could not be counted here"},
	} {
		src := removeSrc(true)
		src.stashes, src.known = tc.n, tc.known
		body := wsGet(t, src, "/workspaces/"+wsB).Body.String()
		i, j := strings.Index(body, tc.want), strings.Index(body, `id="ws-remove-id"`)
		if i < 0 || j < 0 || i > j {
			t.Errorf("%s: %q is not on the page before the field", name, tc.want)
		}
	}
	body := wsGet(t, removeSrc(true), "/workspaces/"+wsB).Body.String()
	for _, want := range []string{"changes inside a nested repository", "special files (pipes, sockets, devices)"} {
		if i, j := strings.Index(body, want), strings.Index(body, `id="ws-remove-id"`); i < 0 || i > j {
			t.Errorf("the page does not say %q before the field", want)
		}
	}
}

func TestThePageSaysARemovalIsRunningOrWasGivenBack(t *testing.T) {
	src := removeSrc(true)
	src.note = "An earlier removal of this workspace did not finish (the Bridge stopped in it)."
	if body := wsGet(t, src, "/workspaces/"+wsB).Body.String(); !strings.Contains(body, "did not finish") {
		t.Error("the note is not on the page")
	}
	if body := wsGet(t, removeSrc(true), "/workspaces/"+wsB).Body.String(); strings.Contains(body, "did not finish") {
		t.Error("a note with none to say")
	}
}

// FIX-2761 (A's P3 in #2763): the three words of a failed removal's step are in the page script, whatever the host: the behaviour test above needs node and skips without it, so a
// mutant that drops a word survived on a host without node. This one reads the embedded script and needs nothing. (The file is at its byte cap, D112: the test is in the test file.)
func TestTheRemoveScriptHasTheSentenceOfEveryStepOfAFailedRemoval(t *testing.T) {
	b, err := assets.ReadFile("assets/" + scriptWorkspaces)
	if err != nil {
		t.Fatal(err)
	}
	for word, sentence := range map[string]string{
		"export_failed":  "No export could be made.",
		"archive_failed": "Sessions did not archive.",
		"record_failed":  "The record was not written.",
	} {
		if !strings.Contains(string(b), word+": '"+sentence+"'") {
			t.Errorf("the script has no sentence for %s", word)
		}
	}
}
