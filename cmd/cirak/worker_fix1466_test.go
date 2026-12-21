package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/console"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// F1466-FIX-D (#1481): the findings of the reviews #1476 (A) and #1477 (C) on PR #1466.

func envMap(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// A P2-1 / C P2-2: D91 says "enabled only where the Bridge runs as a different uid than the workers": the OpenCode listener AND every Claude worker.
func TestWorkerAddGateNeedsAnotherUidThanTheListenerAndEveryWorker(t *testing.T) {
	other := netFor(tcpLine(0, lo4, "0A", 1002), "")        // the harness listener runs as 1002
	sameL := netFor(tcpLine(0, lo4, "0A", ownerBridge), "") // the listener runs as the Bridge
	run := func(env map[string]string, read func(string) ([]byte, error)) string {
		env["OPENCODE_URL"] = "http://127.0.0.1:4096"
		w, _ := prodWorkerAddGate(envMap(env), ownerBridge, read)()
		return w
	}
	old := workerUIDsOf
	defer func() { workerUIDsOf = old }()

	// the production rule: a Claude worker (harness.claude.mode single_user, the only mode with a worker profile) runs as the Bridge's own uid
	if w := run(map[string]string{"CIRAK_CLAUDE_MODE": "single_user"}, other); w != gateWorkersSameUser {
		t.Errorf("listener elsewhere, single_user workers: %q, want %q", w, gateWorkersSameUser)
	}
	if w := run(map[string]string{"CIRAK_CLAUDE_MODE": "single_user"}, sameL); w != gateSameUser {
		t.Errorf("listener and workers the Bridge's: %q, want %q", w, gateSameUser)
	}
	// no mode names where the workers run: undeterminable, fail closed
	if w := run(map[string]string{}, other); w != gateOwnerUnknown {
		t.Errorf("two_user: %q, want %q", w, gateOwnerUnknown)
	}
	if w := run(map[string]string{"CIRAK_CLAUDE_MODE": "bogus"}, other); w != gateOwnerUnknown {
		t.Errorf("a bad mode: %q, want %q", w, gateOwnerUnknown)
	}
	// the seam: the uids every configured worker runs as
	for name, c := range map[string]struct {
		uids []int
		err  error
		want string
	}{
		"all different":                {[]int{1003, 1004}, nil, ""},
		"one worker the Bridge's":      {[]int{1003, ownerBridge}, nil, gateWorkersSameUser},
		"the only worker the Bridge's": {[]int{ownerBridge}, nil, gateWorkersSameUser},
		"unknown":                      {nil, errors.New("no way to tell"), gateOwnerUnknown},
		"an error with uids":           {[]int{1003}, errors.New("half an answer"), gateOwnerUnknown},
		"none listed":                  {nil, nil, gateOwnerUnknown},
	} {
		workerUIDsOf = func(func(string) string, int) ([]int, error) { return c.uids, c.err }
		if w := run(map[string]string{}, other); w != c.want {
			t.Errorf("%s: %q, want %q", name, w, c.want)
		}
	}
	// the listener rule stays first and unchanged
	workerUIDsOf = func(func(string) string, int) ([]int, error) { return []int{1003}, nil }
	if w := run(map[string]string{}, sameL); w != gateSameUser {
		t.Errorf("listener the Bridge's, workers elsewhere: %q, want %q", w, gateSameUser)
	}
	if w := run(map[string]string{}, netFor("", "")); w != gateOwnerUnknown {
		t.Errorf("listener unknown: %q, want %q", w, gateOwnerUnknown)
	}
}

func TestConfigCheckRefusesTheWorkersSocketWhenTheWorkersShareTheBridgesUid(t *testing.T) {
	var out bytes.Buffer
	rep := &report{out: &out}
	env := envMap(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": "/run/x/w.sock", "OPENCODE_URL": "http://127.0.0.1:4096", "CIRAK_CLAUDE_MODE": "single_user"})
	checkWorkersSocketOwner(rep, env, ownerBridge, netFor(tcpLine(0, lo4, "0A", 1002), ""))
	if rep.refused != 1 || !strings.Contains(out.String(), "Claude workers") || !strings.Contains(out.String(), "same user") {
		t.Errorf("refused %d %q", rep.refused, out.String())
	}
}

func TestTheWorkersSocketAnswers403WithTheWorkersWordAndOpensNothing(t *testing.T) {
	r := newWSRig(t)
	r.gate = func() (string, string) { return gateWorkersSameUser, "the Claude workers run as the Bridge's user" }
	resp := wsPost(r.svc, wsBody)
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), `"reason":"`+gateWorkersSameUser+`"`) {
		t.Errorf("%d %q", resp.Code, resp.Body.String())
	}
	if m, _ := r.svc.WorkerAdd(context.Background(), ""); m.Blocked != gateWorkersSameUser {
		t.Errorf("the page word %q", m.Blocked)
	}
}

// C P2-1 / A P3-2: a POST must not interleave with Resume: while Resume runs, the service is busy.
func TestAPostDuringResumeAnswersBusyAndWritesNothing(t *testing.T) {
	r := newWSRig(t)
	r.svc.busy = true // what newWorkerAddService does when the socket is on: busy until Resume has finished
	r.seedJob(t, phaseRestarting, time.Minute)
	in, release := make(chan struct{}), make(chan struct{})
	inner := r.svc.newDeps
	var first atomic.Bool
	r.svc.newDeps = func(ctx context.Context, o, e io.Writer) workerDeps {
		if first.CompareAndSwap(false, true) { // only Resume's own call blocks; a POST's must not
			close(in)
			<-release
		}
		return inner(ctx, o, e)
	}
	done := make(chan struct{})
	go func() { r.svc.Resume(); close(done) }()
	<-in
	before, _ := os.ReadFile(r.h.cf)
	resp := wsPost(r.svc, `{"name":"c","repo":"nevzatcirak/cirak"}`)
	if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), "busy") {
		t.Errorf("a POST during Resume: %d %q", resp.Code, resp.Body.String())
	}
	if after, _ := os.ReadFile(r.h.cf); !bytes.Equal(before, after) {
		t.Error("a POST during Resume touched the config")
	}
	close(release)
	<-done
	if r.svc.busy {
		t.Error("Resume left the service busy")
	}
	if resp := wsPost(r.svc, `{"name":"c","repo":"nevzatcirak/cirak"}`); resp.Code != http.StatusAccepted {
		t.Errorf("after Resume: %d %q", resp.Code, resp.Body.String())
	}
}

func TestANewServiceWithTheSocketOnStartsBusyUntilResume(t *testing.T) {
	home := t.TempDir()
	on := newWorkerAddService(envMap(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": "/run/x/w.sock"}), home, ownerBridge, false)
	if !on.busy {
		t.Error("the socket is on: the service must start busy until Resume")
	}
	off := newWorkerAddService(envMap(map[string]string{}), home, ownerBridge, false)
	if off.busy {
		t.Error("no socket: nothing to hold")
	}
	ro := newWorkerAddService(envMap(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": "/run/x/w.sock"}), home, ownerBridge, true)
	if ro.busy {
		t.Error("a read-only process never resumes and never serves")
	}
}

// A P3-1: the record says restart_pending when the restart is requested (a Bridge that died there is finished by Resume).
func TestTheRecordSaysRestartPendingWhenTheRestartIsRequested(t *testing.T) {
	r := newWSRig(t)
	var seen string
	r.svc.restart = func(cfg string) error {
		j, err := r.svc.load("b")
		if err == nil {
			seen = j.Phase
		}
		return nil
	}
	if resp := wsPost(r.svc, wsBody); resp.Code != http.StatusAccepted {
		t.Fatalf("%d %q", resp.Code, resp.Body.String())
	}
	if seen != phaseRestartPending {
		t.Errorf("the record said %q at the restart, want %q", seen, phaseRestartPending)
	}
}

// C P3-3: the audit line has exactly these keys; a field added later (a repository, a path) fails here.
func TestTheAuditLineHasExactlyTheClosedKeySet(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}})))
	defer slog.SetDefault(old)
	slogWorkerAddAudit(workerAddAudit{Operator: "op", Worker: "b", Step: "request", Outcome: "refused", Reason: "busy"})
	keys := []string{}
	for _, m := range regexp.MustCompile(`(?:^| )([a-z_]+)=`).FindAllStringSubmatch(buf.String(), -1) {
		keys = append(keys, m[1])
	}
	if got, want := strings.Join(keys, ","), "level,msg,event,source,operator,worker,step,outcome,reason"; got != want {
		t.Errorf("audit keys %q, want %q (line %q)", got, want, buf.String())
	}
}

// A P3-4: the job page runs the two status commands at every refresh: a few seconds of cache, and none for a rolled back job.
func TestTheLiveLoginChecksOfTheJobPageAreCached(t *testing.T) {
	r := newWSRig(t)
	wsPost(r.svc, wsBody)
	r.lives = 0
	for i := 0; i < 5; i++ {
		if m, err := r.svc.WorkerAdd(context.Background(), "b"); err != nil || m.Job == nil {
			t.Fatalf("%+v %v", m, err)
		}
	}
	if r.lives != 1 {
		t.Errorf("5 page loads ran %d live checks, want 1 (cached)", r.lives)
	}
	r.clock = r.clock.Add(workerLiveCacheFor + time.Second)
	_, _ = r.svc.WorkerAdd(context.Background(), "b")
	if r.lives != 2 {
		t.Errorf("after the cache time: %d live checks, want 2", r.lives)
	}
}

// A P3-5: a path that os.Executable gives after an in-place upgrade ends in " (deleted)".
func TestRestartPathLosesTheDeletedSuffix(t *testing.T) {
	for in, want := range map[string]string{"/usr/bin/cirak (deleted)": "/usr/bin/cirak", "/usr/bin/cirak": "/usr/bin/cirak", "/opt/a (deleted)/cirak": "/opt/a (deleted)/cirak"} {
		if got := cleanExecutablePath(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// C P3-7: the script's repository check stays looser than or equal to the server's: every repository the server accepts passes it.
func TestTheScriptsRepoCheckIsNeverStricterThanTheServers(t *testing.T) {
	src, err := os.ReadFile("../../internal/dashboard/assets/dashboard-extensions.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`!/(\^\[\^\\/\]\{1,\d+\}\\/\[\^\\/\]\{1,\d+\}\$)/\.test\(repo\)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("the script's repository check was not found (update this test with the script)")
	}
	js := regexp.MustCompile(strings.ReplaceAll(string(m[1]), `\/`, `/`))
	owner39, repo100 := strings.Repeat("a", 39), strings.Repeat("r", 100)
	for _, ok := range []string{"a/b", "nevzatcirak/cirak", "a-b/c.d_e", owner39 + "/" + repo100, "A1/x"} {
		if _, valid := decodeRepo(ok); !valid {
			t.Fatalf("test sample %q is not accepted by the server", ok)
		}
		if !js.MatchString(ok) {
			t.Errorf("the server accepts %q and the script refuses it", ok)
		}
	}
}

func decodeRepo(repo string) (string, bool) {
	req, ok := console.DecodeWorkerAdd([]byte(`{"name":"b","repo":"` + repo + `"}`))
	return req.Repo, ok
}

// A P3-4 (keyed): the cache holds one worker's answer; another worker's page asks again.
func TestTheLiveLoginCacheIsPerWorker(t *testing.T) {
	r := newWSRig(t)
	wsPost(r.svc, wsBody)
	c := r.job(t, "b")
	c.Name = "c"
	if err := r.svc.save(c); err != nil {
		t.Fatal(err)
	}
	r.lives = 0
	_, _ = r.svc.WorkerAdd(context.Background(), "b")
	_, _ = r.svc.WorkerAdd(context.Background(), "c")
	if r.lives != 2 {
		t.Errorf("two workers, %d live checks, want 2", r.lives)
	}
}

// The socket's own gate (the one newWorkerAddService builds, not a test's) refuses Claude workers that share the Bridge's uid, at every request and when the socket would open.
func TestTheServiceTheBridgeBuildsAsksTheWorkersToo(t *testing.T) {
	old := workerAddProcNet
	defer func() { workerAddProcNet = old }()
	workerAddProcNet = netFor(tcpLine(0, lo4, "0A", 1002), "") // the listener runs elsewhere
	env := envMap(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": filepath.Join(sockDir(t), "w.sock"), "OPENCODE_URL": "http://127.0.0.1:4096", "CIRAK_CLAUDE_MODE": "single_user"})
	svc := newWorkerAddService(env, t.TempDir(), ownerBridge, false)
	if w, _ := svc.ownerGate(); w != gateWorkersSameUser {
		t.Errorf("gate word %q, want %q", w, gateWorkersSameUser)
	}
	sock, err := openWorkersSocket(env, svc, false)
	if sock != nil || err != nil {
		sock.Close()
		t.Errorf("the socket opened for Claude workers that run as the Bridge: %v %v", sock, err)
	}
}
