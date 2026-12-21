package main

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D91 (task #1448): the Bridge's workers socket and the dashboard source over the fake host of the worker command (no host path, no network, no real gh or claude,
// no systemd). The background flow runs inline in these tests.

type wsRig struct {
	h        *wkHost
	svc      *workerAddService
	audit    []workerAddAudit
	restarts []string
	restartE error
	gate     func() (string, string)
	clock    time.Time
	lives    int
	liveC    bool
	liveG    bool
}

func newWSRig(t *testing.T) *wsRig {
	t.Helper()
	h := newWKHost(t)
	r := &wsRig{h: h, clock: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), gate: func() (string, string) { return "", "" }}
	r.svc = &workerAddService{
		dir:      filepath.Join(h.base, "state", "cirak-worker-add"),
		userGate: func() (string, string) { return r.gate() },
		audit:    func(a workerAddAudit) { r.audit = append(r.audit, a) },
		newDeps: func(ctx context.Context, stdout, stderr io.Writer) workerDeps {
			d := h.deps()
			d.stdout, d.stderr, d.interrupt = stdout, stderr, ctx
			return d
		},
		restart:   func(cfg string) error { r.restarts = append(r.restarts, cfg); return r.restartE },
		now:       func() time.Time { return r.clock },
		run:       func(f func()) { f() },
		rand:      cryptorand.Reader,
		socketOn:  true,
		liveCheck: func(context.Context, workerDeps, string) (bool, bool, error) { r.lives++; return r.liveC, r.liveG, nil },
	}
	return r
}

func wsPost(h http.Handler, body string, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	return extPost(h, "/workers/add", body, mods...)
}

const wsBody = `{"name":"b","repo":"nevzatcirak/cirak"}`

func (r *wsRig) job(t *testing.T, name string) *workerAddJob {
	t.Helper()
	j, err := r.svc.load(name)
	if err != nil {
		t.Fatalf("job %s: %v", name, err)
	}
	return j
}

func (r *wsRig) steps() string {
	var s []string
	for _, a := range r.audit {
		s = append(s, a.Step+":"+a.Outcome+":"+a.Reason)
	}
	return strings.Join(s, " ")
}

func TestWorkersSocketAddsAWorkerAnswersRestartPendingAndRequestsTheRestart(t *testing.T) {
	r := newWSRig(t)
	w := wsPost(r.svc, wsBody)
	if w.Code != 202 || w.Body.String() != `{"accepted":true,"restart":"pending","worker":"b"}` {
		t.Fatalf("answer %d %q", w.Code, w.Body.String())
	}
	if got := r.h.fileRoots(); len(got) != 1 || got[0] != filepath.Join(r.h.lifecycle, "b") {
		t.Errorf("worker_roots %v", got)
	}
	if len(r.restarts) != 1 || r.restarts[0] != r.h.cf {
		t.Errorf("restart requests %v, want one for the config", r.restarts)
	}
	if r.h.restarts != 0 {
		t.Errorf("the flow restarted the Bridge itself (%d): the restart is the service's, after the answer", r.h.restarts)
	}
	if len(r.h.sleeps) != 0 {
		t.Errorf("the flow waited for the logins (%d sleeps): a request never polls", len(r.h.sleeps))
	}
	j := r.job(t, "b")
	if j.Phase != phaseRestarting || j.Operator != "nevzatcirak" || j.Repo != "nevzatcirak/cirak" || j.ClaudeOK || j.GitHubOK {
		t.Errorf("job %+v", j)
	}
	if !strings.HasPrefix(j.GitHubURL, "https://github.com/settings/personal-access-tokens/new?") || !strings.Contains(j.ClaudeCommand, "auth login") {
		t.Errorf("the links of the pending logins are not recorded: %+v", j)
	}
	if want := "request:accepted: add:done: restart:requested:"; r.steps() != want {
		t.Errorf("audit steps %q, want %q", r.steps(), want)
	}
	for _, a := range r.audit {
		if a.Operator != "nevzatcirak" || a.Worker != "b" {
			t.Errorf("audit %+v", a)
		}
		if s := fmt.Sprintf("%+v", a); strings.Contains(s, "nevzatcirak/cirak") || strings.Contains(s, r.h.base) {
			t.Errorf("an audit line carries the repository or a path: %s", s)
		}
	}
	if fi, err := os.Stat(r.svc.dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("job dir %v %v", fi, err)
	}
	if fi, err := os.Stat(r.svc.jobFile("b")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("job file %v %v", fi, err)
	}
	if b := w.Body.String(); strings.Contains(b, r.h.base) || strings.Contains(b, "nevzatcirak/cirak") {
		t.Errorf("the answer echoes a path or the repository: %q", b)
	}
}

func TestWorkersSocketSameUserAndUnknownOwnerRefuseOnEveryRequest(t *testing.T) {
	r := newWSRig(t)
	for _, word := range []string{gateSameUser, gateOwnerUnknown} {
		r.gate = func() (string, string) { return word, "detail" }
		r.audit = nil
		w := wsPost(r.svc, wsBody)
		if w.Code != 403 || !strings.Contains(w.Body.String(), `"reason":"`+word+`"`) {
			t.Fatalf("%s: %d %q", word, w.Code, w.Body.String())
		}
		if len(r.audit) != 1 || r.audit[0].Outcome != "refused" || r.audit[0].Reason != word {
			t.Errorf("%s: audit %+v", word, r.audit)
		}
		if _, err := os.Stat(r.svc.dir); err == nil {
			t.Errorf("%s: a job record was written", word)
		}
		if len(r.h.gitCalls) != 0 || len(r.h.fileRoots()) != 0 || len(r.restarts) != 0 {
			t.Errorf("%s: the flow ran (git %v, roots %v)", word, r.h.gitCalls, r.h.fileRoots())
		}
	}
	// the gate is asked again on every request: allowed once, then the deployment becomes same-user
	r.gate = func() (string, string) { return "", "" }
	if w := wsPost(r.svc, wsBody); w.Code != 202 {
		t.Fatalf("allowed: %d", w.Code)
	}
	r.gate = func() (string, string) { return gateSameUser, "x" }
	if w := wsPost(r.svc, `{"name":"c","repo":"nevzatcirak/cirak"}`); w.Code != 403 {
		t.Fatalf("after the change: %d", w.Code)
	}
	if _, err := r.svc.load("c"); err == nil {
		t.Error("a job was recorded after the gate refused")
	}
	// no gate at all fails closed
	r.svc.userGate = nil
	if w := wsPost(r.svc, `{"name":"d","repo":"nevzatcirak/cirak"}`); w.Code != 403 || !strings.Contains(w.Body.String(), gateOwnerUnknown) {
		t.Fatalf("no gate: %d %q", w.Code, w.Body.String())
	}
}

func TestWorkersSocketRefusalsWriteNothing(t *testing.T) {
	cases := []struct {
		name   string
		do     func(r *wsRig) *httptest.ResponseRecorder
		status int
		reason string
	}{
		{"GET", func(r *wsRig) *httptest.ResponseRecorder {
			q := httptest.NewRequest("GET", "/workers/add", nil)
			q.Header.Set("X-Cirak-Operator", "nevzatcirak")
			w := httptest.NewRecorder()
			r.svc.ServeHTTP(w, q)
			return w
		}, 405, "method"},
		{"another path", func(r *wsRig) *httptest.ResponseRecorder { return extPost(r.svc, "/workers/add/b", wsBody) }, 404, "path"},
		{"a query", func(r *wsRig) *httptest.ResponseRecorder { return extPost(r.svc, "/workers/add?x=1", wsBody) }, 404, "path"},
		{"no operator", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, wsBody, func(q *http.Request) { q.Header.Del("X-Cirak-Operator") })
		}, 403, "operator"},
		{"a malformed operator", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, wsBody, func(q *http.Request) { q.Header.Set("X-Cirak-Operator", "a b") })
		}, 403, "operator"},
		{"a form content type", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, wsBody, func(q *http.Request) { q.Header.Set("Content-Type", "text/plain") })
		}, 400, "content_type"},
		{"an oversize body", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, `{"name":"b","repo":"o/r","pad":"`+strings.Repeat("x", 5000)+`"}`)
		}, 400, "body"},
		{"an unknown field", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, `{"name":"b","repo":"o/r","lifecycle":"/x"}`)
		}, 400, "json"},
		{"a duplicate key", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, `{"name":"b","name":"c","repo":"o/r"}`)
		}, 400, "json"},
		{"an upper-case name", func(r *wsRig) *httptest.ResponseRecorder { return wsPost(r.svc, `{"name":"B","repo":"o/r"}`) }, 400, "json"},
		{"a repository outside the form", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, `{"name":"b","repo":"https://github.com/o/r"}`)
		}, 400, "json"},
		{"a .git repository", func(r *wsRig) *httptest.ResponseRecorder { return wsPost(r.svc, `{"name":"b","repo":"o/r.git"}`) }, 400, "json"},
		{"a dot-dot repository", func(r *wsRig) *httptest.ResponseRecorder { return wsPost(r.svc, `{"name":"b","repo":"o/.."}`) }, 400, "json"},
		{"gh_from the worker itself", func(r *wsRig) *httptest.ResponseRecorder {
			return wsPost(r.svc, `{"name":"b","repo":"o/r","gh_from":"b"}`)
		}, 400, "json"},
		{"an escaped key", func(r *wsRig) *httptest.ResponseRecorder { return wsPost(r.svc, `{"nam\u0065":"b","repo":"o/r"}`) }, 400, "json"},
	}
	for _, tc := range cases {
		r := newWSRig(t)
		w := tc.do(r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), `"reason":"`+tc.reason+`"`) {
			t.Errorf("%s: %d %q, want %d %s", tc.name, w.Code, w.Body.String(), tc.status, tc.reason)
		}
		if len(r.audit) != 1 || r.audit[0].Outcome != "refused" || r.audit[0].Reason != tc.reason {
			t.Errorf("%s: audit %+v", tc.name, r.audit)
		}
		if _, err := os.Stat(r.svc.dir); err == nil || len(r.h.gitCalls) != 0 || len(r.h.fileRoots()) != 0 || len(r.restarts) != 0 {
			t.Errorf("%s: something was written or run (git %v roots %v restarts %v)", tc.name, r.h.gitCalls, r.h.fileRoots(), r.restarts)
		}
	}
}

func TestWorkersSocketRefusesAnExistingWorkerAndAnAddInProgress(t *testing.T) {
	r := newWSRig(t)
	if w := wsPost(r.svc, wsBody); w.Code != 202 {
		t.Fatalf("first add: %d", w.Code)
	}
	r.audit, r.restarts = nil, nil
	w := wsPost(r.svc, wsBody)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"exists"`) {
		t.Fatalf("a second add of the same worker: %d %q", w.Code, w.Body.String())
	}
	if len(r.restarts) != 0 {
		t.Error("a refused add asked for a restart")
	}
	r.svc.busy = true
	w = wsPost(r.svc, `{"name":"c","repo":"nevzatcirak/cirak"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"busy"`) {
		t.Fatalf("an add while another runs: %d %q", w.Code, w.Body.String())
	}
	if _, err := r.svc.load("c"); err == nil {
		t.Error("a job was recorded for the refused add")
	}
}

func TestWorkersSocketRestartFailureRollsTheConfigBackAndReportsIt(t *testing.T) {
	r := newWSRig(t)
	r.h.writeFile(r.h.cf, `{"harness":{"claude":{"mode":"single_user"}},"server":{"read_only":false}}`+"\n")
	before, _ := os.ReadFile(r.h.cf)
	r.restartE = errors.New("systemd-run is not available")
	if w := wsPost(r.svc, wsBody); w.Code != 202 {
		t.Fatalf("answer %d", w.Code)
	}
	j := r.job(t, "b")
	if j.Phase != phaseRolledBack || j.Reason != "restart_failed" {
		t.Fatalf("job %+v", j)
	}
	if got := r.h.fileRoots(); len(got) != 0 {
		t.Errorf("the worker is still in the config: %v", got)
	}
	after, _ := os.ReadFile(r.h.cf)
	if !strings.Contains(string(after), `"read_only": false`) || !strings.Contains(string(after), `"mode": "single_user"`) {
		t.Errorf("the rollback lost a key:\n%s\nbefore:\n%s", after, before)
	}
	if want := "request:accepted: add:done: restart:failed:restart_failed rollback:done:restart_failed"; r.steps() != want {
		t.Errorf("audit steps %q, want %q", r.steps(), want)
	}
	if strings.Contains(w2s(r.audit), "systemd-run") {
		t.Errorf("the audit line carries the error text: %s", w2s(r.audit))
	}
}

func w2s(a []workerAddAudit) string { return fmt.Sprintf("%+v", a) }

func TestWorkersSocketARollbackThatFailsIsReportedAsFailed(t *testing.T) {
	r := newWSRig(t)
	r.svc.restart = func(string) error { _ = os.Remove(r.h.cf); return errors.New("restart") }
	wsPost(r.svc, wsBody)
	j := r.job(t, "b")
	if j.Phase != phaseFailed || j.Reason != "rollback_failed" {
		t.Errorf("job %+v", j)
	}
	if !strings.HasSuffix(r.steps(), "rollback:failed:rollback_failed") {
		t.Errorf("audit steps %q", r.steps())
	}
}

func TestWorkersSocketAFailedAddIsRecordedAndNeverRestarts(t *testing.T) {
	r := newWSRig(t)
	r.h.doctorRefuses = 1
	if w := wsPost(r.svc, wsBody); w.Code != 202 {
		t.Fatalf("answer %d", w.Code)
	}
	j := r.job(t, "b")
	if j.Phase != phaseFailed || j.Reason != "add_failed" || len(r.restarts) != 0 {
		t.Errorf("job %+v restarts %v", j, r.restarts)
	}
	if want := "request:accepted: add:failed:add_failed"; r.steps() != want {
		t.Errorf("audit steps %q, want %q", r.steps(), want)
	}
	if r.svc.busy {
		t.Error("the service stays busy after a failed add")
	}
}

func (r *wsRig) seedJob(t *testing.T, phase string, age time.Duration) {
	t.Helper()
	// a worker that was added and restarted: the config holds it
	root := filepath.Join(r.h.lifecycle, "b")
	r.h.writeFile(r.h.cf, fmt.Sprintf(`{"harness":{"claude":{"mode":"single_user","worker_roots":[%q]}}}`+"\n", root))
	r.clock = r.clock.Add(-age)
	j := &workerAddJob{Name: "b", Repo: "nevzatcirak/cirak", Operator: "nevzatcirak", Phase: phase, Config: r.h.cf, Started: r.clock}
	if err := r.svc.save(j); err != nil {
		t.Fatal(err)
	}
	r.clock = r.clock.Add(age)
}

func TestWorkersSocketResumeFinishesAnAddWhoseHealthCheckPasses(t *testing.T) {
	r := newWSRig(t)
	r.seedJob(t, phaseRestarting, 2*time.Minute)
	r.svc.Resume()
	if j := r.job(t, "b"); j.Phase != phaseDone {
		t.Errorf("job %+v", j)
	}
	if r.h.doctors != 1 || len(r.restarts) != 0 || len(r.h.fileRoots()) != 1 {
		t.Errorf("doctors %d restarts %v roots %v", r.h.doctors, r.restarts, r.h.fileRoots())
	}
	if want := "health:ok:"; r.steps() != want {
		t.Errorf("audit steps %q", r.steps())
	}
}

func TestWorkersSocketResumeRollsBackWhenTheHealthCheckRefusesAndAsksForOneMoreRestart(t *testing.T) {
	r := newWSRig(t)
	r.seedJob(t, phaseRestarting, time.Minute)
	r.h.doctorRefuses = 1
	r.svc.Resume()
	j := r.job(t, "b")
	if j.Phase != phaseRolledBack || j.Reason != "health_failed" {
		t.Fatalf("job %+v", j)
	}
	if len(r.h.fileRoots()) != 0 {
		t.Errorf("the worker stays in the config: %v", r.h.fileRoots())
	}
	if len(r.restarts) != 1 {
		t.Errorf("restarts %v: the rollback needs one more restart", r.restarts)
	}
	if want := "health:failed:health_failed rollback:done:health_failed restart:requested:rollback"; r.steps() != want {
		t.Errorf("audit steps %q, want %q", r.steps(), want)
	}
}

func TestWorkersSocketResumeLeavesOldJobsAndOtherPhasesAlone(t *testing.T) {
	r := newWSRig(t)
	r.seedJob(t, phaseRestarting, workerJobMaxAge+time.Minute)
	r.h.doctorRefuses = 1
	r.svc.Resume()
	if j := r.job(t, "b"); j.Phase != phaseFailed || j.Reason != "interrupted" {
		t.Errorf("a stale job: %+v", j)
	}
	if r.h.doctors != 0 || len(r.restarts) != 0 || len(r.h.fileRoots()) != 1 {
		t.Errorf("a stale job was acted on: doctors %d restarts %v roots %v", r.h.doctors, r.restarts, r.h.fileRoots())
	}
	for _, phase := range []string{phaseDone, phaseFailed, phaseRolledBack, phaseRunning} {
		r2 := newWSRig(t)
		r2.seedJob(t, phase, time.Minute)
		r2.h.doctorRefuses = 1
		r2.svc.Resume()
		if j := r2.job(t, "b"); j.Phase != phase || r2.h.doctors != 0 || len(r2.audit) != 0 || len(r2.restarts) != 0 {
			t.Errorf("%s: job %+v doctors %d audit %v", phase, j, r2.h.doctors, r2.audit)
		}
	}
	// no job directory at all
	r3 := newWSRig(t)
	r3.svc.Resume()
	if len(r3.audit) != 0 {
		t.Errorf("audit %v", r3.audit)
	}
}

func TestWorkerAddSourceBlocksWithAClosedWordAndReadsTheJob(t *testing.T) {
	r := newWSRig(t)
	m, err := r.svc.WorkerAdd(context.Background(), "")
	if err != nil || m.Blocked != "" || m.Job != nil {
		t.Fatalf("enabled, no name: %+v %v", m, err)
	}
	r.gate = func() (string, string) { return gateSameUser, "" }
	if m, _ := r.svc.WorkerAdd(context.Background(), ""); m.Blocked != gateSameUser {
		t.Errorf("same user: %+v", m)
	}
	r.gate = func() (string, string) { return gateOwnerUnknown, "" }
	if m, _ := r.svc.WorkerAdd(context.Background(), ""); m.Blocked != gateOwnerUnknown {
		t.Errorf("owner unknown: %+v", m)
	}
	r.gate = func() (string, string) { return "", "" }
	r.svc.socketOn = false
	if m, _ := r.svc.WorkerAdd(context.Background(), ""); m.Blocked != "not_enabled" {
		t.Errorf("socket off: %+v", m)
	}
	r.svc.socketOn = true
	if m, err := r.svc.WorkerAdd(context.Background(), "zz"); err != nil || m.Job != nil {
		t.Errorf("no job: %+v %v", m, err)
	}
	if m, err := r.svc.WorkerAdd(context.Background(), "../x"); err != nil || m.Job != nil {
		t.Errorf("a bad name: %+v %v", m, err)
	}
	wsPost(r.svc, wsBody)
	r.liveC, r.liveG = true, false
	m, err = r.svc.WorkerAdd(context.Background(), "b")
	if err != nil || m.Job == nil || m.Job.Phase != phaseRestarting || m.Job.Repo != "nevzatcirak/cirak" || !m.Job.ClaudeOK || m.Job.GitHubOK {
		t.Fatalf("job model %+v %v", m.Job, err)
	}
	if r.lives != 1 {
		t.Errorf("live login checks %d, want 1", r.lives)
	}
	// a job that never configured the worker is not rechecked
	r.lives = 0
	j := r.job(t, "b")
	j.Phase = phaseRolledBack
	_ = r.svc.save(j)
	if m, _ := r.svc.WorkerAdd(context.Background(), "b"); m.Job == nil || r.lives != 0 {
		t.Errorf("rolled back: %+v lives %d", m.Job, r.lives)
	}
}

func TestWorkerAddSourceWritesNothing(t *testing.T) {
	r := newWSRig(t)
	wsPost(r.svc, wsBody)
	snap := func() string {
		var out []string
		_ = filepath.Walk(r.h.base, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				b, _ := os.ReadFile(p)
				out = append(out, p+":"+fi.ModTime().String()+":"+string(bytes.TrimSpace(b)))
			}
			return nil
		})
		return strings.Join(out, "\n")
	}
	before := snap()
	r.audit = nil
	for _, n := range []string{"", "b", "zz"} {
		_, _ = r.svc.WorkerAdd(context.Background(), n)
	}
	if after := snap(); after != before || len(r.audit) != 0 {
		t.Error("the read-only source wrote a file or an audit line")
	}
}

func TestOpenWorkersSocketRefusalsAndSilence(t *testing.T) {
	r := newWSRig(t)
	sock := filepath.Join(sockDir(t), "w.sock")
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if s, err := openWorkersSocket(env(nil), r.svc, false); s != nil || err != nil {
		t.Errorf("unset: %v %v", s, err)
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", "CIRAK_CONSOLE_PROJECTS_SOCKET", "CIRAK_CONSOLE_EXTENSIONS_SOCKET"} {
		if _, err := openWorkersSocket(env(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": sock, other: sock}), r.svc, false); err == nil {
			t.Errorf("a shared path with %s was accepted", other)
		}
	}
	e := env(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": sock})
	if s, err := openWorkersSocket(e, r.svc, true); s != nil || err != nil {
		t.Errorf("read-only: %v %v", s, err)
	}
	if s, err := openWorkersSocket(e, nil, false); s != nil || err != nil {
		t.Errorf("no service: %v %v", s, err)
	}
	r.gate = func() (string, string) { return gateSameUser, "x" }
	if s, err := openWorkersSocket(e, r.svc, false); s != nil || err != nil {
		t.Errorf("same user: %v %v", s, err)
	}
	if _, err := os.Lstat(sock); err == nil {
		t.Error("a socket file was made although the process must not serve it")
	}
	r.gate = func() (string, string) { return "", "" }
	s, err := openWorkersSocket(e, r.svc, false)
	if err != nil || s == nil {
		t.Fatalf("open: %v %v", s, err)
	}
	defer s.Close()
	fi, err := os.Lstat(sock)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket %v %v", fi, err)
	}
	if di, err := os.Stat(filepath.Dir(sock)); err != nil || di.Mode().Perm() != 0o700 {
		t.Errorf("the socket directory is not 0700: %v %v", di, err)
	}
	var nilSock *workersSocket
	nilSock.Close()
}
