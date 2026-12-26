package docker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// D122 (task #1902): a process a WORK run leaves behind (a dev server, `nohup`, `setsid`) does not hold the run's session. The run ends as proven when the wrapper reaped the CLI itself and
// ended normally with its marker, and the workspace agent then answers a fresh "none" for Claude holders of the run's directory; the exit says how many processes stayed. Every other
// case (no marker, a wrapper that did not end normally, an agent that cannot answer or finds a holder, a read-only run) keeps ADR-038 A7: not proven, guard held.

// workOutsideRig is a work workspace whose runs are proven from outside the container (the production way: no witness of the test's own).
func workOutsideRig(t *testing.T) *execRig {
	t.Helper()
	return newExecRig(t, func(c *Config) {
		c.Templates = workTemplates(t, "work")
		c.Egress = &EgressConfig{ProxyImage: proxyImage}
		c.ClaudeReapWitness = nil
		c.ReapFromOutside = true
	})
}

// workRun starts a work run in the given helper mode, calls between (once the run exists, before its prompt) and returns its exit and what it printed.
func workRun(t *testing.T, r *execRig, mode string, between func()) (runner.Exit, string) {
	t.Helper()
	r.d.Mu.Lock()
	r.d.ClaudeMode = mode
	r.d.Mu.Unlock()
	s := r.spec()
	s.Argv = workArgv(t)
	c, err := r.spawner(t).Start(s)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if between != nil {
		between()
	}
	_, _ = c.WriteStdin([]byte("p"))
	_ = c.CloseStdin()
	var out strings.Builder
	done := make(chan runner.Exit, 1)
	go func() {
		sc := bufio.NewScanner(c.Stdout())
		for sc.Scan() {
			out.WriteString(sc.Text() + "\n")
		}
		done <- c.Wait()
	}()
	select {
	case x := <-done:
		if x.Unknown {
			if empty, _ := c.GroupEmpty(); empty {
				t.Fatal("an unknown exit is a proven reap")
			}
		} else if empty, _ := c.GroupEmpty(); !empty {
			t.Fatalf("a known exit %+v is not a proven reap", x)
		}
		return x, out.String()
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not end")
	}
	return runner.Exit{}, ""
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestAWorkRunThatLeftADevServerIsProvenEndedAndSaysHowManyStayed(t *testing.T) {
	for _, mode := range []string{"leftover", "leftover-group"} { // a session of its own (outside the group), and the run's own group (`cmd &`)
		r := workOutsideRig(t)
		x, out := workRun(t, r, mode, nil)
		pid := leftoverPid(t, out)
		if x.Unknown || x.Code != 0 || x.Left != 1 {
			t.Fatalf("%s: a work run that left a process (pid %d): %+v", mode, pid, x)
		}
		if !alive(pid) {
			t.Fatalf("%s: what stayed was ended", mode)
		}
	}
}

func TestAWorkRunThatLeftNothingSaysNothingStayed(t *testing.T) {
	r := workOutsideRig(t)
	x, _ := workRun(t, r, "claude", nil)
	if x.Unknown || x.Left != 0 || x.Code != 0 {
		t.Fatalf("%+v", x)
	}
}

// A read-only run in the same workspace, and the runs of every other kind, keep A7: a leftover holds the guard.
func TestAReadOnlyRunInAWorkWorkspaceStillHoldsItsGuardForALeftover(t *testing.T) {
	r := workOutsideRig(t)
	for _, mode := range []string{"leftover", "leftover-group"} {
		r.d.Mu.Lock()
		r.d.ClaudeMode = mode
		r.d.Mu.Unlock()
		c, err := r.spawner(t).Start(r.spec()) // the read-only argv
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.WriteStdin([]byte("p"))
		_ = c.CloseStdin()
		out, _ := io.ReadAll(c.Stdout())
		pid := leftoverPid(t, string(out))
		if x := c.Wait(); !x.Unknown || x.Left != 0 {
			t.Fatalf("%s: a read-only run that left pid %d was proven ended: %+v", mode, pid, x)
		}
	}
}

// The agent decides: a holder found, an answer that is not fresh or not well formed, an agent that says unknown or says nothing, all leave the run unproven (the guard stays held).
func TestAWorkRunIsNotProvenWhenTheAgentDoesNotAnswerNoneAtItsEnd(t *testing.T) {
	for _, mode := range []string{"unknown", "silent", "malformed", "stale", "replay", "exit1"} {
		r := workOutsideRig(t)
		x, out := workRun(t, r, "leftover-group", func() {
			r.d.Mu.Lock()
			r.d.AgentMode = mode // the start check has passed; the question at the run's end is the one that is asked now
			r.d.Mu.Unlock()
		})
		leftoverPid(t, out)
		if !x.Unknown {
			t.Errorf("agent mode %q: %+v", mode, x)
		}
	}
	// a Claude process that holds the run's directory at the end: found
	r := workOutsideRig(t)
	x, out := workRun(t, r, "leftover-group", func() {
		r.d.Mu.Lock()
		r.d.AgentFS = agentProc{4242: {AppsMount + "/bin/claude", "/work/sub"}}
		r.d.Mu.Unlock()
	})
	leftoverPid(t, out)
	if !x.Unknown {
		t.Errorf("a Claude holder of the run's directory: %+v", x)
	}
}

// copiedClaude is a fake /proc of the workspace with one process whose binary is NOT an installed Claude (a copy) but whose command line resumes a session in the run's directory.
type copiedClaude struct {
	dockerfake.AgentProc
	args []string
}

func (c copiedClaude) Cmdline(int) ([]string, error) { return c.args, nil }

// D126 (HARDEN-1909): the agent finds a copied or renamed Claude that resumes a session in the run's directory, whatever its binary; one that does not name a session is not seen.
func TestAWorkRunIsNotProvenWhileACopiedClaudeResumesASessionInItsDirectory(t *testing.T) {
	for name, c := range map[string]struct {
		args   []string
		wantUn bool
	}{
		"copied binary resumes a session": {[]string{"/tmp/c", "-p", "--resume", "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"}, true},
		"copied binary names no session":  {[]string{"/tmp/c", "-p", "hello"}, false},
	} {
		r := workOutsideRig(t)
		x, out := workRun(t, r, "leftover-group", func() {
			r.d.Mu.Lock()
			r.d.AgentFS = copiedClaude{AgentProc: dockerfake.AgentProc{4343: {"/tmp/c", "/work/sub"}}, args: c.args}
			r.d.Mu.Unlock()
		})
		leftoverPid(t, out)
		if x.Unknown != c.wantUn {
			t.Errorf("%s: %+v, want unknown=%v", name, x, c.wantUn)
		}
	}
}

// Without the marker, or when the wrapper did not end normally, nothing is proven even for a work run.
func TestAWorkRunWithNoNormalEndOfTheWrapperIsNotProven(t *testing.T) {
	script := func(marker string, code int) func(io.Writer, io.Writer, io.Writer) int {
		return func(so, se, _ io.Writer) int {
			_, _ = so.Write([]byte(`{"type":"result","subtype":"success"}` + "\n"))
			_, _ = se.Write([]byte(marker))
			return code
		}
	}
	for name, sc := range map[string]func(io.Writer, io.Writer, io.Writer) int{
		"no marker":            script("", 0),
		"the wrapper exit 3":   script(wsrun.Marker(wsrun.Result{Left: 1}), 3),
		"a marker with a mess": script("\x1ecirak-ws-run reaped exit=0 signal=0 group=busy left=0\n", 0),
	} {
		r := workOutsideRig(t)
		r.d.Mu.Lock()
		r.d.ExecScript = sc
		r.d.Mu.Unlock()
		x, _ := workRun(t, r, "claude", nil)
		if !x.Unknown {
			t.Errorf("%s: %+v", name, x)
		}
	}
}

// A list that cannot be read: the marker that says nothing stayed proves nothing (as before); the marker that says its group stays still has the agent's "none" and the wrapper's own count.
func TestAWorkRunWhoseProcessListCannotBeReadIsProvenOnlyByTheMarkersCount(t *testing.T) {
	fail := func(r *execRig) func() {
		return func() { r.d.Mu.Lock(); r.d.TopFail = true; r.d.Mu.Unlock() }
	}
	r := workOutsideRig(t)
	x, out := workRun(t, r, "leftover", fail(r)) // outside the group: the marker says empty, the list is the only thing that could say
	leftoverPid(t, out)
	if !x.Unknown {
		t.Errorf("a marker that says nothing stayed, a list that cannot be read: %+v", x)
	}
	r = workOutsideRig(t)
	x, out = workRun(t, r, "leftover-group", fail(r)) // the group stays: the marker counts it
	leftoverPid(t, out)
	if x.Unknown || x.Left != 1 {
		t.Errorf("the group stays, the list cannot be read: %+v", x)
	}
}

// What an earlier run left is in the next run's baseline: it is not its own, it does not hold it, and the next run's interrupt never signals it.
func TestALaterRunTakesTheLeftoverInAndItsInterruptNeverSignalsIt(t *testing.T) {
	r := workOutsideRig(t)
	x, out := workRun(t, r, "leftover-group", nil)
	pid := leftoverPid(t, out)
	if x.Unknown || x.Left != 1 {
		t.Fatalf("the run that leaves it: %+v", x)
	}
	r.d.Mu.Lock()
	r.d.ClaudeMode = "sleep"
	r.d.Mu.Unlock()
	s := r.spec()
	s.Argv = workArgv(t)
	c, err := r.spawner(t).Start(s)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseStdin()
	time.Sleep(300 * time.Millisecond) // the child is running
	if err := c.Signal(runner.SigInt); err != nil {
		t.Fatal(err)
	}
	if err := c.Signal(runner.SigTerm); err != nil {
		t.Fatal(err)
	}
	y := waitExit(t, c, 20*time.Second)
	if y.Unknown || y.Left != 0 {
		t.Fatalf("the later run, interrupted: %+v", y)
	}
	if !alive(pid) {
		t.Fatal("the later run's interrupt reached the leftover of the earlier one")
	}
	if z, _ := workRun(t, r, "claude", nil); z.Unknown || z.Left != 0 {
		t.Fatalf("a third run: %+v", z)
	}
}

// The count is of this run's leftovers only: another live Claude run's tree is not counted, and a stopped container has none.
func TestTheLeftoverCountIsTheListsAndNothingMore(t *testing.T) {
	r := workOutsideRig(t)
	ctx := context.Background()
	base, err := r.p.reapSnapshot(ctx, wsA)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := r.p.leftoverCount(ctx, wsA, base); err != nil || n != 0 {
		t.Fatalf("an empty container: %d %v", n, err)
	}
	r.setExtra(dockerfake.TopRow{Pid: 777001, PPid: dockerfake.InitPid, Stat: "Ss", Start: "t1"}, dockerfake.TopRow{Pid: 777002, PPid: dockerfake.InitPid, Stat: "Sl", Start: "t2"},
		dockerfake.TopRow{Pid: 777003, PPid: dockerfake.InitPid, Stat: "Z", Start: "t3"}) // a lone zombie is not one
	if n, err := r.p.leftoverCount(ctx, wsA, base); err != nil || n != 2 {
		t.Fatalf("two processes and a zombie: %d %v", n, err)
	}
	if _, err := r.p.leftoverCount(ctx, wsA, nil); err == nil {
		t.Fatal("a count with no baseline")
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if n, err := r.p.leftoverCount(ctx, wsA, base); err != nil || n != 0 {
		t.Fatalf("a stopped container: %d %v", n, err)
	}
	_ = workspace.StatusStopped
}

// D122: whatever the list or the wrapper says, the count a result carries never exceeds wsrun.MaxLeft (a number the console and a status can show), and a count is never less than one
// when something stayed.
func TestTheLeftCountIsBoundedAndNeverBelowOne(t *testing.T) {
	ok := func(context.Context) error { return nil }
	for name, c := range map[string]struct {
		res  wsrun.Result
		n    int
		cerr error
		want int
	}{
		"a huge list is capped":                      {wsrun.Result{Code: 0}, 100000, nil, wsrun.MaxLeft},
		"the list wins over the wrapper's own count": {wsrun.Result{Left: 2}, 7, nil, 7},
		"no list: the wrapper's own count":           {wsrun.Result{Left: 3}, 0, errors.New("no list"), 3},
		"no list, no count: at least one stayed":     {wsrun.Result{}, 0, errors.New("no list"), 1},
	} {
		ch := &execChild{work: true, holders: ok, count: func(context.Context) (int, error) { return c.n, c.cerr }}
		got, proven := ch.proveWork(context.Background(), c.res)
		if !proven || got != c.want {
			t.Errorf("%s: %d proven %v, want %d", name, got, proven, c.want)
		}
	}
}

// R1907-D P3-2 (mutant J9): a look in which an own exec ended while the list was read is not the answer: the count asks again, as reapedFromOutside does. The number may be the same, so
// the proof is that the list was read twice.
func TestTheLeftoverCountAsksAgainWhenAnOwnExecEndedDuringTheLook(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	r := workOutsideRig(t)
	ctx := context.Background()
	base, err := r.p.reapSnapshot(ctx, wsA)
	if err != nil {
		t.Fatal(err)
	}
	_, end := r.startBlockedExec(t)
	r.setExtra(dockerfake.TopRow{Pid: 777001, PPid: dockerfake.InitPid, Stat: "Ss", Start: "t1"}, dockerfake.TopRow{Pid: 777002, PPid: dockerfake.InitPid, Stat: "Sl", Start: "t2"})
	var once bool
	r.d.Mu.Lock()
	r.d.AfterTop = func() {
		r.d.Mu.Lock()
		fire := !once
		once = true
		r.d.Mu.Unlock()
		if fire {
			end()
			time.Sleep(200 * time.Millisecond) // the blocked exec's end is recorded by the fake
		}
	}
	r.d.Mu.Unlock()
	n0 := r.d.Count("GET", "/top")
	n, err := r.p.leftoverCount(ctx, wsA, base)
	if err != nil || n != 2 {
		t.Fatalf("the count: %d %v", n, err)
	}
	if reads := r.d.Count("GET", "/top") - n0; reads < 2 {
		t.Fatalf("%d list read: a look whose own execs changed was taken as it was", reads)
	}
}

// R1907-C P3-3 (mutant M8): a work run with no way to ask the agent is not proven when something stayed.
func TestAWorkRunWithNoWayToAskTheAgentIsNotProven(t *testing.T) {
	ch := &execChild{work: true, count: func(context.Context) (int, error) { return 2, nil }}
	if n, proven := ch.proveWork(context.Background(), wsrun.Result{Code: 0}); proven {
		t.Fatalf("proven with %d and no agent", n)
	}
	ch = &execChild{work: true, holders: func(context.Context) error { return errors.New("held") }, count: func(context.Context) (int, error) { return 2, nil }}
	if _, proven := ch.proveWork(context.Background(), wsrun.Result{Code: 0}); proven {
		t.Fatal("proven with a holder")
	}
}
