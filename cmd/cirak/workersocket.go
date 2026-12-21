package main

// D91 (task #1448, ADR-031/040 amendment): the console adds a worker. This file is the Bridge's half: the dedicated workers socket (console.workers_socket) with
// its one template, POST /workers/add, and the read-only source of the page /workers/add. The socket runs the same flow as `cirak worker add` (runWorkerAdd, with
// --no-wait --no-restart --json) and never restarts the Bridge inside a request: the request is answered 202 "restart pending", the flow runs in the background,
// the restart goes through the existing restart path, and the Bridge that starts afterwards runs the health check and rolls the config back when it fails (Resume).
// Every step leaves one audit line. The socket is refused while the harness listener runs as the Bridge's own user (ADR-040 3.1), asked on every request.

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// The phases of one add (closed words; the page and the audit line use them).
const (
	phaseRunning        = "running"         // the flow is cloning, making the directories and writing the config
	phaseRestartPending = "restart_pending" // the config is written; the restart is requested next
	phaseRestarting     = "restarting"      // the restart was handed to the service manager; the Bridge that starts checks the result
	phaseDone           = "done"            // the restarted Bridge passed the worker checks
	phaseRolledBack     = "rolled_back"     // the restart or the health check failed and the config was restored
	phaseFailed         = "failed"          // the flow stopped before the config was written, or the rollback itself failed
)

const (
	workerJobMaxAge  = 30 * time.Minute // a job older than this is never resumed (it is marked failed: interrupted)
	workerAddBodyMax = 4 << 10
)

// workerAddAudit is one audit line of one step: who (the operator the gate forwarded), which worker, which step, the closed outcome and reason. Never the
// repository, a path, a token or the output of a command.
type workerAddAudit struct{ Operator, Worker, Step, Outcome, Reason string }

func slogWorkerAddAudit(a workerAddAudit) {
	attrs := []any{"event", "worker_add", "source", "console_socket", "operator", a.Operator, "worker", a.Worker, "step", a.Step, "outcome", a.Outcome}
	if a.Reason != "" {
		attrs = append(attrs, "reason", a.Reason)
	}
	slog.Info("worker add console", attrs...)
}

// workerAddJob is the record of one add, kept 0600 under the Bridge's state directory so the Bridge that starts after the restart can finish the job.
type workerAddJob struct {
	Name          string    `json:"name"`
	Repo          string    `json:"repo"`
	Operator      string    `json:"operator"`
	GHFrom        string    `json:"gh_from,omitempty"`
	Phase         string    `json:"phase"`
	Reason        string    `json:"reason,omitempty"`
	Config        string    `json:"config,omitempty"`
	Started       time.Time `json:"started"`
	Updated       time.Time `json:"updated"`
	ClaudeOK      bool      `json:"claude_ok"`
	GitHubOK      bool      `json:"github_ok"`
	GitHubURL     string    `json:"github_url,omitempty"`
	ClaudeCommand string    `json:"claude_command,omitempty"`
}

type workerAddService struct {
	dir       string                                                                            // <state>/cirak-worker-add, 0700
	userGate  func() (word, detail string)                                                      // ADR-040 3.1, asked on every request
	audit     func(workerAddAudit)                                                              //
	newDeps   func(ctx context.Context, stdout, stderr io.Writer) workerDeps                    // the worker command's wiring (fakes in tests)
	restart   func(cfgPath string) error                                                        // hands the restart to the existing restart path; never waits for it
	now       func() time.Time                                                                  //
	run       func(func())                                                                      // go in production, inline in tests
	rand      io.Reader                                                                         //
	socketOn  bool                                                                              // console.workers_socket is set and this process may write
	mu        sync.Mutex                                                                        //
	busy      bool                                                                              // one add at a time: the config is one file
	liveCheck func(ctx context.Context, d workerDeps, name string) (claude, gh bool, err error) // the live login state of the page (a seam)
	liveName  string                                                                            // the cache of the last live check (guarded by mu)
	liveAt    time.Time                                                                         //
	liveC     bool                                                                              //
	liveG     bool                                                                              //
}

var (
	extWorkerNameShape = regexp.MustCompile(`^[a-z0-9]{1,8}$`)
	workerJobPath      = regexp.MustCompile(`^/workers/add$`)
)

func (s *workerAddService) jobFile(name string) string { return filepath.Join(s.dir, name+".json") }

func (s *workerAddService) save(j *workerAddJob) error {
	if !extWorkerNameShape.MatchString(j.Name) {
		return errors.New("bad worker name")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	j.Updated = s.now()
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return atomicReplace(s.jobFile(j.Name), b, 0o600, s.rand)
}

func (s *workerAddService) load(name string) (*workerAddJob, error) {
	if !extWorkerNameShape.MatchString(name) {
		return nil, os.ErrNotExist
	}
	b, err := readNoFollow(s.jobFile(name))
	if err != nil {
		return nil, err
	}
	var j workerAddJob
	if json.Unmarshal(b, &j) != nil || j.Name != name {
		return nil, errors.New("the job record is unusable")
	}
	return &j, nil
}

// ownerGate asks the same-uid gate; no gate at all is the fail-closed answer.
func (s *workerAddService) ownerGate() (word, detail string) {
	if s.userGate == nil {
		return gateOwnerUnknown, "no same-user gate is configured"
	}
	return s.userGate()
}

func writeWorkerJSON(w http.ResponseWriter, status int, body map[string]any) {
	b, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// ServeHTTP is the whole socket: one template, every check before anything is written.
func (s *workerAddService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := workerAddAudit{Step: "request"}
	refuse := func(status int, code, reason string) {
		a.Outcome, a.Reason = "refused", reason
		s.audit(a)
		writeWorkerJSON(w, status, map[string]any{"error_code": code, "reason": reason})
	}
	if op := r.Header.Get("X-Cirak-Operator"); extOperatorShape.MatchString(op) {
		a.Operator = op
	}
	if !workerJobPath.MatchString(r.URL.Path) || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		a.Outcome, a.Reason = "refused", "path"
		s.audit(a)
		writeWorkerJSON(w, http.StatusNotFound, map[string]any{"error_code": "NOT_FOUND", "reason": "path"})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		refuse(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method")
		return
	}
	if a.Operator == "" {
		refuse(http.StatusForbidden, "FORBIDDEN", "operator")
		return
	}
	// ADR-040 3.1: asked on every request, not only at start, so a deployment that became same-user after the start still refuses (fail closed).
	if word, detail := s.ownerGate(); word != "" {
		log.Printf("workers socket: add refused (%s): %s", word, detail)
		refuse(http.StatusForbidden, "FORBIDDEN", word)
		return
	}
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "content_type")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, workerAddBodyMax))
	if err != nil {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	req, ok := console.DecodeWorkerAdd(raw)
	if !ok {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	a.Worker = req.Name
	// the worker must not exist yet (a rollback would otherwise remove an older worker), and the configuration must be one the command can edit
	d := s.newDeps(context.Background(), io.Discard, io.Discard)
	view, err := d.load("")
	if err != nil || view.path == "" {
		refuse(http.StatusServiceUnavailable, "UNAVAILABLE", "config_unusable")
		return
	}
	for _, root := range splitList(view.get("CIRAK_CLAUDE_WORKER_ROOTS"), string(os.PathListSeparator)) {
		if filepath.Base(root) == req.Name {
			refuse(http.StatusConflict, "CONFLICT", "exists")
			return
		}
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		refuse(http.StatusConflict, "CONFLICT", "busy")
		return
	}
	s.busy = true
	s.mu.Unlock()
	job := &workerAddJob{Name: req.Name, Repo: req.Repo, Operator: a.Operator, GHFrom: req.GHFrom, Phase: phaseRunning, Started: s.now()}
	if err := s.save(job); err != nil {
		s.release()
		refuse(http.StatusInternalServerError, "INTERNAL", "store_unusable")
		return
	}
	a.Outcome = "accepted"
	s.audit(a)
	writeWorkerJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "worker": req.Name, "restart": "pending"})
	s.run(func() { s.flow(job) })
}

func (s *workerAddService) release() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

func (s *workerAddService) step(j *workerAddJob, step, outcome, reason string) {
	s.audit(workerAddAudit{Operator: j.Operator, Worker: j.Name, Step: step, Outcome: outcome, Reason: reason})
}

// fail ends the job in a terminal phase with one closed reason.
func (s *workerAddService) fail(j *workerAddJob, phase, step, reason string) {
	j.Phase, j.Reason = phase, reason
	if err := s.save(j); err != nil {
		log.Printf("workers socket: the job record of %s could not be written", j.Name)
	}
	s.step(j, step, "failed", reason)
}

// flow is the background half: the same command as the CLI, then the restart request.
func (s *workerAddService) flow(j *workerAddJob) {
	defer s.release()
	var out, errb limitedBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	d := s.newDeps(ctx, &out, &errb)
	o := workerOptions{cmd: "add", name: j.Name, repo: j.Repo, ghFrom: j.GHFrom, gitName: workerDefaultGitName, noWait: true, noRestart: true, json: true}
	code := runWorkerAdd(o, d)
	var res workerLoginResult
	if json.NewDecoder(bytes.NewReader(out.Bytes())).Decode(&res) == nil && res.Worker == j.Name {
		j.ClaudeOK, j.GitHubOK, j.GitHubURL, j.ClaudeCommand = res.Claude.OK, res.GitHub.OK, res.GitHub.URL, res.Claude.Command
	}
	if code != 0 {
		s.fail(j, phaseFailed, "add", "add_failed")
		return
	}
	s.step(j, "add", "done", "")
	view, err := d.load("")
	if err != nil || view.path == "" {
		s.fail(j, phaseFailed, "config", "config_unusable")
		return
	}
	j.Config, j.Phase = view.path, phaseRestartPending
	if err := s.save(j); err != nil {
		s.fail(j, phaseFailed, "record", "store_unusable")
		return
	}
	if err := s.restart(j.Config); err != nil {
		s.step(j, "restart", "failed", "restart_failed")
		s.rollback(d, j, "restart_failed")
		return
	}
	j.Phase = phaseRestarting
	if err := s.save(j); err != nil {
		log.Printf("workers socket: the job record of %s could not be written", j.Name)
	}
	s.step(j, "restart", "requested", "")
}

// rollback takes the worker out of the config again (the same edit as `cirak worker remove`, which touches no file of the worker) and records why.
func (s *workerAddService) rollback(d workerDeps, j *workerAddJob, reason string) {
	// The backup of the config is named by the second (backupAndReplace refuses to overwrite one), and the add wrote its own a moment ago: each attempt
	// uses a later stamp, and the edit is idempotent, so a second attempt after a refused backup name is safe.
	code := 1
	for i := 1; i <= 3 && code != 0; i++ {
		at := s.now().Add(time.Duration(i) * 7 * time.Second)
		d.now = func() time.Time { return at }
		code, _ = workerWriteConfig(d, workerStep{io.Discard}, j.Config, func(data []byte) ([]byte, []string, error) { return removeWorkerRoot(data, j.Name) })
	}
	if code != 0 {
		s.fail(j, phaseFailed, "rollback", "rollback_failed")
		return
	}
	j.Phase, j.Reason = phaseRolledBack, reason
	if err := s.save(j); err != nil {
		log.Printf("workers socket: the job record of %s could not be written", j.Name)
	}
	s.step(j, "rollback", "done", reason)
}

// Resume runs once when a Bridge starts: a job whose restart was requested is finished here. The worker checks of the doctor decide; a refusal restores the config
// and asks for one more restart. A job older than workerJobMaxAge is only marked failed.
func (s *workerAddService) Resume() {
	defer s.release()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	names := []string{}
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".json"); ok && extWorkerNameShape.MatchString(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		j, err := s.load(n)
		if err != nil || (j.Phase != phaseRestarting && j.Phase != phaseRestartPending) {
			continue
		}
		if s.now().Sub(j.Updated) > workerJobMaxAge {
			s.fail(j, phaseFailed, "health", "interrupted")
			continue
		}
		d := s.newDeps(context.Background(), io.Discard, io.Discard)
		if d.doctor(j.Config, io.Discard) == 0 {
			j.Phase, j.Reason = phaseDone, ""
			_ = s.save(j)
			s.step(j, "health", "ok", "")
			continue
		}
		s.step(j, "health", "failed", "health_failed")
		s.rollback(d, j, "health_failed")
		if j.Phase == phaseRolledBack {
			if err := s.restart(j.Config); err != nil {
				s.step(j, "restart", "failed", "restart_failed")
			} else {
				s.step(j, "restart", "requested", "rollback")
			}
		}
	}
}

// WorkerAdd is the dashboard's read-only source (dashboard.WorkerAddSource). It writes nothing: it reads the job record and runs the two login status commands.
func (s *workerAddService) WorkerAdd(ctx context.Context, name string) (dashboard.WorkerAddModel, error) {
	m := dashboard.WorkerAddModel{}
	switch word, _ := s.ownerGate(); {
	case !s.socketOn:
		m.Blocked = "not_enabled"
	case word != "":
		m.Blocked = word
	}
	if name == "" {
		return m, nil
	}
	j, err := s.load(name)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	job := &dashboard.WorkerAddJob{Name: j.Name, Repo: j.Repo, Phase: j.Phase, Reason: j.Reason, Started: j.Started, Updated: j.Updated,
		ClaudeOK: j.ClaudeOK, GitHubOK: j.GitHubOK, GitHubURL: j.GitHubURL, ClaudeCommand: j.ClaudeCommand}
	if (j.Phase == phaseRestarting || j.Phase == phaseDone || j.Phase == phaseRestartPending) && s.liveCheck != nil {
		s.mu.Lock()
		cached := s.liveName == name && !s.liveAt.IsZero() && s.now().Sub(s.liveAt) < workerLiveCacheFor && s.now().Sub(s.liveAt) >= 0
		c, g := s.liveC, s.liveG
		s.mu.Unlock()
		if !cached {
			d := s.newDeps(ctx, io.Discard, io.Discard)
			cc, gg, err := s.liveCheck(ctx, d, name)
			if err != nil {
				cc, gg = job.ClaudeOK, job.GitHubOK
			} else {
				s.mu.Lock()
				s.liveName, s.liveAt, s.liveC, s.liveG = name, s.now(), cc, gg
				s.mu.Unlock()
			}
			c, g = cc, gg
		}
		job.ClaudeOK, job.GitHubOK = c, g
	}
	m.Job = job
	return m, nil
}

// prodLiveLogins runs the two status commands of one worker, as the add flow does (exit codes only).
func prodLiveLogins(ctx context.Context, d workerDeps, name string) (bool, bool, error) {
	view, err := d.load("")
	if err != nil {
		return false, false, err
	}
	home, err := d.home()
	if err != nil {
		return false, false, err
	}
	lc, err := workerLifecycleRoot("", view.get, d.uid)
	if err != nil {
		return false, false, err
	}
	p := newWorkerPaths(lc, claudeStateBase(d.sys, home), name)
	env := workerChildEnv(d, home, p)
	claude := view.get("CIRAK_CLAUDE_COMMAND")
	if claude == "" {
		claude = "claude"
	}
	return d.status(ctx, env, claude, "auth", "status") == 0, d.status(ctx, env, "gh", "auth", "status", "--hostname", "github.com") == 0, nil
}

// prodWorkerRestart hands the restart to the existing restart path through a transient unit of the service manager, outside the Bridge's own control group, so
// that stopping the Bridge does not stop the restart. Without systemd-run it is an error: the add is then rolled back and reported (nothing is half done).
func prodWorkerRestart(cfgPath string) error {
	run, err := exec.LookPath("systemd-run")
	if err != nil {
		return errors.New("systemd-run is not available")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe = cleanExecutablePath(exe)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, run, "--user", "--collect", "--quiet", "--on-active=3s", "--unit=cirak-worker-add-restart", "--", exe, "restart", "--config", cfgPath)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, io.Discard, io.Discard
	return cmd.Run()
}

func newWorkerAddService(env func(string) string, home string, uid int, readOnly bool) *workerAddService {
	s := &workerAddService{
		dir:      filepath.Join(claudeStateBase(os.Getenv, home), "cirak-worker-add"),
		userGate: prodWorkerAddGate(env, uid, workerAddProcNet),
		audit:    slogWorkerAddAudit, now: time.Now, run: func(f func()) { go f() }, rand: cryptorand.Reader,
		restart:   prodWorkerRestart,
		liveCheck: prodLiveLogins,
		socketOn:  env(console.EnvWorkersSocket) != "" && !readOnly,
	}
	// single writer (C P2-1, A P3-2): the service starts busy and Resume, which runs once after the socket is open, releases it, so no request can interleave with it
	s.busy = s.socketOn
	s.newDeps = func(ctx context.Context, stdout, stderr io.Writer) workerDeps {
		d := prodWorkerDeps(env, ctx)
		d.stdout, d.stderr, d.stdin = stdout, stderr, strings.NewReader("")
		return d
	}
	return s
}

type workersSocket struct {
	srv *http.Server
	ln  net.Listener
}

// openWorkersSocket serves the workers socket when console.workers_socket is set. Unset: nil, nil. A read-only process opens none; a same-user deployment opens
// none (the gate is asked again on every request). Its path must be none of the other sockets.
func openWorkersSocket(env func(string) string, svc *workerAddService, readOnly bool) (*workersSocket, error) {
	path := env(console.EnvWorkersSocket)
	if path == "" {
		return nil, nil
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket, console.EnvExtensionsSocket} {
		if env(other) == path {
			return nil, errors.New("console.workers_socket must not be the admin, dashboard, projects or extensions socket: every write surface has its own socket")
		}
	}
	if readOnly {
		log.Printf("console.workers_socket ignored: a read-only process opens no write socket")
		return nil, nil
	}
	if svc == nil {
		log.Printf("console.workers_socket not opened: the home directory is unusable")
		return nil, nil
	}
	if word, detail := svc.ownerGate(); word != "" {
		log.Printf("console.workers_socket not opened (%s): %s", word, detail)
		return nil, nil
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: svc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("workers socket: %v", err)
		}
	}()
	log.Printf("workers socket (D91, one POST template) listening on %s", path)
	return &workersSocket{srv: srv, ln: ln}, nil
}

// Close stops serving. It is safe on a nil value.
func (p *workersSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}

// workerAddServiceFromEnv builds the service for this process, or nil when the home directory is unusable.
func workerAddServiceFromEnv(env func(string) string, readOnly bool) *workerAddService {
	home, err := processHome()
	if err != nil {
		return nil
	}
	return newWorkerAddService(env, home, os.Geteuid(), readOnly)
}

// gateWorkersSameUser is the closed word for D91's literal rule (A P2-1, C P2-2): "enabled only where the Bridge runs as a different uid than the workers". The
// harness listener's uid (extensionsOwnerGate, ADR-040 3.1) is one half of it; the Claude workers the add creates are the other: every worker of a deployment must
// run under another uid than the Bridge.
const gateWorkersSameUser = "workers_same_user"

// workerLiveCacheFor is how long the job page reuses the two login status commands (a page refreshes every few seconds in every open tab).
const workerLiveCacheFor = 5 * time.Second

// workerUIDsOf returns the uids the configured Claude workers run as (a test seam). The production answer is prodWorkerUIDs.
var workerUIDsOf = prodWorkerUIDs

// workerAddProcNet reads the kernel's TCP tables for the listener half of the gate (a test seam).
var workerAddProcNet = prodProcNet

// prodWorkerUIDs: the only mode with a worker profile is harness.claude.mode single_user (ADR-035 D61; the worker keys are refused in two_user), and there the
// Claude CLI of a worker is a child of the Bridge and runs under the Bridge's own uid. No other mode gives a worker a uid this process can read (container mode,
// D89, has no setting for it yet: DESIGN-QUESTION of task #1481), so every other case is undeterminable and the gate fails closed.
func prodWorkerUIDs(env func(string) string, bridge int) ([]int, error) {
	mode, err := claudeModeOf(env)
	if err != nil {
		return nil, err
	}
	if mode == claudeModeSingleUser {
		return []int{bridge}, nil
	}
	return nil, errors.New("harness.claude.mode is " + mode + ": no worker profile exists there and no setting says which user a worker would run as")
}

// workersUIDGate answers the closed word for the workers: "" when every worker runs under another uid than the Bridge, gateWorkersSameUser when one runs as the
// Bridge, gateOwnerUnknown when it cannot be determined.
func workersUIDGate(env func(string) string, bridge int) (string, string) {
	uids, err := workerUIDsOf(env, bridge)
	if err != nil || len(uids) == 0 {
		why := "no worker uid is listed"
		if err != nil {
			why = err.Error()
		}
		return gateOwnerUnknown, "the user the Claude workers run as could not be determined, so adding one from the console is refused (fail closed): " + why
	}
	for _, u := range uids {
		if u == bridge {
			return gateWorkersSameUser, fmt.Sprintf("the Claude workers run as the Bridge's own user (uid %d, harness.claude.mode single_user): a process of that user could dial the workers socket, so adding a worker from the console is refused; add it with `cirak worker add NAME --repo OWNER/REPO` on the host", bridge)
		}
	}
	return "", ""
}

// prodWorkerAddGate is the whole D91 rule: the OpenCode listener's uid (ADR-040 3.1) and then the uid of every Claude worker must differ from the Bridge's. It is asked on
// every request and again when the socket would open.
func prodWorkerAddGate(env func(string) string, uid int, read func(string) ([]byte, error)) func() (string, string) {
	listener := prodExtensionsGate(env, uid, read)
	return func() (string, string) {
		if word, detail := listener(); word != "" {
			return word, detail
		}
		return workersUIDGate(env, uid)
	}
}

// cleanExecutablePath drops the " (deleted)" suffix that os.Executable gives after an in-place upgrade replaced the binary.
func cleanExecutablePath(p string) string { return strings.TrimSuffix(p, " (deleted)") }
