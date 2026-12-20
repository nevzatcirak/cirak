package main

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// WORKER-ADD-LINKS (#1448): `worker add` hands the links over, polls for the logins instead of "Press Enter", reuses a GitHub login with --gh-from, and prints a JSON
// result with --json. Fake host as in worker_test.go: no network, no gh, no claude.

// The token page link uses only the query parameters GitHub documents (docs.github.com, "Managing your personal access tokens", "Pre-filling fine-grained personal
// access token details using URL parameters"): name (at most 40), description, target_name, expires_in and permission names. The repository cannot be prefilled, so the
// output says which one to select.
func TestWorkerAddPrintsTheGitHubTokenLink(t *testing.T) {
	h := newWKHost(t)
	h.loginOnEnter = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	out := h.out.String()
	i := strings.Index(out, ghTokenPage+"?")
	if i < 0 {
		t.Fatalf("no token page link:\n%s", out)
	}
	link := strings.Fields(out[i:])[0]
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	want := map[string]string{"name": "cirak-worker-b", "target_name": "nevzatcirak", "expires_in": "30", "contents": "write", "pull_requests": "write", "metadata": "read"}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("parameter %s = %q, want %q", k, q.Get(k), v)
		}
	}
	if q.Get("description") == "" || len(q.Get("name")) > 40 || len(q.Get("description")) > 1024 {
		t.Errorf("description %q name %q", q.Get("description"), q.Get("name"))
	}
	for k := range q { // only documented parameters
		if _, ok := want[k]; !ok && k != "description" {
			t.Errorf("undocumented parameter %q", k)
		}
	}
	for _, bad := range []string{"issues", "workflows", "administration", "repositories", "repository"} {
		if q.Has(bad) {
			t.Errorf("the link asks for %q", bad)
		}
	}
	if !strings.Contains(out, "select only nevzatcirak/cirak") {
		t.Errorf("the repository selection is not said:\n%s", out)
	}
	if !strings.Contains(out, "CLAUDE_CONFIG_DIR=") || !strings.Contains(out, "auth login") {
		t.Errorf("the Claude login step is missing:\n%s", out)
	}
}

// The poll replaces "Press Enter": it ends when the logins appear.
func TestWorkerAddPollsUntilTheLoginsAppear(t *testing.T) {
	h := newWKHost(t)
	h.loginOnEnter = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if len(h.sleeps) != 1 || h.sleeps[0] != 3*time.Second {
		t.Errorf("sleeps %v, want one of 3s", h.sleeps)
	}
	out := h.out.String()
	if strings.Contains(out, "Press Enter") || !strings.Contains(out, "waiting for the logins") {
		t.Errorf("output:\n%s", out)
	}
	if h.restarts != 1 || len(h.fileRoots()) != 1 {
		t.Errorf("the flow did not go on after the login")
	}
}

// ... and ends at the bound (10 minutes) when they never do: the same stop as before, finished steps kept.
func TestWorkerAddPollEndsAtTheBound(t *testing.T) {
	h := newWKHost(t)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	var total time.Duration
	for _, s := range h.sleeps {
		total += s
	}
	if total != 10*time.Minute || len(h.sleeps) != 200 {
		t.Errorf("waited %v in %d sleeps, want 10m in 200", total, len(h.sleeps))
	}
	if len(h.fileRoots()) != 0 || h.restarts != 0 || h.doctors != 0 {
		t.Errorf("went on after a missing login")
	}
	out := h.out.String()
	if !strings.Contains(out, "FAILED   worker b is not logged in to Claude") || !strings.Contains(out, "run the same command again") {
		t.Errorf("output:\n%s", out)
	}
}

// Ctrl-C: the sleep reports the interrupt; nothing after the step is done and the way back is said.
func TestWorkerAddPollStopsOnInterrupt(t *testing.T) {
	h := newWKHost(t)
	h.cancelAfter = 3
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if len(h.sleeps) != 3 {
		t.Errorf("%d sleeps, want 3", len(h.sleeps))
	}
	out := h.out.String()
	if !strings.Contains(out, "interrupted") || !strings.Contains(out, "run the same command again") || len(h.fileRoots()) != 0 || h.restarts != 0 {
		t.Errorf("output:\n%s", out)
	}
}

// --no-wait never polls and never sleeps.
func TestWorkerAddNoWaitNeverPolls(t *testing.T) {
	h := newWKHost(t)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--no-wait"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if len(h.sleeps) != 0 {
		t.Errorf("slept %v", h.sleeps)
	}
}

// --json: stdout is one JSON document and nothing else; the steps go to stderr; the links and the login state are in it.
func TestWorkerAddJSONShape(t *testing.T) {
	h := newWKHost(t)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--no-wait", "--json"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, h.out.String(), h.errOut.String())
	}
	var got struct {
		Worker, Repo string
		Complete     bool
		Claude       struct {
			OK      bool
			Command string
		}
		GitHub struct {
			OK          bool
			URL         string
			Permissions []string
			Repository  string
		}
	}
	dec := json.NewDecoder(strings.NewReader(h.out.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("stdout is not the JSON document: %v\n%s", err, h.out.String())
	}
	if dec.More() {
		t.Errorf("stdout holds more than one document")
	}
	if got.Worker != "b" || got.Repo != "nevzatcirak/cirak" || got.Complete || got.Claude.OK || got.GitHub.OK {
		t.Errorf("%+v", got)
	}
	if !strings.HasPrefix(got.GitHub.URL, ghTokenPage+"?") || !strings.Contains(got.Claude.Command, "auth login") || got.GitHub.Repository != "nevzatcirak/cirak" ||
		strings.Join(got.GitHub.Permissions, ",") != "contents:write,pull_requests:write,metadata:read" {
		t.Errorf("%+v", got)
	}
	if !strings.Contains(h.errOut.String(), "done     cloned") && !strings.Contains(h.errOut.String(), "cloned") {
		t.Errorf("the steps are not on stderr:\n%s", h.errOut.String())
	}
	// both logged in: complete
	h2 := newWKHost(t)
	h2.loggedIn = true
	if code := h2.run("add", "b", "--repo", "nevzatcirak/cirak", "--json"); code != 0 {
		t.Fatalf("code %d", code)
	}
	var ok struct{ Complete bool }
	if err := json.Unmarshal([]byte(h2.out.String()), &ok); err != nil || !ok.Complete {
		t.Errorf("complete run: %v %s", err, h2.out.String())
	}
}

// ---- --gh-from -------------------------------------------------------------------------------------------------------------------------------

const fakeHosts = "github.com:\n  user: FAKE-USER\n  oauth_token: FAKE-TOKEN-CONTENT\n"

// srcWorker makes an existing worker "a" with a private gh directory and a hosts.yml of the given mode.
func srcWorker(t *testing.T, h *wkHost, mode os.FileMode) string {
	t.Helper()
	gh := filepath.Join(h.lifecycle, ".gh", "a")
	if err := os.MkdirAll(gh, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(h.lifecycle, ".gh"), gh} {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(gh, "hosts.yml")
	if err := os.WriteFile(p, []byte(fakeHosts), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWorkerAddGhFromCopiesTheLoginWhenTheTokenCanReadTheRepository(t *testing.T) {
	h := newWKHost(t)
	h.apiOK, h.claudeLoggedIn = true, true
	src := srcWorker(t, h, 0o600)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--gh-from", "a"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	dst := filepath.Join(h.lifecycle, ".gh", "b", "hosts.yml")
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != fakeHosts {
		t.Fatalf("hosts.yml: %v %q", err, got)
	}
	if m := wkMode(t, dst); m != 0o600 {
		t.Errorf("mode %04o, want 0600", m)
	}
	if len(h.apiEnvs) != 2 || h.apiEnvs[0] != filepath.Dir(src)+"|api repos/nevzatcirak/cirak" { // the source first, then the copy under the new worker (F1449-FIX-D)
		t.Errorf("the repository check %v", h.apiEnvs)
	}
	if len(h.sleeps) != 0 {
		t.Errorf("polled although the login was copied: %v", h.sleeps)
	}
	out := h.out.String()
	if strings.Contains(out, "FAKE-TOKEN-CONTENT") || strings.Contains(h.errOut.String(), "FAKE-TOKEN-CONTENT") {
		t.Errorf("the token reached the output")
	}
	if strings.Contains(out, ghTokenPage) {
		t.Errorf("the token page link is shown although the login was reused:\n%s", out)
	}
}

func TestWorkerAddGhFromRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, h *wkHost)
		args  []string
		want  string
	}{
		"the token cannot read the repository": {func(t *testing.T, h *wkHost) { srcWorker(t, h, 0o600); h.apiOK = false }, []string{"--gh-from", "a"}, "cannot read nevzatcirak/cirak"},
		"hosts.yml too open":                   {func(t *testing.T, h *wkHost) { srcWorker(t, h, 0o640); h.apiOK = true }, []string{"--gh-from", "a"}, "0600"},
		"hosts.yml is a link": {func(t *testing.T, h *wkHost) {
			p := srcWorker(t, h, 0o600)
			real := p + ".real"
			if err := os.Rename(p, real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, p); err != nil {
				t.Fatal(err)
			}
			h.apiOK = true
		}, []string{"--gh-from", "a"}, "not a regular file"},
		"the source worker has no login": {func(t *testing.T, h *wkHost) { h.apiOK = true }, []string{"--gh-from", "a"}, "no GitHub login"},
		"the same worker":                {func(t *testing.T, h *wkHost) { h.apiOK = true }, []string{"--gh-from", "b"}, "itself"},
		"a bad worker name":              {func(t *testing.T, h *wkHost) { h.apiOK = true }, []string{"--gh-from", "../a"}, "worker name"},
	} {
		h := newWKHost(t)
		h.claudeLoggedIn = true
		tc.setup(t, h)
		args := append([]string{"add", "b", "--repo", "nevzatcirak/cirak"}, tc.args...)
		if code := h.run(args...); code == 0 {
			t.Errorf("%s: accepted\n%s", name, h.out.String())
			continue
		}
		out := h.out.String() + h.errOut.String()
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s: no %q in\n%s", name, tc.want, out)
		}
		if _, err := os.Lstat(filepath.Join(h.lifecycle, ".gh", "b", "hosts.yml")); err == nil {
			t.Errorf("%s: a hosts.yml was written", name)
		}
		if len(h.fileRoots()) != 0 || h.restarts != 0 {
			t.Errorf("%s: went on", name)
		}
		if strings.Contains(out, "FAKE-TOKEN-CONTENT") {
			t.Errorf("%s: the token reached the output", name)
		}
	}
}

// An existing hosts.yml of the new worker is never overwritten, even a stale one: the source token is asked once (the read check comes before the copy), then the link is refused, the refusal names the file, and no check runs under the new worker.
func TestWorkerAddGhFromNeverOverwritesALogin(t *testing.T) {
	h := newWKHost(t)
	h.apiOK, h.claudeLoggedIn = true, true
	srcWorker(t, h, 0o600)
	dst := filepath.Join(h.lifecycle, ".gh", "b", "hosts.yml")
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("github.com:\n  user: STALE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--gh-from", "a"); code == 0 {
		t.Fatalf("accepted\n%s", h.out.String())
	}
	if got, _ := os.ReadFile(dst); !strings.Contains(string(got), "STALE") || strings.Contains(string(got), "FAKE-USER") {
		t.Errorf("the existing login was overwritten: %q", got)
	}
	if len(h.apiEnvs) != 1 {
		t.Errorf("repository checks %v: the source once, and none under the new worker after a refused copy", h.apiEnvs)
	}
	if !strings.Contains(h.out.String(), "not overwritten") {
		t.Errorf("output:\n%s", h.out.String())
	}
	if ents, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), ".hosts.yml.tmp")); len(ents) != 0 {
		t.Errorf("a temporary file was left: %v", ents)
	}
}
