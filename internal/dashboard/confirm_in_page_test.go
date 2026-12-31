package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// CONFIRM-IN-PAGE (task #2751, D219 (7)): no script asks through a browser window (a browser may block it, and the button then does nothing without a word); the question stands in the
// page beside the button, with "Stop" and "Keep it running" (and its sisters), focus on the safe answer, Escape, and a word when it was cancelled.

var browserWindow = regexp.MustCompile(`(^|[^A-Za-z0-9_$.])(window\.)?(confirm|alert|prompt)\s*\(`)

func TestNoScriptOpensABrowserWindow(t *testing.T) {
	for _, name := range allScripts {
		raw, err := os.ReadFile("assets/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if m := browserWindow.FindString(string(raw)); m != "" {
			t.Errorf("%s calls %q: the question belongs in the page (dashboard-ask.js)", name, strings.TrimSpace(m))
		}
	}
	// the pattern itself: a window call is found, a word of ours is not
	for in, want := range map[string]bool{"if (window.confirm('x'))": true, "confirm('x')": true, "alert (1)": true, "x = prompt('p')": true, "window.cirakAsk(b, 'q')": false, "confirmed(1)": false, "o.confirm(": false, "'confirm':": false} {
		if got := browserWindow.MatchString(in); got != want {
			t.Errorf("%q: found %v, want %v", in, got, want)
		}
	}
}

const askHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const log = [];
function node(tag) {
  return { tag, attrs: {}, children: [], parentNode: null, className: '', textContent: '', hidden: false, type: '', handlers: {}, focused: 0,
    setAttribute(n, v) { this.attrs[n] = v; }, addEventListener(e, f) { this.handlers[e] = f; }, focus() { this.focused++; log.push('focus ' + (this.id || this.tag + ':' + this.textContent)); },
    appendChild(c) { c.parentNode = this; this.children.push(c); return c; },
    removeChild(c) { this.children = this.children.filter(x => x !== c); c.parentNode = null; return c; },
    get nextSibling() { const i = this.parentNode.children.indexOf(this); return this.parentNode.children[i + 1] || null; },
    insertBefore(c, ref) { c.parentNode = this; const i = ref ? this.children.indexOf(ref) : -1; if (i < 0) { this.children.push(c); } else { this.children.splice(i, 0, c); } return c; } };
}
const document = { createElement: node };
const window = {};
new Function('document', 'window', src)(document, window);
const host = node('p'); const btn = node('button'); btn.id = 'btn'; btn.textContent = 'Stop'; host.appendChild(btn); host.appendChild(node('span'));
const out = node('p'); let went = 0; let atGo = null;
window.cirakAsk(btn, 'Stop notes?', 'Stop', 'Not stopped.', out, () => { went++; atGo = { left: host.children.filter(c => c.className === 'ask').length, hidden: btn.hidden, out: out.textContent }; }, cfg.no);
const q = host.children[1];
const opened = { hidden: btn.hidden, tag: q.tag, cls: q.className, role: q.attrs.role, label: q.attrs['aria-label'], before: host.children[0] === btn, after: host.children.length, text: q.children[0].textContent,
  yes: q.children[1].textContent, no: q.children[2].textContent, yesCls: q.children[1].className, focusedNo: q.children[2].focused, focusedYes: q.children[1].focused, types: [q.children[1].type, q.children[2].type], went };
const act = cfg.act;
if (act === 'yes') { q.children[1].handlers.click(); } else if (act === 'no') { q.children[2].handlers.click(); } else if (act === 'escape') { q.handlers.keydown({ key: 'Escape' }); } else if (act === 'other') { q.handlers.keydown({ key: 'a' }); }
console.log(JSON.stringify({ opened, went, atGo, hidden: btn.hidden, left: host.children.filter(c => c.className === 'ask').length, out: out.textContent, btnFocused: btn.focused, log }));
`

type askRun struct {
	Opened struct {
		Hidden                bool
		Tag, Cls, Role        string
		Label, Text           string
		Before                bool
		After                 int
		Yes, No, YesCls       string
		FocusedNo, FocusedYes int
		Types                 []string
		Went                  int
	}
	Went int
	AtGo *struct {
		Left   int
		Hidden bool
		Out    string
	}
	Hidden     bool
	Left       int
	Out        string
	BtnFocused int
}

func runAsk(t *testing.T, cfg map[string]any) askRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the question of the buttons would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(askHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptAsk, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r askRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestTheQuestionStandsBesideTheButtonAndTheSafeAnswerHasTheFocus(t *testing.T) {
	r := runAsk(t, map[string]any{"act": "wait"})
	o := r.Opened
	if !o.Hidden || o.Tag != "div" || o.Cls != "ask" || o.Role != "group" || o.Label != "Stop notes?" || o.Text != "Stop notes?" || !o.Before || o.After != 3 {
		t.Errorf("the question: %+v", o)
	}
	if o.Yes != "Stop" || o.No != "Keep it" || !strings.Contains(o.YesCls, "btn--primary") || o.FocusedNo != 1 || o.FocusedYes != 0 || o.Went != 0 || o.Types[0] != "button" || o.Types[1] != "button" {
		t.Errorf("the answers: %+v", o)
	}
	if r.Left != 1 || !r.Hidden || r.Went != 0 {
		t.Errorf("it did something while the question stood: %+v", r)
	}
	if r2 := runAsk(t, map[string]any{"act": "wait", "no": "Keep it running"}); r2.Opened.No != "Keep it running" {
		t.Errorf("the second answer's own word: %q", r2.Opened.No)
	}
}

func TestYesRunsTheActionOnce(t *testing.T) {
	r := runAsk(t, map[string]any{"act": "yes"})
	if r.Went != 1 || r.Hidden || r.Left != 0 || r.Out != "" {
		t.Errorf("a yes: %+v", r)
	}
	// A's P3-1 of #2796: the question is already gone, and the button back, when the action starts (a second click on Stop could otherwise send the POST twice), and nothing is said before the action says its own
	if r.AtGo == nil || r.AtGo.Left != 0 || r.AtGo.Hidden || r.AtGo.Out != "" {
		t.Errorf("the state when the action started: %+v", r.AtGo)
	}
}

func TestNoAndEscapeCloseTheQuestionSayItAndBringTheButtonBack(t *testing.T) {
	for _, act := range []string{"no", "escape"} {
		r := runAsk(t, map[string]any{"act": act})
		if r.Went != 0 || r.Hidden || r.Left != 0 || r.Out != "Not stopped." || r.BtnFocused != 1 {
			t.Errorf("%s: %+v", act, r)
		}
	}
	// another key does nothing
	r := runAsk(t, map[string]any{"act": "other"})
	if r.Went != 0 || r.Left != 1 || !r.Hidden || r.Out != "" {
		t.Errorf("another key: %+v", r)
	}
}

// A page that loads a script with a question loads the question's own script first: the button would otherwise throw on its first click.
func TestEveryPageWithAQuestionLoadsItsScriptBeforeTheScriptThatAsks(t *testing.T) {
	src := clearSrc(map[string]WorkspaceCache{wsB: {Mounted: true, Bytes: 1536 << 20, Limit: 5 << 30, ClearOn: true}})
	m := s4Agents()
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true}}}}
	pages := map[string]string{
		"the page of a stopped workspace": wsGet(t, src, "/workspaces/"+wsB).Body.String(),
		"the list of workspaces":          wsGet(t, &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: wsModel().Rows}}, "/workspaces").Body.String(),
		"an agent's page":                 getProjectsWith(t, m, Options{Workspaces: ws}, "/projects/login-keycloak/main/kindi"),
	}
	for what, body := range pages {
		asks := 0
		for _, asker := range []string{scriptWorkspaces, scriptWsActions} {
			j := strings.Index(body, `src="/`+asker+`"`)
			if j < 0 {
				continue
			}
			asks++
			if i := strings.Index(body, `src="/`+scriptAsk+`"`); i < 0 || i > j {
				t.Errorf("%s loads %s without %s before it", what, asker, scriptAsk)
			}
		}
		if asks == 0 {
			t.Errorf("%s loads no script that asks: the fixture proves nothing", what)
		}
	}
}
