package dashboard

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// CONSOLE-FIT-9 item 1 (task #2588): Decline stood in the template and in none of the pictures. FIT-8 put "What Cirak checks" and Decline in one quiet line (`.need-quiet`), and the script found
// the place of its answer from the button's grandparent: the quiet line held none, so the script left the button hidden. This runs dashboard-merge.js unmodified in node over the two shapes
// of the markup (Home's card and the Changes tab, whose answer line is in the foot) and asks that every button of a request is shown, and that a press of Decline posts.
const fit9Harness = `
const fs = require('fs');
function El(cls, attrs) { this.cls = cls.split(' '); this.attrs = attrs || {}; this.children = []; this.parentNode = null; this.hidden = true; this.listeners = {}; this.textContent = ''; }
El.prototype.add = function (c) { c.parentNode = this; this.children.push(c); return c; };
El.prototype.getAttribute = function (k) { return this.attrs[k] === undefined ? null : this.attrs[k]; };
El.prototype.addEventListener = function (n, f) { this.listeners[n] = f; };
El.prototype.closest = function (sel) { for (let e = this; e; e = e.parentNode) { if (e.cls.indexOf(sel.replace('.', '')) >= 0) return e; } return null; };
El.prototype.all = function (f, out) { out = out || []; if (f(this)) out.push(this); this.children.forEach(c => c.all(f, out)); return out; };
El.prototype.querySelector = function (sel) { const r = this.all(e => sel === '[data-merge-result]' && e.attrs['data-merge-result'] !== undefined); return r.find(e => e !== this) || null; };
const A = { 'data-project': 'cirak', 'data-request': '0123456789abcdef0123456789abcdef' };
const btn = (a) => new El('btn', Object.assign({ 'data-merge': a }, A));
const root = new El('root');
// Home: li.need > div.need-body > p.need-acts > Merge ; div.need-quiet > p.decline > Decline ; p[data-merge-result]
const li = root.add(new El('need')), body = li.add(new El('need-body'));
const mergeH = body.add(new El('need-acts')).add(btn('merge'));
const declineH = body.add(new El('need-quiet')).add(new El('decline')).add(btn('decline'));
body.add(new El('label', { 'data-merge-result': '' }));
// Changes: main > div.need-quiet > p.decline > Decline ; footer.agent-acts > Merge + p[data-merge-result]
const main = root.add(new El('main')), declineC = main.add(new El('need-quiet')).add(new El('decline')).add(btn('decline'));
const foot = main.add(new El('agent-acts')), mergeC = foot.add(btn('merge'));
foot.add(new El('label', { 'data-merge-result': '' }));
// a second card on the same page: its Decline must post ITS request and show ITS answer, and the first card's line stays untouched
const A2 = { 'data-project': 'other', 'data-request': 'fedcba9876543210fedcba9876543210' };
const li2 = root.add(new El('need')), body2 = li2.add(new El('need-body'));
const declineH2 = body2.add(new El('need-quiet')).add(new El('decline')).add(Object.assign(new El('btn', Object.assign({ 'data-merge': 'decline' }, A2)), {}));
const out2 = body2.add(new El('label', { 'data-merge-result': '' }));
const posts = [];
const document = { querySelectorAll: s => root.all(e => e.attrs['data-merge'] !== undefined), getElementById: () => null, querySelector: sel => root.all(e => e.attrs['data-merge-result'] !== undefined)[0] || null };
const window = { location: { reload() {} } };
global.fetch = (u, o) => { posts.push([u, o.body]); return new Promise(() => {}); };
new Function('document', 'window', fs.readFileSync(process.argv[2], 'utf8'))(document, window);
const shown = { mergeHome: !mergeH.hidden, declineHome: !declineH.hidden, mergeChanges: !mergeC.hidden, declineChanges: !declineC.hidden };
if (!declineH2.hidden) declineH2.listeners.click();
const answers = { first: root.all(e => e.attrs['data-merge-result'] !== undefined)[0].textContent, second: out2.textContent };
console.log(JSON.stringify({ shown, posts, answers }));
`

func TestFit9EveryButtonOfARequestIsShownAndDeclinePosts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the buttons of a request would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(fit9Harness), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, h, "assets/"+scriptMerge).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	s := strings.TrimSpace(string(out))
	for _, want := range []string{`"mergeHome":true`, `"declineHome":true`, `"mergeChanges":true`, `"declineChanges":true`, `"action":\"decline\"`, `"second":"Working..."`, `/projects/other/publish/merge`, `"first":""`} {
		if !strings.Contains(strings.ReplaceAll(s, `\"`, `"`), strings.ReplaceAll(want, `\"`, `"`)) {
			t.Errorf("the script's result lacks %s: %s", want, s)
		}
	}
}
