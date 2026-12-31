package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LIMITS-IN-CONSOLE (D228, D233): how long agents work. A row in Settings and a page of its own for the whole Cirak (both languages), two fields and the value in force on a project's page, one
// script of its own. The page reads the values; the change is the script's POST to the gate.

func workModel() ProjectPagesModel {
	m := projectModel()
	m.Work = &WorkPage{Steps: 600, Hours: 12, BuiltSteps: 300, BuiltHours: 3}
	m.Rows[0].Work = ProjectWork{Steps: 900}
	return m
}

func getWork(t *testing.T, m ProjectPagesModel, path, lang string) (int, string) {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}})
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestAProjectsValueIsItsOwnThenTheCommonOneThenTheBuiltInOneFieldByField(t *testing.T) {
	w := WorkPage{Steps: 600, Hours: 12, BuiltSteps: 250, BuiltHours: 2}
	for name, c := range map[string]struct {
		own                ProjectWork
		steps, hours       int
		srcSteps, srcHours string
	}{
		"nothing own":    {ProjectWork{}, 600, 12, "common", "common"},
		"own steps":      {ProjectWork{Steps: 900}, 900, 12, "own", "common"},
		"own hours":      {ProjectWork{Hours: 24}, 600, 24, "common", "own"},
		"over the bound": {ProjectWork{Steps: 5000, Hours: 99}, 600, 12, "common", "common"},
	} {
		s, h, ss, sh := w.workInForce(c.own)
		if s != c.steps || h != c.hours || ss != c.srcSteps || sh != c.srcHours {
			t.Errorf("%s: %d %d %s %s, want %d %d %s %s", name, s, h, ss, sh, c.steps, c.hours, c.srcSteps, c.srcHours)
		}
	}
	s, h, ss, sh := (WorkPage{}).workInForce(ProjectWork{})
	if s != 300 || h != 3 || ss != "built" || sh != "built" {
		t.Errorf("nothing at all: %d %d %s %s, want the worker's 300 steps and 3 hours", s, h, ss, sh)
	}
	if s, h := (WorkPage{BuiltSteps: 9999, BuiltHours: 99}).built(); s != 300 || h != 3 {
		t.Errorf("a built-in value out of bound is not shown: %d %d", s, h)
	}
}

func TestSettingsHasARowForHowLongAgentsWorkWhereTheBridgeSaysAndNoneWhereItDoesNot(t *testing.T) {
	code, body := getWork(t, workModel(), "/settings", "")
	if code != 200 || !strings.Contains(body, `id="set-work"`) || !strings.Contains(body, "How long agents work") || !strings.Contains(body, "600 steps, 12 hours") || !strings.Contains(body, `href="/settings/work"`) {
		t.Fatalf("%d %s", code, body)
	}
	// D232: the row's words come from the catalogue, in Turkish too
	_, tr := getWork(t, workModel(), "/settings", "tr")
	i := strings.Index(tr, `id="set-work"`)
	if i < 0 || !strings.Contains(tr[i:i+400], "Ajanlar ne kadar çalışır") || !strings.Contains(tr[i:i+400], "600 adım, 12 saat") || strings.Contains(tr[i:i+400], "How long agents work") || strings.Contains(tr[i:i+400], "steps") {
		t.Errorf("the Turkish Settings row: %s", tr[max(i, 0):])
	}
	m := workModel()
	m.Work = nil
	if _, body := getWork(t, m, "/settings", ""); strings.Contains(body, "set-work") || strings.Contains(body, "How long agents work") {
		t.Error("a Bridge that does not say how long agents work has a row for it")
	}
}

func TestThePageOfHowLongAgentsWorkShowsTheValueInForceTheFormAndTheProjectsWithTheirOwn(t *testing.T) {
	code, body := getWork(t, workModel(), "/settings/work", "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	for _, want := range []string{`<html lang="en">`, `<h1 id="h-main">How long agents work</h1>`, "600 steps", "12 hours", "set here",
		`id="wl-form"`, `action="/work-limits"`, `name="steps"`, `name="hours"`, `max="1000"`, `max="24"`, `value="600"`, `value="12"`,
		"Up to 1000 steps. Empty, or 0: the built-in value, 300 steps.", "Up to 24 hours. Empty, or 0: the built-in value, 3 hours.",
		`<script src="/dashboard-worklimits.js">`, `data-saved="Saved. It counts from the next run."`, "Nothing is restarted", `href="/projects/api"`, "900 steps", `href="/settings"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, `href="/projects/db"`) {
		t.Error("a project with no value of its own is listed")
	}
	// nothing set: the built-in values, said so, and the fields are empty
	m := workModel()
	m.Work = &WorkPage{BuiltSteps: 300, BuiltHours: 3}
	m.Rows[0].Work = ProjectWork{}
	_, body = getWork(t, m, "/settings/work", "")
	for _, want := range []string{"300 steps", "3 hours", "built in", `name="steps" type="number" inputmode="numeric" min="0" max="1000" step="1" value=""`, "No project has a value of its own"} {
		if !strings.Contains(body, want) {
			t.Errorf("an unset page lacks %q", want)
		}
	}
	// the write surface is off: the values are read, no form, no script, and it says why
	m = workModel()
	m.FormOn = false
	_, body = getWork(t, m, "/settings/work", "")
	if strings.Contains(body, "wl-form") || strings.Contains(body, "dashboard-worklimits.js") || !strings.Contains(body, "not switched on (console.projects_socket)") || !strings.Contains(body, "600 steps") {
		t.Errorf("a page with no write surface: %s", body)
	}
	// a Bridge that does not say, and a source that fails
	m = workModel()
	m.Work = nil
	if code, body = getWork(t, m, "/settings/work", ""); code != 200 || !strings.Contains(body, "does not say how long agents work") || strings.Contains(body, "wl-form") {
		t.Errorf("%d %s", code, body)
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{err: http.ErrAbortHandler}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/settings/work", nil))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "wl-form") {
		t.Errorf("a source that fails: %d", w.Code)
	}
}

func TestThePageOfHowLongAgentsWorkIsTurkishWithOneSetOfWordsAndNoEnglishLeft(t *testing.T) {
	code, body := getWork(t, workModel(), "/settings/work", "tr")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	for _, want := range []string{`<html lang="tr">`, `<h1 id="h-main">Ajanlar ne kadar çalışır</h1>`, "600 adım", "12 saat", "burada ayarlandı", ">Adım<", ">Saat<", ">Kaydet<",
		"En çok 1000 adım. Boş ya da 0: yerleşik değer, 300 adım.", "En çok 24 saat. Boş ya da 0: yerleşik değer, 3 saat.", `data-saved="Kaydedildi. Bir sonraki çalıştırmadan itibaren geçerli."`,
		`data-bad="Yalnızca tam sayı yazın ya da boş bırakın. Hiçbir şey kaydedilmedi."`, "Kendi değeri olan projeler", "900 adım", "yeniden başlatılmaz", `>Ayarlar</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the Turkish page lacks %q", want)
		}
	}
	for _, en := range []string{"How long agents work", "Steps", "Hours", "Saved.", "Nothing was saved", "Projects with a value", "built in", "set here", "Save<"} {
		if strings.Contains(body, en) {
			t.Errorf("the Turkish page still says %q", en)
		}
	}
	if strings.Contains(body, `lang="en"`) {
		t.Error("a page that is all Turkish calls itself English")
	}
}

func TestTheProjectPageShowsHowLongAgentsWorkWithItsSourceAndTheFormKeepsTheContainersOwnValues(t *testing.T) {
	code, body := getWork(t, workModel(), "/projects/api", "")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	for _, want := range []string{`id="pl-work"`, "900 steps", "set for this project", "12 hours", "the common value", `id="wl-form"`, `action="/projects/api/limits"`, `id="pl-steps"`, `name="max_steps"`, `value="900"`,
		`id="pl-hours"`, `name="max_hours"`, "Empty: the common value (600 steps).", "Empty: the common value (12 hours).", `<script src="/dashboard-worklimits.js">`, `<script src="/dashboard-projects.js">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the project page lacks %q", want)
		}
	}
	// the form sends every field of the record: the six of a container as they stand, then the two
	form := body[strings.Index(body, `id="wl-form"`):]
	form = form[:strings.Index(form, "</form>")]
	for _, f := range []string{"memory_mib", "cpus", "pids", "disk_gib", "max_runs", "max_workspaces", "max_steps", "max_hours"} {
		if strings.Count(form, `name="`+f+`"`) != 1 {
			t.Errorf("the work form carries %s %d times", f, strings.Count(form, `name="`+f+`"`))
		}
	}
	if !regexp.MustCompile(`<input type="hidden" name="cpus" value="2">`).MatchString(form) {
		t.Errorf("the container's own value is not kept in the work form: %s", form)
	}
	// db has none of its own: the common value, empty fields
	_, body = getWork(t, workModel(), "/projects/db", "")
	if !strings.Contains(body, "600 steps") || !strings.Contains(body, "the common value") || !strings.Contains(body, `name="max_steps" type="number" inputmode="numeric" min="0" step="1" value=""`) {
		t.Errorf("a project with nothing of its own: %s", body)
	}
	// no write surface or no template: no form and no script
	for name, m := range map[string]ProjectPagesModel{"no write surface": func() ProjectPagesModel { m := workModel(); m.FormOn = false; return m }(), "no template": func() ProjectPagesModel { m := workModel(); m.Template = ""; return m }()} {
		_, body = getWork(t, m, "/projects/api", "")
		if strings.Contains(body, "wl-form") || strings.Contains(body, "dashboard-worklimits.js") {
			t.Errorf("%s: a form or a script is on the page", name)
		}
		if !strings.Contains(body, "900 steps") {
			t.Errorf("%s: the value in force is not shown", name)
		}
	}
	// a Bridge that does not say: nothing of it
	m := workModel()
	m.Work = nil
	if _, body = getWork(t, m, "/projects/api", ""); strings.Contains(body, `id="pl-work"`) || strings.Contains(body, "wl-form") {
		t.Error("a page with no value to show carries its rows")
	}
}

func TestEveryWordOfThePageIsInBothLanguagesAndTheScriptWordsAreTheFormsOwn(t *testing.T) {
	for _, k := range []string{"wl.title", "wl.lead", "wl.steps", "wl.hours", "wl.n.steps", "wl.n.hours", "wl.src.set", "wl.hint", "wl.js.saved", "wl.js.bad", "wl.js.refused", "wl.js.down", "wl.js.none", "wl.js.saving"} {
		for _, l := range i18n.Languages {
			if f, ok := i18n.Raw(l, k); !ok || strings.TrimSpace(f[0]) == "" {
				t.Errorf("%s has no %s", l, k)
			}
		}
	}
	js, err := os.ReadFile("assets/" + scriptWorkLimits)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"innerHTML", "eval(", "document.write", "localStorage", "Saved", "Refused", "Whole numbers"} {
		if strings.Contains(string(js), bad) {
			t.Errorf("the script holds %q", bad)
		}
	}
}

const wlNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
function inp(name, value) { return { name, value }; }
const form = { dataset: { saving: 'S1', saved: 'S2', bad: 'S3', refused: 'S4', down: 'S5', none: 'S6' }, handlers: {},
  getAttribute(n) { return n === 'action' ? cfg.action : null; },
  querySelector() { return btn; }, querySelectorAll() { return cfg.inputs.map(i => inp(i[0], i[1])); }, addEventListener(e, f) { this.handlers[e] = f; } };
const btn = { hidden: true, disabled: false };
const out = { textContent: '' };
const document = { getElementById(id) { return id === 'wl-form' ? form : id === 'wl-result' ? out : null; } };
let reloaded = false;
const window = { location: { reload() { reloaded = true; } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  const r = cfg.response || { status: 200 };
  if (r.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: r.status < 300, status: r.status });
}
new Function('document', 'fetch', 'window', 'setTimeout', src)(document, fetch, window, (f) => { f(); return 0; });
(async () => {
  const handled = !!form.handlers.submit;
  if (handled) { form.handlers.submit({ preventDefault() {} }); if (cfg.twice) { form.handlers.submit({ preventDefault() {} }); } }
  await new Promise(r => setTimeout(r, 30));
  console.log(JSON.stringify({ calls, handled, shown: !btn.hidden, out: out.textContent, disabled: btn.disabled, reloaded }));
})();
`

type wlRun struct {
	Calls []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Handled, Shown, Disabled, Reloaded bool
	Out                                string
}

func runWlScript(t *testing.T, cfg map[string]any) wlRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the work limits script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(wlNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptWorkLimits, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r wlRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestTheWorkLimitsScriptSendsOneObjectOfWholeNumbersAndSaysOnlyTheFormsOwnWords(t *testing.T) {
	r := runWlScript(t, map[string]any{"action": "/work-limits", "inputs": [][]string{{"steps", "600"}, {"hours", ""}}})
	if !r.Handled || !r.Shown || len(r.Calls) != 1 || r.Out != "S2" || !r.Reloaded {
		t.Fatalf("%+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/work-limits" || c.Opts.Method != "POST" || c.Opts.Body != `{"steps":600,"hours":0}` || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" ||
		len(c.Opts.Headers) != 2 || c.Opts.Headers["X-Cirak-Console-Action"] != "1" || c.Opts.Headers["Content-Type"] != "application/json" {
		t.Errorf("the request: %+v", c)
	}
	// a project's form: every field of the record, the container's hidden ones as they stand
	r = runWlScript(t, map[string]any{"action": "/projects/api/limits", "inputs": [][]string{{"memory_mib", ""}, {"cpus", "2"}, {"max_steps", "900"}, {"max_hours", ""}}})
	if len(r.Calls) != 1 || r.Calls[0].URL != "/projects/api/limits" || r.Calls[0].Opts.Body != `{"memory_mib":0,"cpus":2,"max_steps":900,"max_hours":0}` {
		t.Errorf("a project's form: %+v", r.Calls)
	}
	// not a whole number: nothing is sent
	for _, bad := range []string{"1.5", "-1", "1e3", "abc", "1234567890"} {
		if r = runWlScript(t, map[string]any{"action": "/work-limits", "inputs": [][]string{{"steps", bad}, {"hours", "1"}}}); len(r.Calls) != 0 || r.Out != "S3" {
			t.Errorf("%q: %+v", bad, r)
		}
	}
	// a refusal and a Bridge that cannot be reached say it, and that nothing was saved
	if r = runWlScript(t, map[string]any{"action": "/work-limits", "inputs": [][]string{{"steps", "5"}, {"hours", "1"}}, "response": map[string]any{"status": 400}}); r.Out != "S4 S6" || r.Reloaded || r.Disabled {
		t.Errorf("a refusal: %+v", r)
	}
	if r = runWlScript(t, map[string]any{"action": "/work-limits", "inputs": [][]string{{"steps", "5"}, {"hours", "1"}}, "response": map[string]any{"status": 502}}); r.Out != "S5 S6" {
		t.Errorf("a gateway error: %+v", r)
	}
	if r = runWlScript(t, map[string]any{"action": "/work-limits", "inputs": [][]string{{"steps", "5"}, {"hours", "1"}}, "response": map[string]any{"network": true}}); r.Out != "S5 S6" || r.Disabled {
		t.Errorf("no answer: %+v", r)
	}
	// one submit at a time
	if r = runWlScript(t, map[string]any{"action": "/work-limits", "inputs": [][]string{{"steps", "5"}, {"hours", "1"}}, "twice": true}); len(r.Calls) != 1 {
		t.Errorf("a second submit while one is on: %d calls", len(r.Calls))
	}
	// an action that is neither template: the script does nothing
	for _, a := range []string{"/projects/API/limits", "https://evil.test/work-limits", "/work-limits?x=1", "/projects/a/remove"} {
		if r = runWlScript(t, map[string]any{"action": a, "inputs": [][]string{{"steps", "5"}}}); r.Handled || len(r.Calls) != 0 {
			t.Errorf("action %q was taken: %+v", a, r)
		}
	}
}

// CHAIN-31c (#3021, A's and E's P3-1 on #2952): the project page's part on how long agents work is in the page's language: the list, the form's words and the script's words. A Turkish
// project page holds none of its English.
func TestTheProjectPagesWorkPartSpeaksThePagesLanguage(t *testing.T) {
	code, body := getWork(t, workModel(), "/projects/api", "tr")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	for _, want := range []string{`aria-label="api içinde ajanlar ne kadar çalışır"`, `<span class="sname">Adım</span><span class="sval">900 adım<span class="label"> · bu proje için ayarlandı</span>`,
		`<span class="sname">Saat</span><span class="sval">12 saat<span class="label"> · ortak değer</span>`, `<label for="pl-steps">Adım</label>`, `<label for="pl-hours">Saat</label>`,
		"Boş: ortak değer (600 adım).", "Boş: ortak değer (12 saat).", "<legend>Ajanlar ne kadar çalışır</legend>", `data-saving="Kaydediliyor..."`, `data-none="Hiçbir şey kaydedilmedi."`,
		`type="submit" hidden>Kaydet</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the Turkish project page lacks %q", want)
		}
	}
	for _, en := range []string{"Steps", "Hours", "Empty: the common value", "How long agents work", " steps", " hours", "set for this project", "the common value", "Saving...", "Saved.",
		"Whole numbers", "Refused:", "cannot reach the Bridge", "Nothing was saved", "Leave a field empty", ">Save<"} {
		if strings.Contains(body, en) {
			t.Errorf("the Turkish project page still says %q", en)
		}
	}
}
