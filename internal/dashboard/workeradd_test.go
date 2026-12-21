package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// D91 (task #1448): the add-worker page and its script.

type fakeAdd struct {
	model WorkerAddModel
	err   error
	asked []string
}

func (f *fakeAdd) WorkerAdd(_ context.Context, name string) (WorkerAddModel, error) {
	f.asked = append(f.asked, name)
	return f.model, f.err
}

func addPage(t *testing.T, src WorkerAddSource, target string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{WorkerAdd: src, Label: "test box"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func goodJob(phase string) *WorkerAddJob {
	return &WorkerAddJob{Name: "b", Repo: "nevzatcirak/cirak", Phase: phase, Started: time.Unix(1, 0), Updated: time.Unix(2, 0),
		GitHubURL:     tokenPrefix + "contents=write&expires_in=30&metadata=read&name=cirak-worker-b&pull_requests=write&target_name=nevzatcirak",
		ClaudeCommand: "CLAUDE_CONFIG_DIR='/x/b' 'claude' auth login"}
}

func TestWorkerAddSourceMethodSetIsOneRead(t *testing.T) {
	typ := reflect.TypeOf((*WorkerAddSource)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "WorkerAdd" {
		t.Fatalf("method set: %d methods", typ.NumMethod())
	}
	for i := 0; i < reflect.TypeOf((*Source)(nil)).Elem().NumMethod(); i++ {
		if strings.Contains(reflect.TypeOf((*Source)(nil)).Elem().Method(i).Name, "WorkerAdd") {
			t.Error("Source gained a worker-add method")
		}
	}
}

func TestWorkerAddPageEnabledOffersTheFormAndTheScript(t *testing.T) {
	src := &fakeAdd{}
	rec := addPage(t, src, "/workers/add")
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	for _, want := range []string{`id="wk-form"`, `id="wk-name"`, `id="wk-repo"`, `id="wk-from"`, `id="wk-add"`, `id="wk-result"`, `<script src="/dashboard-extensions.js"></script>`, "Add a worker"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if !reflect.DeepEqual(src.asked, []string{""}) {
		t.Errorf("asked %v", src.asked)
	}
	for _, bad := range []string{"onsubmit", "onclick", "javascript:", "<script>", "http-equiv"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page contains %q", bad)
		}
	}
}

func TestWorkerAddPageBlockedGivesTheReasonAndTheFallbackAndNoControl(t *testing.T) {
	for word, sentence := range map[string]string{
		"same_user": "runs as the same user", "workers_same_user": "Claude workers run as the same user as the Bridge", "owner_unknown": "could not be determined", "not_enabled": "console.workers_socket is not set", "a_new_word": "could not be determined",
	} {
		rec := addPage(t, &fakeAdd{model: WorkerAddModel{Blocked: word}}, "/workers/add")
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, sentence) {
			t.Errorf("%s: %d, no %q", word, rec.Code, sentence)
		}
		for _, bad := range []string{`id="wk-add"`, `id="wk-form"`, "dashboard-extensions.js", "<input"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: a blocked page contains %q", word, bad)
			}
		}
		for _, want := range []string{"cirak worker add NAME --repo OWNER/REPO", `href="` + attrEscape(genericTokenURL) + `"`, "auth login"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the fallback lacks %q", word, want)
			}
		}
	}
}

// The fallback link uses only the parameters GitHub documents (docs.github.com, "Managing your personal access tokens", pre-filling by URL) and no other permission.
func TestWorkerAddFallbackLinkUsesOnlyDocumentedParameters(t *testing.T) {
	u, err := url.Parse(genericTokenURL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.Path != "/settings/personal-access-tokens/new" {
		t.Fatalf("%q: %v", genericTokenURL, err)
	}
	var keys []string
	for k := range u.Query() {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"contents", "description", "expires_in", "metadata", "name", "pull_requests"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("parameters %v, want %v", keys, want)
	}
	q := u.Query()
	if q.Get("contents") != "write" || q.Get("pull_requests") != "write" || q.Get("metadata") != "read" || q.Get("expires_in") != "30" || len(q.Get("name")) > 40 || len(q.Get("description")) > 1024 {
		t.Errorf("values %v", q)
	}
}

func TestWorkerAddJobPagePhasesRefreshAndLinks(t *testing.T) {
	for _, tc := range []struct {
		phase   string
		refresh bool
		text    string
	}{
		{"running", true, "Adding the worker"}, {"restart_pending", true, "restart is pending"}, {"restarting", true, "checks the worker"},
		{"done", false, "Done."}, {"rolled_back", false, "config was restored"}, {"failed", false, "worker was not added"},
	} {
		src := &fakeAdd{model: WorkerAddModel{Job: goodJob(tc.phase)}}
		rec := addPage(t, src, "/workers/add/b")
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, tc.text) || strings.Contains(body, `http-equiv="refresh"`) != tc.refresh {
			t.Errorf("%s: %d refresh=%v", tc.phase, rec.Code, strings.Contains(body, "refresh"))
		}
		for _, want := range []string{`href="` + attrEscape(goodJob(tc.phase).GitHubURL) + `"`, "auth login", "<code>nevzatcirak/cirak</code>", `data-phase="` + tc.phase + `"`, "not logged in"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: lacks %q", tc.phase, want)
			}
		}
		if !reflect.DeepEqual(src.asked, []string{"b"}) {
			t.Errorf("%s: asked %v", tc.phase, src.asked)
		}
	}
	// logged in: no link and no command are offered
	j := goodJob("done")
	j.ClaudeOK, j.GitHubOK = true, true
	body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String()
	if strings.Contains(body, "Open these") || strings.Contains(body, "personal-access-tokens") || strings.Contains(body, "auth login") || !strings.Contains(body, "Claude login: logged in") {
		t.Errorf("a finished login still shows its links:\n%s", body)
	}
}

func TestWorkerAddJobPageNeverRendersWhatTheBridgeDidNotBuild(t *testing.T) {
	for name, mut := range map[string]func(*WorkerAddJob){
		"a foreign link":      func(j *WorkerAddJob) { j.GitHubURL = "https://evil.example/settings/personal-access-tokens/new?x=1" },
		"a javascript link":   func(j *WorkerAddJob) { j.GitHubURL = "javascript:alert(1)" },
		"a link with markup":  func(j *WorkerAddJob) { j.GitHubURL = tokenPrefix + "x=\"><script>" },
		"a link with a space": func(j *WorkerAddJob) { j.GitHubURL = tokenPrefix + "x y" },
		"an empty link":       func(j *WorkerAddJob) { j.GitHubURL = tokenPrefix },
	} {
		j := goodJob("done")
		mut(j)
		body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String()
		if strings.Contains(body, "evil.example") || strings.Contains(body, "javascript:") || strings.Contains(body, "<script>") || strings.Contains(body, "personal-access-tokens") {
			t.Errorf("%s: rendered:\n%s", name, body)
		}
	}
	j := goodJob("done")
	j.ClaudeCommand = "ok\nrm -rf /"
	if body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String(); strings.Contains(body, "rm -rf") {
		t.Error("a multi-line command was rendered")
	}
	j = goodJob("done")
	j.ClaudeCommand = "<img src=x onerror=1>"
	if body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String(); strings.Contains(body, "<img") || strings.Contains(body, "onerror") {
		t.Error("a command of another shape was shown")
	}
	j = goodJob("done")
	j.ClaudeCommand = strings.Repeat("a", 513)
	if body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String(); strings.Contains(body, "aaaaaaaaaa") {
		t.Error("an over-long command was rendered")
	}
	// a record that is not for the worker asked about, a repository outside the form, an unknown phase: no job, the note says so
	for name, mut := range map[string]func(*WorkerAddJob){
		"another worker":   func(j *WorkerAddJob) { j.Name = "c" },
		"a bad repository": func(j *WorkerAddJob) { j.Repo = "https://x/<b>" },
		"an unknown phase": func(j *WorkerAddJob) { j.Phase = "weird" },
		"a bad worker":     func(j *WorkerAddJob) { j.Name = "B" },
	} {
		j := goodJob("done")
		mut(j)
		rec := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b")
		if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, "No add is recorded for this worker") || strings.Contains(body, "wk-phase") || strings.Contains(body, "<b>") {
			t.Errorf("%s: %d\n%s", name, rec.Code, body)
		}
	}
	// the reason is a closed sentence: an unknown word is not echoed
	j = goodJob("failed")
	j.Reason = "<b>boom</b>"
	if body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String(); strings.Contains(body, "boom") {
		t.Error("an unknown reason was echoed")
	}
	j.Reason = "restart_failed"
	if body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String(); !strings.Contains(body, "the restart could not be requested") {
		t.Error("a known reason has no sentence")
	}
}

func TestWorkerAddPageWithoutASourceOrWithAnErrorOrNoJob(t *testing.T) {
	rec := addPage(t, nil, "/workers/add")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "not enabled on this Bridge") || strings.Contains(rec.Body.String(), "wk-add") {
		t.Errorf("no source: %d", rec.Code)
	}
	rec = addPage(t, &fakeAdd{err: errors.New("boom /secret/path")}, "/workers/add/b")
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "boom") || strings.Contains(rec.Body.String(), "/secret") {
		t.Errorf("error: %d %q", rec.Code, rec.Body.String())
	}
	rec = addPage(t, &fakeAdd{}, "/workers/add/zz")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "No add is recorded for this worker") {
		t.Errorf("no job: %d", rec.Code)
	}
}

func TestWorkerAddRoutesAreClosedAndAWorkerNamedAddKeepsItsExtensionsPage(t *testing.T) {
	src := &fakeAdd{}
	for _, p := range []string{"/workers/add/", "/workers/add/B", "/workers/add/abcdefghi", "/workers/add/b/x", "/workers/add/b/extensions/x", "/workers/ADD", "/workers/addx"} {
		if rec := addPage(t, src, p); rec.Code != 404 {
			t.Errorf("GET %s: %d", p, rec.Code)
		}
	}
	if len(src.asked) != 0 {
		t.Errorf("a refused path reached the source: %v", src.asked)
	}
	rec := extPage(t, &fakeExt{model: approvableModel()}, "/workers/add/extensions", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Worker add: extensions") {
		t.Errorf("/workers/add/extensions: %d", rec.Code)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		h := NewHandlerOptions(NullSource{}, nil, Options{WorkerAdd: src})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/workers/add", strings.NewReader("{}")))
		if rec.Code != 405 || len(src.asked) != 0 {
			t.Errorf("%s /workers/add: %d (asked %v)", method, rec.Code, src.asked)
		}
	}
}

const addNodeHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
const cfg = JSON.parse(process.argv[3]);
const calls = [];
const mk = (v) => ({ value: v });
const btn = { hidden: true, disabled: false, id: 'wk-add', handlers: {}, getAttribute() { return null; }, addEventListener(e, f) { this.handlers[e] = f; } };
const out = { textContent: '' };
const els = { 'wk-add': btn, 'wk-result': out, 'wk-name': mk(cfg.name), 'wk-repo': mk(cfg.repo), 'wk-from': mk(cfg.from) };
const document = { getElementById(id) { return els[id] || null; } };
const window = { location: { pathname: '/workers/add', reload() { throw new Error('reload'); } } };
function fetch(url, opts) {
  calls.push({ url, opts });
  if (cfg.network) { return Promise.reject(new Error('down')); }
  return Promise.resolve({ ok: cfg.status < 300, status: cfg.status, text() { return Promise.resolve(cfg.body); } });
}
new Function('document', 'window', 'fetch', src)(document, window, fetch);
(async () => {
  if (btn.handlers.click) { btn.handlers.click(); }
  await new Promise(r => setTimeout(r, 20));
  console.log(JSON.stringify({ hidden: btn.hidden, disabled: btn.disabled, calls, text: out.textContent, path: window.location.pathname, registered: !!btn.handlers.click }));
})();
`

type addRun struct {
	Hidden, Disabled, Registered bool
	Calls                        []struct {
		URL  string
		Opts struct {
			Method, Body, Credentials, Redirect string
			Headers                             map[string]string
		}
	}
	Text, Path string
}

func runAddScript(t *testing.T, cfg map[string]any) addRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is not installed on this CI runner: the behaviour of the add-worker script would go unpinned")
		}
		t.Skip("node is not installed (CI has it, and fails instead of skipping)")
	}
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(addNodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(cfg)
	out, err := exec.Command(node, h, "assets/"+scriptExtensions, string(cj)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r addRun
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &r); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	return r
}

func TestAddWorkerScriptPostsOnePinnedRequestAndGoesToTheJobPage(t *testing.T) {
	r := runAddScript(t, map[string]any{"name": "b", "repo": "nevzatcirak/cirak", "from": "", "status": 202, "body": `{"accepted":true}`})
	if r.Hidden || !r.Registered || len(r.Calls) != 1 {
		t.Fatalf("run %+v", r)
	}
	c := r.Calls[0]
	if c.URL != "/workers/add" || c.Opts.Method != "POST" || c.Opts.Body != `{"name":"b","repo":"nevzatcirak/cirak"}` || c.Opts.Headers["X-Cirak-Console-Action"] != "1" ||
		c.Opts.Headers["Content-Type"] != "application/json" || c.Opts.Credentials != "same-origin" || c.Opts.Redirect != "error" {
		t.Errorf("request %+v", c)
	}
	if r.Path != "/workers/add/b" {
		t.Errorf("path %q", r.Path)
	}
	r = runAddScript(t, map[string]any{"name": "b", "repo": "nevzatcirak/cirak", "from": "a", "status": 202, "body": `{}`})
	if len(r.Calls) != 1 || r.Calls[0].Opts.Body != `{"name":"b","repo":"nevzatcirak/cirak","gh_from":"a"}` {
		t.Errorf("with gh_from: %+v", r.Calls)
	}
}

func TestAddWorkerScriptSendsNothingForABadFormAndReenablesOnRefusal(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"upper name": {"name": "B", "repo": "o/r"}, "long name": {"name": "abcdefghi", "repo": "o/r"}, "empty name": {"name": "", "repo": "o/r"}, "name with a slash": {"name": "a/b", "repo": "o/r"},
		"no repo": {"name": "b", "repo": ""}, "no slash": {"name": "b", "repo": "orepo"}, "two slashes": {"name": "b", "repo": "o/r/x"}, "empty owner": {"name": "b", "repo": "/r"},
	} {
		cfg["from"], cfg["status"], cfg["body"] = "", 202, "{}"
		r := runAddScript(t, cfg)
		if len(r.Calls) != 0 || r.Disabled || r.Path != "/workers/add" || r.Text != "Bad name or repo." {
			t.Errorf("%s: %+v", name, r)
		}
	}
	r := runAddScript(t, map[string]any{"name": "b", "repo": "o/r", "from": "", "status": 409, "body": `{"reason":"exists"}`})
	if r.Disabled || r.Path != "/workers/add" || r.Text != "Refused (409). Nothing was added." {
		t.Errorf("refused: %+v", r)
	}
	for _, body := range []string{`{"reason":"<img src=x>"}`, `<html>boom</html>`, ``} {
		r = runAddScript(t, map[string]any{"name": "b", "repo": "o/r", "from": "", "status": 502, "body": body})
		if r.Disabled || strings.Contains(r.Text, "boom") || strings.Contains(r.Text, "<img") || r.Text != "Refused (502). Nothing was added." {
			t.Errorf("body %q: %+v", body, r)
		}
	}
	r = runAddScript(t, map[string]any{"name": "b", "repo": "o/r", "from": "", "network": true})
	if r.Disabled || r.Path != "/workers/add" || !strings.Contains(r.Text, "did not answer") || !strings.Contains(r.Text, "Nothing was added.") {
		t.Errorf("network: %+v", r)
	}
}

// attrEscape is how html/template writes a URL into an href: "&" and "+" as entities.
func attrEscape(u string) string { return strings.NewReplacer("&", "&amp;", "+", "&#43;").Replace(u) }

// F1466-FIX-D (C P3-6): the job page shows the login command without the host path of the worker's CLAUDE_CONFIG_DIR (or of the claude binary).
func TestWorkerAddJobPageElidesTheHostPathsOfTheClaudeCommand(t *testing.T) {
	for in, want := range map[string]string{
		"CLAUDE_CONFIG_DIR='/x/b' 'claude' auth login":                        "CLAUDE_CONFIG_DIR=&lt;worker directory&gt; claude auth login",
		"CLAUDE_CONFIG_DIR=/srv/w/b/.claude /usr/local/bin/claude auth login": "CLAUDE_CONFIG_DIR=&lt;worker directory&gt; claude auth login",
	} {
		j := goodJob("restarting")
		j.ClaudeCommand = in
		body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String()
		if !strings.Contains(body, "<code>"+want+"</code>") {
			t.Errorf("%q: the page lacks %q", in, want)
		}
		for _, leak := range []string{"/x/b", "/srv/w", "/usr/local"} {
			if strings.Contains(body, leak) {
				t.Errorf("%q: the page shows the path %q", in, leak)
			}
		}
	}
	// a command of another shape is not shown at all
	j := goodJob("restarting")
	j.ClaudeCommand = "rm -rf / ; claude auth login"
	if body := addPage(t, &fakeAdd{model: WorkerAddModel{Job: j}}, "/workers/add/b").Body.String(); strings.Contains(body, "rm -rf") {
		t.Error("a command of an unknown shape is shown")
	}
}

// A P3-3: next to the field that reuses a login the page says that both workers then share ONE token.
func TestWorkerAddFormSaysTheReusedLoginIsOneSharedToken(t *testing.T) {
	body := addPage(t, &fakeAdd{}, "/workers/add").Body.String()
	for _, want := range []string{"share ONE token", "expiry, revocation and repository scope are the source's"} {
		if !strings.Contains(body, want) {
			t.Errorf("the form lacks %q", want)
		}
	}
}
