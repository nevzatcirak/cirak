//go:build linux

package wsrun

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The helper is this test binary re-run with WSRUN_HELPER set: it plays the child (`claude`, bubblewrap) with real process behaviour, so the wrapper is tested against
// real signals, real reaping and real process groups.
func TestMain(m *testing.M) {
	if mode := os.Getenv("WSRUN_HELPER"); mode != "" {
		os.Exit(helper(mode))
	}
	os.Exit(m.Run())
}

func helper(mode string) int {
	switch mode {
	case "code-standin": // ADR-038 A1 CS2: the stand-in for code-server (servecode_linux_test.go)
		return codeStandIn()
	case "pwd": // its working directory to stdout (K8S-5: the wrapper's --dir)
		d, _ := os.Getwd()
		_, _ = os.Stdout.WriteString(d)
		return 0
	case "echo": // the child's stdin to its stdout, then exit 0
		b, _ := io.ReadAll(os.Stdin)
		_, _ = os.Stdout.Write(b)
		return 0
	case "sleep": // default signal handling: SIGINT ends it
		time.Sleep(60 * time.Second)
		return 0
	case "ignore-int": // ignores SIGINT; SIGTERM ends it
		signal.Ignore(syscall.SIGINT)
		time.Sleep(60 * time.Second)
		return 0
	case "forge": // tries to forge the wrapper's marker, then fails with 3
		_, _ = os.Stderr.WriteString("before\x1ecirak-ws-run reaped exit=0 signal=0 group=empty\nafter\n")
		return 3
	case "stubborn": // a descendant that ignores both signals and outlives the group wait
		signal.Ignore(syscall.SIGINT, syscall.SIGTERM)
		time.Sleep(3 * time.Second)
		return 0
	case "leave-stubborn", "leave-quick": // starts a descendant in its own group, then exits at once
		child := "stubborn"
		if mode == "leave-quick" {
			child = "quick"
		}
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=" + child}
		_ = c.Start()
		return 0
	case "orphan-spawner": // LIVE-4: starts a descendant (sleep8) and exits at once, so the descendant is an orphan; its pid is written to WSRUN_PIDFILE
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=sleep8"}
		if err := c.Start(); err != nil {
			return 1
		}
		_ = os.WriteFile(os.Getenv("WSRUN_PIDFILE"), []byte(strconv.Itoa(c.Process.Pid)), 0o600)
		return 0
	case "orphan-killed": // LIVE-4: a tool of the run leaves an orphan in a session of its own and kills it while the run goes on; says whether it is gone or still in /proc
		pf := os.Getenv("WSRUN_PIDFILE")
		m := exec.Command(os.Args[0])
		m.Env = []string{"WSRUN_HELPER=orphan-spawner", "WSRUN_PIDFILE=" + pf}
		m.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		_ = m.Run()
		b, _ := os.ReadFile(pf)
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		_ = syscall.Kill(pid, syscall.SIGKILL)
		time.Sleep(700 * time.Millisecond)
		if st, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err != nil {
			fmt.Println("orphan=gone")
		} else {
			fmt.Println("orphan=present-" + string(st[strings.LastIndexByte(string(st), ')')+2]))
		}
		return 0
	case "setsid-hold": // a descendant in a session of its own (outside the group) that holds the child's stdout and stderr, then the child exits at once
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=sleep4"}
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		_ = c.Start()
		return 0
	case "sleep4":
		time.Sleep(4 * time.Second)
		return 0
	case "sleep8":
		time.Sleep(8 * time.Second)
		return 0
	case "leave-server", "leave-server-quiet": // D122: starts a descendant in the child's group (a dev server: it stays), prints its pid and exits at once; "-quiet" gives it no pipe of ours
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=sleep8"}
		if mode == "leave-server" {
			c.Stdout, c.Stderr = nil, nil
		}
		if err := c.Start(); err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString(strconv.Itoa(c.Process.Pid) + " " + strconv.Itoa(os.Getpid()) + "\n") // the descendant, then the child itself
		return 0
	case "leave-chatter": // D122 (R1907-C P3-1): a descendant in the child's group that holds the child's stdout and stderr and keeps writing to both; the child's last line is "done"
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=chatter"}
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			return 2
		}
		_, _ = os.Stdout.WriteString("done\n")
		return 0
	case "chatter":
		for i := 0; i < 400; i++ {
			_, _ = os.Stdout.WriteString("chatter\n")
			_, _ = os.Stderr.WriteString("chatter\n")
			time.Sleep(10 * time.Millisecond)
		}
		return 0
	case "zombie-parent": // R1907-C P3-2: a child that ends at once and is never waited for (a zombie of this process group) while this process lives
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=quick0"}
		_ = c.Start()
		time.Sleep(30 * time.Second) // longer than the test's poll for its premise (FIX-1925 P3-4 of review #1928); the test kills it
		return 0
	case "quick0":
		return 0
	case "leave-two": // two descendants that stay
		for i := 0; i < 2; i++ {
			c := exec.Command(os.Args[0])
			c.Env = []string{"WSRUN_HELPER=sleep8"}
			_ = c.Start()
		}
		return 0
	case "quick":
		time.Sleep(300 * time.Millisecond)
		return 0
	case "idle-arg": // IDLE-MAIN: `idle` with an argument must end by itself with the wrapper's refusal; if it did not, the parent's timeout says so
		var errb bytes.Buffer
		return Run([]string{"idle", os.Getenv("WSRUN_IDLE_ARG")}, Options{Stderr: &errb})
	case "idle-orphans": // IDLE-MAIN: the wrapper's `idle`, which once its signals are in place has two orphans reparented to it
		var out, errb bytes.Buffer
		code := Run([]string{"idle"}, Options{Stdout: &out, Stderr: &errb, IdleReady: func() {
			for i := 0; i < 2; i++ {
				c := exec.Command(os.Args[0])
				c.Env = []string{"WSRUN_HELPER=orphan-maker"}
				_ = c.Run()
			}
		}})
		if out.Len() != 0 || errb.Len() != 0 {
			return 99 // idle prints nothing
		}
		return code
	case "orphan-maker": // a child that starts a descendant and ends at once: the descendant is an orphan
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=quick"}
		_ = c.Start()
		return 0
	case "toolenv": // prints the PATH and JAVA_HOME the child sees (ADR-038 A11 slice 2 (c))
		_, _ = os.Stdout.WriteString("PATH=" + os.Getenv("PATH") + "\nJAVA_HOME=" + os.Getenv("JAVA_HOME") + "\n")
		return 0
	case "tokenenv": // prints what the child sees of the Claude token (ADR-038 A2 HP3)
		n := 0
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN=") {
				n++
			}
		}
		_, _ = os.Stdout.WriteString("tok=" + os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") + "\nn=" + string(rune('0'+n)) + "\n")
		return 0
	case "mk0600": // CONTAINER-UID: a program that makes a transcript with an explicit 0600 (and a 0700 directory) in the tree named by WSRUN_TREE, then ends
		d := os.Getenv("WSRUN_TREE") + "/proj"
		if os.MkdirAll(d, 0o700) != nil || os.Chmod(d, 0o700) != nil {
			return 3
		}
		if os.WriteFile(d+"/s.jsonl", []byte("{}\n"), 0o600) != nil {
			return 4
		}
		return 0
	case "true":
		return 0
	case "false":
		return 1
	}
	return 99
}

type out struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *out) Write(p []byte) (int, error) { o.mu.Lock(); defer o.mu.Unlock(); return o.b.Write(p) }
func (o *out) String() string              { o.mu.Lock(); defer o.mu.Unlock(); return o.b.String() }

type wrun struct {
	in             *io.PipeWriter
	stdout, stderr *out
	code           chan int
}

func start(t *testing.T, mode string, deadline string, o Options) *wrun {
	t.Helper()
	pr, pw := io.Pipe()
	r := &wrun{in: pw, stdout: &out{}, stderr: &out{}, code: make(chan int, 1)}
	o.Env = append([]string{"WSRUN_HELPER=" + mode}, o.Env...)
	o.Stdin, o.Stdout, o.Stderr = pr, r.stdout, r.stderr
	if o.Grace == 0 {
		o.Grace = 300 * time.Millisecond
	}
	if o.GroupWait == 0 {
		o.GroupWait = 2 * time.Second
	}
	go func() { r.code <- Run([]string{"run", "--deadline-seconds", deadline, "--", os.Args[0]}, o) }()
	t.Cleanup(func() { _ = pw.Close() })
	return r
}

func (r *wrun) send(t *testing.T, typ byte, p []byte) {
	t.Helper()
	done := make(chan error, 1)
	go func() { _, err := r.in.Write(AppendFrame(nil, typ, p)); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("frame %c: %v", typ, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("frame %c: the wrapper does not read its input", typ)
	}
}

func (r *wrun) wait(t *testing.T, bound time.Duration) (int, Result) {
	t.Helper()
	select {
	case c := <-r.code:
		s := r.stderr.String()
		i := strings.IndexByte(s, Sep)
		if i < 0 {
			t.Fatalf("no marker; stderr %q", s)
		}
		if strings.IndexByte(s[i+1:], Sep) >= 0 {
			t.Fatalf("more than one record separator on stderr: %q", s)
		}
		res, ok := ParseMarker(s[i:])
		if !ok || !strings.HasSuffix(s, "\n") {
			t.Fatalf("the marker is not the last line or does not parse: %q", s)
		}
		return c, res
	case <-time.After(bound):
		t.Fatalf("the wrapper did not exit within %v", bound)
	}
	return 0, Result{}
}

// U4: the child's input arrives through data frames and its end through the EOF frame; its output is passed through byte for byte; the marker reports the exit and
// an empty group.
func TestTheWrapperForwardsStdinAndReportsTheReap(t *testing.T) {
	r := start(t, "echo", "60", Options{})
	r.send(t, FrameData, []byte(`{"type":"user","message":"hi"}`+"\n"))
	r.send(t, FrameData, []byte("second\n"))
	r.send(t, FrameEOF, nil)
	code, res := r.wait(t, 10*time.Second)
	if code != 0 || res != (Result{Code: 0, Signal: 0, GroupEmpty: true}) {
		t.Fatalf("code %d, result %+v", code, res)
	}
	if got := r.stdout.String(); got != `{"type":"user","message":"hi"}`+"\nsecond\n" {
		t.Fatalf("stdout %q", got)
	}
}

// U4: an interrupt frame is SIGINT to the child's group; the marker proves the child was reaped.
func TestAnInterruptFrameStopsTheChildAndTheMarkerProvesTheReap(t *testing.T) {
	r := start(t, "sleep", "60", Options{})
	time.Sleep(200 * time.Millisecond)
	r.send(t, FrameEOF, nil)
	r.send(t, FrameInt, nil)
	code, res := r.wait(t, 10*time.Second)
	if res.Signal != int(syscall.SIGINT) || res.Code != 128+int(syscall.SIGINT) || !res.GroupEmpty || code != 0 {
		t.Fatalf("code %d, result %+v", code, res)
	}
}

// U4: a child that ignores SIGINT is ended by the TERM frame (the runner's second step); nothing stronger exists.
func TestATermFrameStopsAChildThatIgnoresTheInterrupt(t *testing.T) {
	r := start(t, "ignore-int", "60", Options{})
	time.Sleep(200 * time.Millisecond)
	r.send(t, FrameInt, nil)
	select {
	case c := <-r.code:
		t.Fatalf("the child ignoring SIGINT exited after the interrupt alone: %d", c)
	case <-time.After(500 * time.Millisecond):
	}
	r.send(t, FrameTerm, nil)
	_, res := r.wait(t, 10*time.Second)
	if res.Signal != int(syscall.SIGTERM) || !res.GroupEmpty {
		t.Fatalf("result %+v", res)
	}
}

// U4: the run cap holds without the Bridge: at the deadline the wrapper sends SIGINT itself (then SIGTERM after the grace).
func TestTheDeadlineStopsTheChildWithoutTheBridge(t *testing.T) {
	r := start(t, "sleep", "1", Options{})
	began := time.Now()
	_, res := r.wait(t, 10*time.Second)
	if res.Signal != int(syscall.SIGINT) || !res.GroupEmpty || time.Since(began) < 900*time.Millisecond {
		t.Fatalf("result %+v after %v", res, time.Since(began))
	}
	r2 := start(t, "ignore-int", "1", Options{})
	_, res = r2.wait(t, 10*time.Second)
	if res.Signal != int(syscall.SIGTERM) || !res.GroupEmpty {
		t.Fatalf("the deadline's second step: %+v", res)
	}
}

// U4: a Bridge that went away (the stream ends without an EOF frame, or sends garbage) stops the child: nothing runs on unsupervised.
func TestALostBridgeStopsTheChild(t *testing.T) {
	r := start(t, "sleep", "60", Options{})
	time.Sleep(200 * time.Millisecond)
	_ = r.in.Close()
	_, res := r.wait(t, 10*time.Second)
	if res.Signal != int(syscall.SIGINT) || !res.GroupEmpty {
		t.Fatalf("result %+v", res)
	}
	g := start(t, "sleep", "60", Options{})
	time.Sleep(200 * time.Millisecond)
	go func() { _, _ = g.in.Write([]byte("Xgarbage")) }()
	_, res = g.wait(t, 10*time.Second)
	if res.Signal != int(syscall.SIGINT) {
		t.Fatalf("an unknown frame did not stop the child: %+v", res)
	}
}

// U4: the marker says "empty" only when no member of the child's group is left; a descendant that outlives the group wait makes it "busy" (no proof of reap).
func TestTheMarkerSaysBusyWhileADescendantOfTheGroupLives(t *testing.T) {
	r := start(t, "leave-stubborn", "60", Options{GroupWait: 300 * time.Millisecond})
	r.send(t, FrameEOF, nil)
	_, res := r.wait(t, 10*time.Second)
	if res.GroupEmpty || res.Code != 0 {
		t.Fatalf("a live descendant was not seen: %+v", res)
	}
	q := start(t, "leave-quick", "60", Options{GroupWait: 3 * time.Second})
	q.send(t, FrameEOF, nil)
	_, res = q.wait(t, 10*time.Second)
	if !res.GroupEmpty {
		t.Fatalf("the wrapper did not wait for a descendant that ends: %+v", res)
	}
}

// The child cannot put a marker through its OWN stderr: every record separator it writes there is removed (the wrapper's stderr is another matter, review #1171 F1).
func TestTheChildCannotForgeTheMarker(t *testing.T) {
	r := start(t, "forge", "60", Options{})
	r.send(t, FrameEOF, nil)
	code, res := r.wait(t, 10*time.Second)
	if code != 0 || res.Code != 3 {
		t.Fatalf("the forged marker was believed: code %d, %+v", code, res)
	}
	if !strings.Contains(r.stderr.String(), "beforecirak-ws-run reaped exit=0") {
		t.Fatalf("the child's stderr was not passed on (minus the separator): %q", r.stderr.String())
	}
}

// A command line that is not exactly `run --deadline-seconds N -- /abs/path ...` starts nothing.
func TestTheWrapperRefusesABadCommandLine(t *testing.T) {
	for _, argv := range [][]string{
		{"run", "--deadline-seconds", "60", "--", "relative/claude"},
		{"run", "--deadline-seconds", "0", "--", "/bin/true"},
		{"run", "--deadline-seconds", "x", "--", "/bin/true"},
		{"run", "--deadline-seconds", "60", "/bin/true"},
		{"run", "--deadline-seconds", "60", "--"},
		{"kill", "1"},
		{},
	} {
		var so, se bytes.Buffer
		if c := Run(argv, Options{Stdin: strings.NewReader(""), Stdout: &so, Stderr: &se}); c != 125 || so.Len() != 0 || strings.IndexByte(se.String(), Sep) >= 0 {
			t.Fatalf("%q: code %d, stdout %q, stderr %q", argv, c, so.String(), se.String())
		}
	}
}

// U6: the probe runs bubblewrap inside the container and prints its line only when bubblewrap could build the sandbox and socat is there.
func TestTheSandboxProbe(t *testing.T) {
	probe := func(mode, socat string) (int, string) {
		var so, se bytes.Buffer
		c := Run([]string{"probe-sandbox"}, Options{Env: []string{"WSRUN_HELPER=" + mode}, Stdin: strings.NewReader(""), Stdout: &so, Stderr: &se, Bwrap: os.Args[0], Socat: socat, ProbeCmd: []string{"/bin/true"}})
		return c, so.String()
	}
	if c, o := probe("true", os.Args[0]); c != 0 || o != SandboxActive+"\n" {
		t.Fatalf("an active sandbox: %d %q", c, o)
	}
	if c, o := probe("false", os.Args[0]); c == 0 || strings.Contains(o, SandboxActive) {
		t.Fatalf("bubblewrap failed but the probe passed: %d %q", c, o)
	}
	if c, o := probe("true", "/nonexistent/socat"); c == 0 || strings.Contains(o, SandboxActive) {
		t.Fatalf("socat is missing but the probe passed: %d %q", c, o)
	}
}

// ADR-021 section 4: the wrapper never sends SIGKILL.
func TestTheWrapperNeverKills(t *testing.T) {
	for _, f := range []string{"run.go", "run_linux.go", "protocol.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.Contains(string(b), "SIGKILL") || strings.Contains(string(b), "Process.Kill") {
			t.Fatalf("%s names a kill", f)
		}
	}
}

// Review #1171 F1 (task #1173): the wrapper exits 0 when, and only when, it reaped the child and wrote its marker; the child's own code is in the marker. Any other end of the
// wrapper (a signal, a SIGKILL by a same-uid child) is a code other than 0, which the Bridge reads as "not proven".
func TestTheWrapperExitsZeroOnlyAfterItsOwnReap(t *testing.T) {
	r := start(t, "false", "60", Options{})
	r.send(t, FrameEOF, nil)
	code, res := r.wait(t, 10*time.Second)
	if code != 0 || res.Code != 1 || !res.GroupEmpty {
		t.Fatalf("code %d, %+v", code, res)
	}
}

// Review #1171 F3: a descendant outside the group (setsid) that keeps the child's pipes open cannot hang the wrapper: the copies are waited for a bounded time, and the
// marker then says "busy" (nothing is proven).
func TestADescendantOutsideTheGroupHoldingAPipeCannotHangTheWrapper(t *testing.T) {
	r := start(t, "setsid-hold", "60", Options{GroupWait: 500 * time.Millisecond})
	r.send(t, FrameEOF, nil)
	began := time.Now()
	_, res := r.wait(t, 3*time.Second)
	if res.GroupEmpty {
		t.Fatalf("a held pipe was reported as a proven reap: %+v", res)
	}
	if d := time.Since(began); d > 2500*time.Millisecond {
		t.Fatalf("the wrapper waited %v", d)
	}
}

// D122: a group that stays (a dev server the run left behind) is not waited for to the end of GroupWait: once its live members have not changed for the settle time the wrapper writes
// its marker (busy, with the count) and exits 0. The child's own exit code is in the marker as always.
func TestAGroupThatStaysIsNotWaitedForToTheEndOfTheGroupWait(t *testing.T) {
	r := start(t, "leave-two", "60", Options{GroupWait: 6 * time.Second, Settle: 300 * time.Millisecond})
	r.send(t, FrameEOF, nil)
	began := time.Now()
	code, res := r.wait(t, 5*time.Second)
	if d := time.Since(began); d > 3*time.Second {
		t.Fatalf("the wrapper waited %v for a group that stays", d)
	}
	if code != 0 || res.Code != 0 || res.GroupEmpty || res.Left != 2 {
		t.Fatalf("code %d, %+v: want a normal exit, a busy group and two left", code, res)
	}
	if !strings.Contains(r.stderr.String(), " group=busy left=2\n") {
		t.Fatalf("the marker: %q", r.stderr.String())
	}
}

// D122: a group that is only slow to end is still waited for: its members change, so the settle time never runs out, and the marker says empty with no count.
func TestAGroupThatIsEndingIsStillWaitedFor(t *testing.T) {
	r := start(t, "leave-quick", "60", Options{GroupWait: 3 * time.Second, Settle: 2 * time.Second})
	r.send(t, FrameEOF, nil)
	_, res := r.wait(t, 10*time.Second)
	if !res.GroupEmpty || res.Left != 0 {
		t.Fatalf("a descendant that ends was not waited for: %+v", res)
	}
	if strings.Contains(r.stderr.String(), "left=") {
		t.Fatalf("an empty group carries a count: %q", r.stderr.String())
	}
}

// D122: nothing signals what stays: not the deadline that fires after the child was reaped, not a SIGINT or SIGTERM frame that arrives after it, not the stop that follows them.
func TestTheWrapperNeverSignalsWhatStaysOfTheGroup(t *testing.T) {
	r := start(t, "leave-server", "2", Options{GroupWait: 6 * time.Second, Settle: 2500 * time.Millisecond, Grace: 100 * time.Millisecond})
	r.send(t, FrameEOF, nil)
	var pid, child int
	for i := 0; i < 100 && pid == 0; i++ {
		if f := strings.Fields(r.stdout.String()); len(f) == 2 {
			pid, _ = strconv.Atoi(f[0])
			child, _ = strconv.Atoi(f[1])
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the child did not name its descendant")
	}
	// the frames must arrive after the child was reaped (its /proc entry is gone). Sent at once, or after a fixed sleep, they signalled the live child on a loaded host or under -race (seen).
	for i := 0; i < 500; i++ {
		if _, err := os.Stat("/proc/" + strconv.Itoa(child)); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.send(t, FrameInt, nil)
	r.send(t, FrameTerm, nil)
	_, res := r.wait(t, 8*time.Second) // the deadline (2 s) falls inside the settle time
	if res.Left != 1 || res.GroupEmpty {
		t.Fatalf("%+v", res)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("what stayed of the group was signalled: %v", err)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// D122: the count is of live members; and a marker with a count is read back exactly, a count with an empty group or out of range is not a marker.
func TestTheMarkerCarriesTheCountOfWhatStayedAndNothingElse(t *testing.T) {
	line := Marker(Result{Code: 3, Signal: 0, GroupEmpty: false, Left: 2})
	if line != "\x1ecirak-ws-run reaped exit=3 signal=0 group=busy left=2\n" {
		t.Fatalf("%q", line)
	}
	if got, ok := ParseMarker(line); !ok || got != (Result{Code: 3, Left: 2}) {
		t.Fatalf("%+v %v", got, ok)
	}
	if Marker(Result{GroupEmpty: true}) != "\x1ecirak-ws-run reaped exit=0 signal=0 group=empty\n" || Marker(Result{}) != "\x1ecirak-ws-run reaped exit=0 signal=0 group=busy\n" {
		t.Fatal("a marker with no count changed")
	}
	for _, bad := range []string{
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=empty left=1\n",
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=busy left=0\n",
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=busy left=-1\n",
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=busy left=4097\n",
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=busy left=x\n",
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=busy count=1\n",
		"\x1ecirak-ws-run reaped exit=0 signal=0 group=busy left=1 more=1\n",
	} {
		if _, ok := ParseMarker(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// R1907-C P3-1: a leftover that holds the run's pipes and keeps writing to them: the child's last line arrives and the marker is the LAST line on stderr.
func TestALeftoverThatHoldsThePipesLeavesTheMarkerAsTheLastLine(t *testing.T) {
	r := start(t, "leave-chatter", "60", Options{GroupWait: 4 * time.Second, Settle: 500 * time.Millisecond})
	r.send(t, FrameEOF, nil)
	_, res := r.wait(t, 8*time.Second)
	if res.GroupEmpty || res.Left != 1 {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(r.stdout.String(), "done\n") {
		t.Fatalf("the child's last line did not arrive: %q", r.stdout.String())
	}
	errs := strings.TrimRight(r.stderr.String(), "\n")
	last := errs[strings.LastIndexByte(errs, '\n')+1:]
	if !strings.Contains(last, "group=busy left=1") {
		t.Fatalf("the last line of stderr is not the marker: %q", last)
	}
}

// R1907-C P3-2: a zombie of the group is no member: it runs nothing, and a group of lone zombies is not a leftover (the parent, alive, is the one member).
func TestAZombieOfTheGroupIsNotAMember(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{"WSRUN_HELPER=zombie-parent"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	g := &group{pgid: cmd.Process.Pid}
	zombies := func() int {
		n := 0
		ents, _ := os.ReadDir("/proc")
		for _, e := range ents {
			if b, err := os.ReadFile("/proc/" + e.Name() + "/stat"); err == nil {
				if i := strings.LastIndexByte(string(b), ')'); i > 0 {
					if f := strings.Fields(string(b)[i+1:]); len(f) > 3 && f[0] == "Z" && f[1] == strconv.Itoa(cmd.Process.Pid) {
						n++
					}
				}
			}
		}
		return n
	}
	for i := 0; i < 400 && zombies() == 0; i++ { // the quick child has ended and is a zombie (a slow start under -race: wait for it, do not guess)
		time.Sleep(25 * time.Millisecond)
	}
	if n := zombies(); n != 1 {
		t.Fatalf("the test's own premise: %d zombies of the parent, want 1", n)
	}
	m, ok := g.members()
	if !ok || len(m) != 1 || m[0] != cmd.Process.Pid {
		t.Fatalf("members %v %v: a zombie was counted", m, ok)
	}
}

// LIVE-4 (task #2119, the rc.23 live test: "the child of git survived the timeout"): the wrapper of a run is the subreaper, so an orphan of a tool of the run is adopted by it even when it
// is in a session of its own, and it must be reaped when it ends, not at the end of the run: waiting for the child's process group only left it a zombie for the whole run.
func TestAnOrphanOfAnotherSessionThatIsKilledWhileTheRunGoesOnIsReapedAtOnce(t *testing.T) {
	pf := filepath.Join(t.TempDir(), "pid")
	r := start(t, "orphan-killed", "60", Options{Subreaper: true, Env: []string{"WSRUN_PIDFILE=" + pf}})
	r.send(t, FrameEOF, nil)
	r.wait(t, 15*time.Second)
	if got := r.stdout.String(); !strings.Contains(got, "orphan=gone") {
		t.Fatalf("the killed orphan was not reaped while the run went on: %q", got)
	}
}

// K8S-5 (task #2640): pods/exec has no working directory of its own, so the wrapper takes the child's from `--dir`, an absolute clean path, at most once and before the dashes;
// any other form refuses the command line before a child exists.
func TestTheWrapperRunsTheChildInTheDirectoryItIsGiven(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) (int, string, string) {
		var o, e out
		pr, pw := io.Pipe() // the Bridge stays: an end of its frames would be a lost Bridge
		defer pw.Close()
		code := Run(append(append([]string{"run", "--deadline-seconds", "5"}, args...), "--", os.Args[0]), Options{Env: []string{"WSRUN_HELPER=pwd"}, Dir: "/", Stdin: pr,
			Stdout: &o, Stderr: &e, Grace: 300 * time.Millisecond, GroupWait: 2 * time.Second})
		return code, o.String(), e.String()
	}
	if code, o, e := run("--dir", dir); code != 0 || o != dir || !strings.Contains(e, "group=empty") {
		t.Errorf("--dir %s: exit %d, stdout %q, stderr %q", dir, code, o, e)
	}
	for _, bad := range [][]string{{"--dir", "rel"}, {"--dir", dir + "/../x"}, {"--dir", ""}, {"--dir", dir, "--dir", dir}, {"--dir"}} {
		if code, o, e := run(bad...); code != 125 || o != "" || !strings.Contains(e, "refused command line") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", bad, code, o, e)
		}
	}
}
