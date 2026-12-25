//go:build linux

package wsrun

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// IDLE-MAIN (ADR-038 7.3, D118): `cirak-ws-run idle` is the main process of a workspace's container. It runs here as a process of its own (this test binary re-run), never in the test's
// own process: it reaps with wait4(-1), which would take the children of every other test.

type kid struct {
	pid   int
	state byte
}

// childrenOf lists the processes whose parent is pid, from /proc (state Z is a zombie: ended and not reaped).
func childrenOf(t *testing.T, pid int) []kid {
	t.Helper()
	es, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var out []kid
	for _, e := range es {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:]) // state ppid ...
		if len(f) < 2 {
			continue
		}
		if pp, _ := strconv.Atoi(f[1]); pp == pid {
			out = append(out, kid{n, f[0][0]})
		}
	}
	return out
}

func startIdle(t *testing.T) (*exec.Cmd, chan error) {
	t.Helper()
	c := exec.Command(os.Args[0])
	c.Env = []string{"WSRUN_HELPER=idle-orphans"}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	t.Cleanup(func() { _ = c.Process.Kill() })
	return c, done
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	if x, ok := err.(*exec.ExitError); ok {
		return x.ExitCode()
	}
	return -1
}

// What is reparented to the wrapper is reaped: no zombie stays, while the wrapper lives on.
func TestIdleReapsWhatIsReparentedToItAndStaysUp(t *testing.T) {
	c, done := startIdle(t)
	sawOrphan := false
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		ks := childrenOf(t, c.Process.Pid)
		if len(ks) > 0 {
			sawOrphan = true
		}
		if sawOrphan && len(ks) == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sawOrphan {
		t.Fatal("no orphan was ever reparented to the wrapper: the test did not set the scene")
	}
	if ks := childrenOf(t, c.Process.Pid); len(ks) != 0 {
		t.Fatalf("children left (a zombie that was not reaped): %v", ks)
	}
	select {
	case err := <-done:
		t.Fatalf("idle ended by itself: %v", err)
	default:
	}
}

func TestIdleEndsAtOnceWithZeroOnSigtermAndOnSigintAndSaysNothing(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		c, done := startIdle(t)
		time.Sleep(300 * time.Millisecond) // the handlers are in place
		start := time.Now()
		if err := c.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if code := exitCodeOf(err); code != 0 {
				t.Errorf("%v: exit %d (99 means it printed something)", sig, code)
			}
			if d := time.Since(start); d > 6*time.Second { // at once: a stop is not waited for the next backstop pass; the bound allows a host that is busy
				t.Errorf("%v: ended after %v", sig, d)
			}
		case <-time.After(12 * time.Second):
			t.Fatalf("%v: idle did not end", sig)
		}
	}
}

// PID 1 ignores a signal it has no handler for; idle keeps that: a hangup or a user signal does not end the container. Each signal gets a wrapper of its own, so one that did end it
// cannot hide another.
func TestIdleIgnoresEveryOtherSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGALRM} {
		c, done := startIdle(t)
		time.Sleep(300 * time.Millisecond)
		if err := c.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Errorf("%v ended idle: %v", sig, err)
		case <-time.After(400 * time.Millisecond):
		}
	}
}

// `idle` takes no argument: any other command line is the wrapper's refusal (nothing runs, the exit code 125 that the provider reads as "an old wrapper" when it is the main process).
func TestIdleWithAnArgumentIsRefused(t *testing.T) {
	for _, arg := range []string{"x", "--help", ""} {
		c := exec.Command(os.Args[0])
		c.Env = []string{"WSRUN_HELPER=idle-arg", "WSRUN_IDLE_ARG=" + arg}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		select {
		case err := <-done:
			if code := exitCodeOf(err); code != 125 {
				t.Errorf("idle %q: exit %d, want 125", arg, code)
			}
		case <-time.After(5 * time.Second): // a wrapper that took the argument would idle for ever: that is a failure of this test, not a hang of the package
			_ = c.Process.Kill()
			<-done
			t.Errorf("idle %q did not refuse: it kept running", arg)
		}
	}
}
