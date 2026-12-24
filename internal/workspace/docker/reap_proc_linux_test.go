//go:build linux

package docker

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// FIX-REAP-2 (#1794, P1 of #1789): the real kernel facts behind the lone-zombie rule, with real processes and no compiler: the test binary starts itself as a helper whose MAIN THREAD ends
// with the exit system call (not exit_group) while another thread keeps running, which is what a C program does with pthread_exit in main. The leader is then a zombie (state Z) with more
// than one thread, and a plain child that ended and was not reaped is a zombie with one.
func init() {
	if os.Getenv("CIRAK_TEST_LEADER_EXIT") != "1" {
		return
	}
	runtime.LockOSThread() // init runs on the main thread; this keeps it there
	go func() { time.Sleep(time.Minute) }()
	time.Sleep(100 * time.Millisecond) // the other thread is running before the leader ends
	_, _, _ = syscall.RawSyscall(syscall.SYS_EXIT, 0, 0, 0)
}

// statOf reads the state letter and the thread count of a process the way `ps -o stat,nlwp` reports them (fields 3 and 20 of /proc/<pid>/stat).
func statOf(pid int) (state string, nlwp int, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0, false
	}
	i := strings.LastIndexByte(string(b), ')')
	f := strings.Fields(string(b)[i+1:])
	if i < 0 || len(f) < 18 {
		return "", 0, false
	}
	n, _ := strconv.Atoi(f[17])
	return f[0], n, true
}

func waitFor(t *testing.T, pid int, want func(string, int) bool) (string, int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if s, n, ok := statOf(pid); ok && want(s, n) {
			return s, n
		}
	}
	s, n, _ := statOf(pid)
	t.Fatalf("pid %d never reached the wanted state: %q with %d threads", pid, s, n)
	return "", 0
}

func TestARealZombieLeaderWithARunningThreadIsALeftoverAndALoneZombieIsNot(t *testing.T) {
	// a leader that ended while a second thread runs
	h := exec.Command(os.Args[0])
	h.Env = append(os.Environ(), "CIRAK_TEST_LEADER_EXIT=1")
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Process.Kill(); _ = h.Wait() })
	s, n := waitFor(t, h.Process.Pid, func(s string, n int) bool { return s == "Z" && n > 1 })
	if r := (procRow{pid: h.Process.Pid, stat: s, nlwp: n}); r.zombie() {
		t.Fatalf("a zombie leader of %d threads was taken for a lone zombie: %+v", n, r)
	}
	// a child that ended and was not reaped (the test is its parent and has not waited)
	c := exec.Command("/bin/true")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Wait() })
	s, n = waitFor(t, c.Process.Pid, func(s string, n int) bool { return s == "Z" })
	if r := (procRow{pid: c.Process.Pid, stat: s, nlwp: n}); !r.zombie() || n != 1 {
		t.Fatalf("a real lone zombie was not taken for one: %+v", r)
	}
	// a stopped process is not a zombie
	sl := exec.Command("/bin/sleep", "30")
	if err := sl.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sl.Process.Kill(); _ = sl.Wait() })
	if err := sl.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	s, n = waitFor(t, sl.Process.Pid, func(s string, n int) bool { return strings.HasPrefix(s, "T") })
	if r := (procRow{pid: sl.Process.Pid, stat: s, nlwp: n}); r.zombie() {
		t.Fatalf("a stopped process is a zombie: %+v", r)
	}
}
