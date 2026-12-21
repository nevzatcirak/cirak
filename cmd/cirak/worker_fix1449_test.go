package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// F1449-FIX-D (#1464): the findings of the security reviews #1457 (C) and #1461 (A) on PR #1449.

// C P2-1: in --json mode the restart's output goes to the steps' stream (stderr), never to stdout, so stdout is still one JSON document.
func TestWorkerAddJSONRestartWritesToTheStepsStreamNotStdout(t *testing.T) {
	h := newWKHost(t)
	h.claudeLoggedIn, h.loginOnEnter = true, true
	h.restartWrites = "RESTART-OUTPUT\n"
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--json"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, h.out.String(), h.errOut.String())
	}
	if h.restarts != 1 {
		t.Fatalf("restarts %d", h.restarts)
	}
	dec := json.NewDecoder(bytes.NewReader(h.out.Bytes()))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, h.out.String())
	}
	if dec.More() || strings.Contains(h.out.String(), "RESTART-OUTPUT") {
		t.Errorf("stdout holds more than one document:\n%s", h.out.String())
	}
	if !strings.Contains(h.errOut.String(), "RESTART-OUTPUT") {
		t.Errorf("the restart's output did not reach the steps' stream:\n%s", h.errOut.String())
	}
	// without --json the restart prints to stdout, as before
	h2 := newWKHost(t)
	h2.loginOnEnter, h2.restartWrites = true, "RESTART-OUTPUT\n"
	if code := h2.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 0 || !strings.Contains(h2.out.String(), "RESTART-OUTPUT") {
		t.Errorf("code %d\n%s", code, h2.out.String())
	}
}

// C P2-1 (doc): a failure before the login step prints no JSON, and the help says so; scripts add --no-wait.
func TestWorkerUsageSaysWhatJSONAndGhFromMean(t *testing.T) {
	var errb bytes.Buffer
	if _, err := parseWorkerArgs([]string{"add"}, &errb); err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{"no JSON on stdout means the command stopped earlier", "scripts add --no-wait", "can read the repository (GET only; write permissions are not checked)", "share ONE token", "expiry, revocation and repository scope are the source's"} {
		if !strings.Contains(workerUsage, want) {
			t.Errorf("the usage text lacks %q", want)
		}
	}
	if strings.Contains(workerUsage, "has been checked against the repository") {
		t.Error("the usage still overstates the check")
	}
}

// C P2-2: after the copy the check runs once more under the NEW worker's GH_CONFIG_DIR; a failing copy is removed.
func TestWorkerAddGhFromChecksTheCopyUnderTheNewWorker(t *testing.T) {
	h := newWKHost(t)
	h.apiOK, h.claudeLoggedIn = true, true
	src := srcWorker(t, h, 0o600)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--gh-from", "a"); code != 0 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	newDir := filepath.Join(h.lifecycle, ".gh", "b")
	want := []string{filepath.Dir(src) + "|api repos/nevzatcirak/cirak", newDir + "|api repos/nevzatcirak/cirak"}
	if strings.Join(h.apiEnvs, ",") != strings.Join(want, ",") {
		t.Errorf("repository checks %v, want %v", h.apiEnvs, want)
	}
	out := h.out.String()
	for _, w := range []string{"can read nevzatcirak/cirak (GET only; write permissions are not checked)", "both workers now share ONE token", "expiry, revocation and repository scope are worker a's"} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "FAKE-TOKEN-CONTENT") {
		t.Error("the token reached the output")
	}
}

func TestWorkerAddGhFromRemovesACopyThatFailsTheCheckUnderTheNewWorker(t *testing.T) {
	h := newWKHost(t)
	h.apiOK, h.claudeLoggedIn, h.apiFailDir = true, true, string(filepath.Separator)+".gh"+string(filepath.Separator)+"b"
	srcWorker(t, h, 0o600)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--gh-from", "a"); code == 0 {
		t.Fatalf("accepted\n%s", h.out.String())
	}
	dst := filepath.Join(h.lifecycle, ".gh", "b", "hosts.yml")
	if _, err := os.Lstat(dst); err == nil {
		t.Error("the copied login stays after its check failed")
	}
	if len(h.fileRoots()) != 0 || h.restarts != 0 {
		t.Error("went on after a failed copy check")
	}
	if !strings.Contains(h.out.String(), "was removed") {
		t.Errorf("the removal is not said:\n%s", h.out.String())
	}
	if ents, _ := filepath.Glob(filepath.Join(h.lifecycle, ".gh", "b", ".hosts.yml.tmp*")); len(ents) != 0 {
		t.Errorf("a temporary file was left: %v", ents)
	}
}

// C P3-2: the poll is bounded by the clock, not by the number of sleeps; "timed out" is not "interrupted".
func TestWorkerAddPollIsBoundedByTheClockEvenWhenEachCheckIsSlow(t *testing.T) {
	h := newWKHost(t)
	h.checkCost = 30 * time.Second
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d\n%s", code, h.out.String())
	}
	if h.elapsed > 10*time.Minute+4*h.checkCost+workerPollEvery { // the first check before the poll and the last one that was started in time
		t.Errorf("the poll ran %v for a 10 minute bound", h.elapsed)
	}
	if n := len(h.sleeps); n >= 200 || n < 5 {
		t.Errorf("%d sleeps with a 30 s check", n)
	}
}

func TestWorkerAddPollTimedOutIsNotInterrupted(t *testing.T) {
	h := newWKHost(t)
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d", code)
	}
	if out := h.out.String(); !strings.Contains(out, "timed out waiting for the logins after 10m0s") || strings.Contains(out, "interrupted") {
		t.Errorf("output:\n%s", out)
	}
	h2 := newWKHost(t)
	h2.cancelAfter = 3
	if code := h2.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d", code)
	}
	if out := h2.out.String(); !strings.Contains(out, "interrupted while waiting") || strings.Contains(out, "timed out") {
		t.Errorf("output:\n%s", out)
	}
}

// A P3-4: the poll checks only the login that is still missing.
func TestWorkerAddPollChecksOnlyTheMissingLogin(t *testing.T) {
	h := newWKHost(t)
	h.claudeLoggedIn = true
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak"); code != 1 {
		t.Fatalf("code %d", code)
	}
	if h.statusCalls["claude"] != 1 {
		t.Errorf("claude was checked %d times, want once (it passed at the start)", h.statusCalls["claude"])
	}
	if h.statusCalls["gh"] < 200 {
		t.Errorf("gh was checked %d times", h.statusCalls["gh"])
	}
}

// A P3-2 and C P3-4: a temporary file left by a crash does not block a rerun, and none is left by a normal run.
func TestWorkerAddGhFromIgnoresALeftoverTemporaryFile(t *testing.T) {
	h := newWKHost(t)
	h.apiOK, h.claudeLoggedIn = true, true
	srcWorker(t, h, 0o600)
	dir := filepath.Join(h.lifecycle, ".gh", "b")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hosts.yml.tmp"), []byte("left by a crash"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--gh-from", "a"); code != 0 {
		t.Fatalf("a leftover temporary file blocked the rerun: %d\n%s", code, h.out.String())
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "hosts.yml")); string(got) != fakeHosts {
		t.Errorf("hosts.yml %q", got)
	}
	ents, _ := filepath.Glob(filepath.Join(dir, ".hosts.yml.tmp-*"))
	if len(ents) != 0 {
		t.Errorf("a temporary file was left: %v", ents)
	}
}

// A P3-3 and C P3-5: the source file checks, by value.
func TestReadOwnedPrivateFileChecks(t *testing.T) {
	dir := t.TempDir()
	uid := os.Getuid()
	mk := func(name string, size int, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := readOwnedPrivateFile(mk("ok", 10, 0o600), uid); err != nil {
		t.Errorf("a good file: %v", err)
	}
	if _, err := readOwnedPrivateFile(mk("max", maxHostsYML, 0o600), uid); err != nil {
		t.Errorf("a file of exactly %d bytes: %v", maxHostsYML, err)
	}
	for name, p := range map[string]string{"one over the bound": mk("big", maxHostsYML+1, 0o600), "empty": mk("empty", 0, 0o600), "mode 0640": mk("wide", 10, 0o640), "mode 0400": mk("ro", 10, 0o400)} {
		if _, err := readOwnedPrivateFile(p, uid); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the owner check: another uid is refused (the uid is an argument)
	if _, err := readOwnedPrivateFile(mk("mine", 10, 0o600), uid+1); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Errorf("another uid: %v", err)
	}
	// a link, a dangling link, a directory
	real := mk("real", 10, 0o600)
	if err := os.Symlink(real, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "nowhere"), filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"link", "dangling"} {
		if _, err := readOwnedPrivateFile(filepath.Join(dir, n), uid); err == nil {
			t.Errorf("%s: accepted", n)
		}
	}
	if _, err := readOwnedPrivateFile(dir, uid); err == nil {
		t.Error("a directory: accepted")
	}
	// a FIFO must be refused without blocking (O_NONBLOCK)
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no mkfifo here")
	}
	done := make(chan error, 1)
	go func() { _, err := readOwnedPrivateFile(fifo, uid); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a FIFO: accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a FIFO blocked the open")
	}
}

// C P3-3: the source worker's directories are real directories of the caller that nobody else can write.
func TestWorkerAddGhFromRefusesAnInsecureSourceDirectory(t *testing.T) {
	for name, mut := range map[string]func(t *testing.T, h *wkHost){
		"a linked worker directory": func(t *testing.T, h *wkHost) {
			real := filepath.Join(h.base, "elsewhere")
			if err := os.Rename(filepath.Join(h.lifecycle, ".gh", "a"), real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, filepath.Join(h.lifecycle, ".gh", "a")); err != nil {
				t.Fatal(err)
			}
		},
		"a group-writable worker directory": func(t *testing.T, h *wkHost) {
			if err := os.Chmod(filepath.Join(h.lifecycle, ".gh", "a"), 0o770); err != nil {
				t.Fatal(err)
			}
		},
		"a world-writable .gh": func(t *testing.T, h *wkHost) {
			if err := os.Chmod(filepath.Join(h.lifecycle, ".gh"), 0o757); err != nil {
				t.Fatal(err)
			}
		},
	} {
		h := newWKHost(t)
		h.apiOK, h.claudeLoggedIn = true, true
		srcWorker(t, h, 0o600)
		mut(t, h)
		if code := h.run("add", "b", "--repo", "nevzatcirak/cirak", "--gh-from", "a"); code == 0 {
			t.Errorf("%s: accepted\n%s", name, h.out.String())
		}
		if _, err := os.Lstat(filepath.Join(h.lifecycle, ".gh", "b", "hosts.yml")); err == nil {
			t.Errorf("%s: a hosts.yml was written", name)
		}
		if len(h.apiEnvs) != 0 {
			t.Errorf("%s: the source token was used (%v)", name, h.apiEnvs)
		}
	}
}

// A P2-1: only `add` installs a Ctrl-C and SIGTERM handler, and a second Ctrl-C kills (the handler is removed once the first one arrived).
func TestWorkerSignalContextIsForAddOnly(t *testing.T) {
	for _, args := range [][]string{{"remove", "b"}, {"remove", "b", "--delete-files"}, {}, {"nonsense"}} {
		ctx, stop := workerSignalContext(args)
		if ctx != nil {
			t.Errorf("%v: a signal context was made", args)
		}
		stop()
	}
	ctx, stop := workerSignalContext([]string{"add", "b", "--repo", "o/r"})
	defer stop()
	if ctx == nil {
		t.Fatal("add has no signal context")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a SIGINT did not end the context")
	}
}

// A P3-6: a cancelled git gets SIGINT first (so it can remove a half-made clone), not SIGKILL.
func TestProdWorkerGitInterruptsBeforeItKills(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "got-int")
	script := "#!/bin/sh\ntrap 'echo INT > " + marker + "; exit 0' INT\nwhile true; do sleep 0.05; done\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	_, _ = prodWorkerGit(ctx, dir, []string{"PATH=/usr/bin:/bin"}, "clone", "x", "y")
	if b, _ := os.ReadFile(marker); !strings.Contains(string(b), "INT") {
		t.Error("git was killed without an interrupt first")
	}
}

// The service runner writes to the writers it is given (the restart of `worker add --json` must not reach the process's own stdout).
func TestExecServiceRunnerWritesToItsOwnWriters(t *testing.T) {
	var out, errb bytes.Buffer
	r := execServiceRunner{stdout: &out, stderr: &errb}
	if err := r.Run(context.Background(), "sh", "-c", "echo to-out; echo to-err >&2"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "to-out\n" || errb.String() != "to-err\n" {
		t.Errorf("out %q err %q", out.String(), errb.String())
	}
}

// C P3-2: a status check of the poll cannot outlive the poll's end: the context it gets has the deadline.
func TestWorkerAddPollChecksCarryTheDeadline(t *testing.T) {
	h := newWKHost(t)
	deps := h.deps()
	var late int
	inner := deps.status
	start := deps.now()
	calls := 0
	deps.status = func(ctx context.Context, env []string, argv ...string) int {
		if calls++; calls <= 2 {
			return inner(ctx, env, argv...) // the first check of both logins, before the poll
		}
		if dl, ok := ctx.Deadline(); !ok || dl.After(start.Add(10*time.Minute+time.Second)) {
			late++
		}
		return inner(ctx, env, argv...)
	}
	h.out.Reset()
	h.errOut.Reset()
	if code := runWorker([]string{"add", "b", "--repo", "nevzatcirak/cirak"}, deps); code != 1 {
		t.Fatalf("code %d", code)
	}
	if late != 0 {
		t.Errorf("%d check(s) of the poll had no deadline or one past the bound", late)
	}
}

// A P2-1: a second Ctrl-C kills `cirak worker add` (the handler is removed once the first signal arrived). Run in a child process, because the second signal kills it.
func TestWorkerSignalContextSecondSignalKills(t *testing.T) {
	if os.Getenv("CIRAK_TEST_SIGNAL_CHILD") == "1" {
		ctx, _ := workerSignalContext([]string{"add", "b"})
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		<-ctx.Done()
		time.Sleep(200 * time.Millisecond) // the handler is removed after the first signal
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		time.Sleep(5 * time.Second)
		os.Exit(0) // not killed: the test fails
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerSignalContextSecondSignalKills$")
	cmd.Env = append(os.Environ(), "CIRAK_TEST_SIGNAL_CHILD=1")
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("the second Ctrl-C did not kill the process: %v", err)
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
		t.Errorf("exit %v, want death by SIGINT", err)
	}
}
