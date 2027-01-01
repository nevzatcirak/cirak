package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// PROJECT-REMOVE: dashboard-remove.js run unmodified in node with a fake DOM. One submit sends ONE POST of `{}` with the console's action header; success says the project is off the list and what stays
// of the clone; a refusal says nothing was removed, with the names the Bridge gave only when they are of the closed shape.

const rmNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
function el(id, attrs) { return { id, attrs: attrs || {}, disabled: false, hidden: true, textContent: '', handlers: {},
  getAttribute(n) { return Object.prototype.hasOwnProperty.call(this.attrs, n) ? this.attrs[n] : null; }, addEventListener(e, f) { this.handlers[e] = f; } }; }
const els = { 'pr-form': el('pr-form', { 'data-project': cfg.project === undefined ? 'api' : cfg.project }), 'pr-result': el('pr-result'), 'pr-go': el('pr-go'), 'pr-back': el('pr-back'), 'pr-cancel': el('pr-cancel'), 'pr-arch': el('pr-arch') };
els['pr-cancel'].hidden = false; // the Cancel link is on the page from the start
const document = { getElementById(id) { return els[id] || null; } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200, body: '{}' };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status, text() { return Promise.resolve(r.body); } });
}
new Function('document', 'fetch', src)(document, fetch);
(async () => {
  const f = els['pr-form'];
  const handled = !!f.handlers.submit;
  if (handled) { f.handlers.submit({ preventDefault() {} }); if (cfg.twice) { f.handlers.submit({ preventDefault() {} }); } }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, handled, shown: !els['pr-go'].hidden, back: !els['pr-back'].hidden, arch: !els['pr-arch'].hidden, cancelGone: els['pr-cancel'].hidden, out: els['pr-result'].textContent, disabled: els['pr-go'].disabled }));
})();
`

type rmRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Handled, Shown, Back, Arch, Disabled, CancelGone bool
	Out                                              string
}

func runRmScript(t *testing.T, cfg map[string]any) rmRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the remove script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(rmNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptRemove, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r rmRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestTheRemoveFormSendsOneEmptyObjectAndSaysWhatStays(t *testing.T) {
	r := runRmScript(t, map[string]any{"response": map[string]any{"status": 200, "body": `{"project":"api","removed":true,"archive":"20261230T120000Z","clone_kept":"clone_kept_failed"}`}})
	if !r.Handled || len(r.Calls) != 1 || r.Shown || !r.Back {
		t.Fatalf("%+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/projects/api/remove" || c.Opts.Method != "POST" || c.Opts.Body != "{}" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" ||
		len(c.Opts.Headers) != 2 || c.Opts.Headers["X-Cirak-Console-Action"] != "1" || c.Opts.Headers["Content-Type"] != "application/json" {
		t.Errorf("the request: %+v", c)
	}
	if !strings.Contains(r.Out, "off the list") || strings.Contains(r.Out, "20261230T120000Z") || !r.Arch || !strings.Contains(r.Out, "could not be removed and stays") {
		t.Errorf("out: %q", r.Out)
	}
	if r = runRmScript(t, map[string]any{"response": map[string]any{"status": 200, "body": `{"removed":true,"archive":"<b>x</b>","clone_kept":"<b>x</b>"}`}}); strings.Contains(r.Out, "stays") || strings.Contains(r.Out, "<b>") || strings.Contains(r.Out, "archived") || r.Arch {
		t.Errorf("an unknown word or stamp is said: %q", r.Out)
	}
	if r = runRmScript(t, map[string]any{"response": map[string]any{"status": 200, "body": `{"removed":true}`}}); r.Arch || strings.Contains(r.Out, "stays") || !strings.Contains(r.Out, "off the list") {
		t.Errorf("no word: %q", r.Out)
	}
}

func TestARefusalToRemoveSaysNothingWasRemovedAndNamesOnlyShapedNames(t *testing.T) {
	r := runRmScript(t, map[string]any{"response": map[string]any{"status": 409, "body": `{"reason":"workspaces_exist","names":["ws-a","<script>","ok.b"]}`}})
	if !strings.Contains(r.Out, "(ws-a, ok.b)") || strings.Contains(r.Out, "<script>") || !strings.Contains(r.Out, "Nothing was removed") || !r.Shown || r.Disabled || r.Back {
		t.Errorf("%+v", r)
	}
	for body, want := range map[string]string{`{"reason":"project_unknown"}`: "no longer knows", `{"reason":"project_busy"}`: "being cloned", `{"reason":"remove_disabled"}`: "not switched on",
		`{"reason":"workspaces_unread"}`: "could not be read", `{"reason":"archive_unavailable"}`: "nowhere to archive", `{"reason":"archive_too_big"}`: "too big to archive", `{"reason":"archive_failed"}`: "could not be archived", `nonsense`: "Refused (500)"} {
		st := 400
		if body == "nonsense" {
			st = 500
		}
		if r = runRmScript(t, map[string]any{"response": map[string]any{"status": st, "body": body}}); !strings.Contains(r.Out, want) || !strings.Contains(r.Out, "Nothing was removed") {
			t.Errorf("%s: %q", body, r.Out)
		}
	}
	if r = runRmScript(t, map[string]any{"response": map[string]any{"network": true}}); !strings.Contains(r.Out, "did not answer") || !strings.Contains(r.Out, "reload") || strings.Contains(r.Out, "Nothing was removed") || r.Disabled {
		t.Errorf("network: %+v", r)
	}
	if r = runRmScript(t, map[string]any{"project": "../x"}); r.Handled {
		t.Error("a bad project name is handled")
	}
}

func TestARefusalForANestedRepositoryNamesItsPathsInAClosedShape(t *testing.T) {
	r := runRmScript(t, map[string]any{"response": map[string]any{"status": 409, "body": `{"reason":"nested_repository","paths":["vendor/lib","<b>x</b>","deps/sub"]}`}})
	if !strings.Contains(r.Out, "(vendor/lib, deps/sub)") || strings.Contains(r.Out, "<b>") || !strings.Contains(r.Out, "repository inside it") || !strings.Contains(r.Out, "Nothing was removed") {
		t.Errorf("%q", r.Out)
	}
	if r = runRmScript(t, map[string]any{"response": map[string]any{"status": 409, "body": `{"reason":"workspaces_exist","names":["ws-a"]}`}}); !strings.Contains(r.Out, "failed workspace counts too") {
		t.Errorf("a failed workspace is not said: %q", r.Out)
	}
}

func TestAtMostTwentyNamesAreSaidAndASecondClickWhileBusySendsNothing(t *testing.T) {
	var names []string
	for i := 0; i < 25; i++ {
		names = append(names, "w"+string(rune('a'+i)))
	}
	nj, _ := json.Marshal(map[string]any{"reason": "workspaces_exist", "names": names})
	r := runRmScript(t, map[string]any{"response": map[string]any{"status": 409, "body": string(nj)}})
	if !strings.Contains(r.Out, "wt") || strings.Contains(r.Out, "wu") {
		t.Errorf("the cap of twenty names: %q", r.Out)
	}
	if r = runRmScript(t, map[string]any{"twice": true}); len(r.Calls) != 1 {
		t.Errorf("a second click sent %d requests", len(r.Calls))
	}
}

// LIVE-EYES-31 item 2 (#3040): once the project is off the list, "Cancel" leads to a page that is gone: it goes with the button "Remove"; after a refusal it stays.
func TestTheCancelLinkGoesWhenTheProjectIsRemovedAndStaysWhenItIsNot(t *testing.T) {
	if r := runRmScript(t, map[string]any{}); !r.CancelGone || !r.Back {
		t.Errorf("removed: cancel gone %v, way back shown %v", r.CancelGone, r.Back)
	}
	if r := runRmScript(t, map[string]any{"response": map[string]any{"status": 409, "body": `{"reason":"workspaces_exist"}`}}); r.CancelGone {
		t.Error("a refusal took the Cancel link away")
	}
	if r := runRmScript(t, map[string]any{"response": map[string]any{"network": true}}); r.CancelGone {
		t.Error("an unanswered request took the Cancel link away")
	}
}
