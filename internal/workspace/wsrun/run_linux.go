//go:build linux

package wsrun

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// group is the child's process group: the child is its leader (Setpgid), so its pid is the group id. Signals go to the whole group, and only SIGINT and SIGTERM exist here.
type group struct {
	mu   sync.Mutex
	pgid int
	gone bool // the leader was reaped: what is left of the group is never signalled again (D122)
}

func (g *group) signal(sig syscall.Signal) {
	if sig != syscall.SIGINT && sig != syscall.SIGTERM {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gone {
		return
	}
	_ = syscall.Kill(-g.pgid, sig)
}

// leaderGone is called when the leader was reaped, under the group's lock: a signal sent before it is sent, a signal asked after it is not (the pgid may even be reused).
func (g *group) leaderGone() {
	g.mu.Lock()
	g.gone = true
	g.mu.Unlock()
}

// empty reports whether no process of the group exists: kill(-pgid, 0) answers ESRCH only then (EPERM or success mean members exist).
func (g *group) empty() bool {
	return syscall.Kill(-g.pgid, 0) == syscall.ESRCH
}

// members is the live (not zombie) processes whose process group is this group, by a read of /proc; ok is false when /proc cannot be read. A zombie is not counted: it runs nothing, and
// a lone zombie is no leftover (ADR-038 A7).
func (g *group) members() ([]int, bool) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	var out []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid < 1 {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue // gone while it was read
		}
		i := strings.LastIndexByte(string(b), ')') // the command name may hold spaces and parentheses: the fields follow the last one
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b)[i+1:])
		if len(f) < 3 || f[0] == "Z" || f[0] == "X" {
			continue
		}
		if pg, err := strconv.Atoi(f[2]); err == nil && pg == g.pgid {
			out = append(out, pid)
		}
	}
	sort.Ints(out)
	return out, true
}

func run(deadline time.Duration, path string, args []string, o Options) int {
	if o.Subreaper {
		// PR_SET_CHILD_SUBREAPER = 36: an orphaned descendant is re-parented to the wrapper, which reaps it below
		if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, 36, 1, 0); e != 0 {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: cannot become the subreaper\n")
			return 125
		}
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return startFailed(o, err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return startFailed(o, err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		return startFailed(o, err)
	}
	proc, err := os.StartProcess(path, append([]string{path}, args...), &os.ProcAttr{
		Dir: o.Dir, Env: o.Env, Files: []*os.File{inR, outW, errW}, Sys: &syscall.SysProcAttr{Setpgid: true},
	})
	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()
	if err != nil {
		_ = inW.Close()
		_ = outR.Close()
		_ = errR.Close()
		return startFailed(o, err)
	}
	g := &group{pgid: proc.Pid}
	ferr := &sepFilter{w: o.Stderr}

	var copies sync.WaitGroup
	copies.Add(2)
	go func() { defer copies.Done(); _, _ = io.Copy(o.Stdout, outR) }()
	go func() { defer copies.Done(); _, _ = io.Copy(ferr, errR) }()

	// the child's stdin: data frames are queued to a writer of their own, so a child that does not read never delays a stop request
	stdin := make(chan []byte, 256)
	go func() {
		for p := range stdin {
			if _, err := inW.Write(p); err != nil {
				break
			}
		}
		_ = inW.Close()
		for range stdin {
		}
	}()

	exited := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { // the wrapper's own stop (deadline, lost Bridge): SIGINT, then SIGTERM after the grace while anything of the group is left
		stopOnce.Do(func() {
			select {
			case <-exited: // D122: the child is gone; what stays of its group is not signalled, by the deadline or by a lost Bridge or by anything
				return
			default:
			}
			go func() {
				g.signal(syscall.SIGINT)
				select {
				case <-exited:
				case <-time.After(o.Grace):
				}
				if !g.empty() {
					g.signal(syscall.SIGTERM)
				}
			}()
		})
	}

	go func() { // the Bridge's frames
		closed := false
		closeIn := func() {
			if !closed {
				closed = true
				close(stdin)
			}
		}
		for {
			typ, p, err := ReadFrame(o.Stdin)
			if err != nil {
				closeIn()
				select {
				case <-exited:
				default:
					stop() // a lost Bridge (or garbage): nothing runs on unsupervised
				}
				return
			}
			switch typ {
			case FrameData:
				if !closed && len(p) > 0 {
					stdin <- p
				}
			case FrameEOF:
				closeIn()
			case FrameInt:
				g.signal(syscall.SIGINT)
			case FrameTerm:
				g.signal(syscall.SIGTERM)
			}
		}
	}()

	timer := time.AfterFunc(deadline, stop)
	defer timer.Stop()

	stopRepair := startRepair(o.RepairDir, o.RepairTick)
	status, ok, left := reap(g, proc.Pid, exited, o.GroupWait, o.Settle, o.Subreaper)
	stopRepair() // the last pass is made once the child is reaped and before the marker is written
	res := Result{GroupEmpty: ok && g.empty()}
	if ok && !res.GroupEmpty {
		res.Left = min(max(left, 1), MaxLeft) // the group stays: at least one member is there, whatever the read of /proc said
	}
	switch {
	case !ok:
		res.Code = 125 // the child's status was not read: nothing is proved
	case status.Signaled():
		res.Signal = int(status.Signal())
		res.Code = 128 + res.Signal
	default:
		res.Code = status.ExitStatus()
	}
	// the copies end at EOF once every writer of the pipes is gone; a descendant outside the group (setsid) can still hold one, so the wait is bounded and a pipe that is
	// still held means nothing is proven (review #1171 F3)
	bound := 200 * time.Millisecond
	if res.GroupEmpty {
		bound = o.GroupWait
	}
	if !waitBounded(&copies, bound) {
		res.GroupEmpty = false
	}
	_ = outR.Close()
	_ = errR.Close()
	ferr.seal(res)
	if !ok {
		return 125
	}
	// 0 says "the wrapper reaped the child and wrote its marker"; the child's own code is in the marker. Any other end of the wrapper (a signal, a kill by a same-uid
	// process) is not 0, and the Bridge reads it as not proven (review #1171 F1).
	return 0
}

// reap waits for the child (the group leader) and reaps every other member of its group that is the wrapper's child (an orphan, with the subreaper), then waits for the group to
// empty: up to bound, and no longer than settle once its live members have stopped changing (D122: a group that stays is not waited for to the end of bound). It returns the child's
// own status and, when the group stays, how many live members it counted.
func reap(g *group, pid int, exited chan struct{}, bound, settle time.Duration, subreaper bool) (syscall.WaitStatus, bool, int) {
	// LIVE-4: as the subreaper (the production wrapper, a process of its own with one child) every child is the wrapper's: an orphan of another session, adopted here, is reaped as it ends. A wrapper
	// that is not (a test that runs several wrappers in one process) waits for its child's group only, so it never takes another run's child.
	who := -g.pgid
	if subreaper {
		who = -1
	}
	var status syscall.WaitStatus
	ok := false
	for {
		var ws syscall.WaitStatus
		wpid, err := syscall.Wait4(who, &ws, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return status, false, 0 // the leader was not reaped by this loop: nothing is known
		}
		if wpid == pid {
			status, ok = ws, true
			g.leaderGone()
			close(exited)
			break
		}
	}
	end := time.Now().Add(bound)
	var seen []int
	since := time.Now()
	left := 0
	for !g.empty() && time.Now().Before(end) {
		var ws syscall.WaitStatus
		if wpid, err := syscall.Wait4(who, &ws, syscall.WNOHANG, nil); err == nil && wpid > 0 {
			continue
		}
		if m, readable := g.members(); readable {
			left = len(m)
			if !slices.Equal(m, seen) {
				seen, since = m, time.Now()
			} else if len(m) > 0 && time.Since(since) >= settle {
				break // the same live members for the whole settle time: they stay
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return status, ok, left
}

func waitBounded(wg *sync.WaitGroup, d time.Duration) bool {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func startFailed(o Options, err error) int {
	_, _ = io.WriteString(o.Stderr, strings.ReplaceAll(formatExit(err), "\x1e", ""))
	return 127
}

// probe is ADR-038 U6: bubblewrap must be able to build its namespaces inside the container (the ADR-035 sandbox of the worker profile) and socat must be there. It
// prints SandboxActive only then. The full S4 suite in the container is W7's (live). The probe is not a run: a bubblewrap that hangs past 30 s gets SIGTERM and, 5 s later,
// is ended by os/exec's WaitDelay with a kill (review #1171 F8). The run's child is never killed.
func probe(o Options) int {
	fail := func(why string) int {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: sandbox not active: "+why+"\n")
		return 1
	}
	if o.Bwrap == "" || o.Socat == "" || len(o.ProbeCmd) == 0 {
		return fail("no probe tools")
	}
	for _, p := range []string{o.Bwrap, o.Socat} {
		i, err := os.Stat(p)
		if err != nil || !i.Mode().IsRegular() || i.Mode().Perm()&0o111 == 0 {
			return fail("a tool is missing")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append([]string{"--unshare-all", "--die-with-parent", "--new-session", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--"}, o.ProbeCmd...)
	cmd := exec.CommandContext(ctx, o.Bwrap, args...)
	cmd.Env = o.Env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fail("bubblewrap failed")
		}
		return fail("bubblewrap did not run")
	}
	_, _ = io.WriteString(o.Stdout, SandboxActive+"\n")
	return 0
}
