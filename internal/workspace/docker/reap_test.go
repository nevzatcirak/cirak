package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// ADR-038 A7 (task #1757): the proof that a run ended is the daemon's process list of the container, not the wrapper's word.

func outsideRig(t *testing.T) *execRig {
	return newExecRig(t, func(c *Config) { c.ClaudeReapWitness = nil; c.ReapFromOutside = true })
}

// run starts a run in the given helper mode, feeds it a prompt, and returns its exit and what it printed.
func (r *execRig) runIn(t *testing.T, mode string) (runner.Exit, string) {
	t.Helper()
	r.d.Mu.Lock()
	r.d.ClaudeMode = mode
	r.d.Mu.Unlock()
	c, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatalf("Start: %v", err)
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
		return x, out.String()
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not end")
	}
	return runner.Exit{}, ""
}

func leftoverPid(t *testing.T, out string) int {
	t.Helper()
	var m struct {
		Pid int `json:"pid"`
	}
	for _, l := range strings.Split(out, "\n") {
		_ = json.Unmarshal([]byte(l), &m)
	}
	if m.Pid <= 0 {
		t.Fatalf("no leftover pid in %q", out)
	}
	t.Cleanup(func() { _ = syscall.Kill(m.Pid, syscall.SIGKILL) })
	return m.Pid
}

func TestAnOrdinaryRunIsProvenEndedFromOutside(t *testing.T) {
	r := outsideRig(t)
	x, _ := r.runIn(t, "claude")
	if x.Unknown || x.Code != 0 {
		t.Fatalf("an ordinary run: %+v", x)
	}
	if r.d.Count("GET", "/top") == 0 {
		t.Fatal("the process list of the container was never read")
	}
}

func TestALeftoverInASessionOfItsOwnHoldsTheGuard(t *testing.T) {
	r := outsideRig(t)
	x, out := r.runIn(t, "leftover")
	pid := leftoverPid(t, out)
	if !x.Unknown {
		t.Fatalf("a run that left a process behind (pid %d) was proven ended: %+v", pid, x)
	}
}

// What was in the container before a run is not that run's: a leftover holds the guard of the run that left it, and does not stick every later run.
func TestALeftoverOfAnEarlierRunDoesNotHoldALaterRun(t *testing.T) {
	r := outsideRig(t)
	x, out := r.runIn(t, "leftover")
	leftoverPid(t, out)
	if !x.Unknown {
		t.Fatalf("the run that leaves it: %+v", x)
	}
	if y, _ := r.runIn(t, "claude"); y.Unknown || y.Code != 0 {
		t.Fatalf("a later run in the same container: %+v", y)
	}
}

// Another run of the Bridge that is alive when this one ends is not a leftover: its tree is the Bridge's own exec's.
func TestTheTreeOfAnotherLiveExecOfTheBridgeIsNotALeftover(t *testing.T) {
	r := outsideRig(t)
	r.d.Mu.Lock()
	r.d.ClaudeMode = "claude"
	r.d.Mu.Unlock()
	b, err := r.spawner(t).Start(r.spec()) // B: waits for its stdin
	if err != nil {
		t.Fatal(err)
	}
	r.d.Mu.Lock()
	r.d.ClaudeMode = "sleep"
	r.d.Mu.Unlock()
	a, err := r.spawner(t).Start(r.spec()) // A: starts after B's baseline and runs on
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Signal(runner.SigInt); _ = a.Signal(runner.SigTerm) })
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) { // A's process must be in the list before B ends
		rows, err := r.p.eng.ContainerTop(context.Background(), ContainerName(wsA))
		if err == nil && len(rows) >= 3 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, _ = b.WriteStdin([]byte("p"))
	_ = b.CloseStdin()
	done := make(chan runner.Exit, 1)
	go func() { _, _ = bufio.NewReader(b.Stdout()).WriteTo(discard{}); done <- b.Wait() }()
	select {
	case x := <-done:
		if x.Unknown || x.Code != 0 {
			t.Fatalf("B ended while A runs: %+v", x)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("B did not end")
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func TestARuntimeWithoutAWitnessNeverProvesAnEnd(t *testing.T) {
	r := newExecRig(t, func(c *Config) { c.ClaudeReapWitness = nil })
	if r.p.HasReapWitness() {
		t.Fatal("a provider with no witness says it has one")
	}
	if x, _ := r.runIn(t, "claude"); !x.Unknown {
		t.Fatalf("no witness, and the end was proven: %+v", x)
	}
	r2 := outsideRig(t)
	if !r2.p.HasReapWitness() {
		t.Fatal("ReapFromOutside is not a witness")
	}
}

func TestAContainerThatCannotBeListedProvesNothing(t *testing.T) {
	r := outsideRig(t)
	r.d.Mu.Lock()
	r.d.TopFail = true
	r.d.Mu.Unlock()
	if x, _ := r.runIn(t, "claude"); !x.Unknown {
		t.Fatalf("the daemon refused the list and the end was proven: %+v", x)
	}
}

func TestOnlyTheOneFixedTopQueryLeavesTheBridge(t *testing.T) {
	r := outsideRig(t)
	ctx := context.Background()
	path := "/containers/" + ContainerName(wsA) + "/top"
	for _, q := range []url.Values{nil, {"ps_args": {"aux"}}, {"ps_args": {topPsArgs, "x"}}, {"ps_args": {topPsArgs}, "extra": {"1"}}, {"ps_args": {topPsArgs + " "}}, {"ps_args": {"-eo pid,ppid,comm"}}} {
		before := len(r.d.Requests())
		if err := r.p.eng.call(ctx, "GET", path, q, nil, nil); err == nil {
			t.Errorf("query %v was sent", q)
		}
		if len(r.d.Requests()) != before {
			t.Errorf("query %v reached the daemon", q)
		}
	}
	r.refusedWant = 6
	for _, c := range []struct{ m, p string }{
		{"POST", path}, {"DELETE", path}, {"GET", "/containers/cirak-px-" + string(wsA) + "/top"}, {"GET", "/containers/other/top"}, {"GET", path + "/"}, {"GET", "/containers/" + ContainerName(wsA) + "/top/x"},
	} {
		if allowed(c.m, c.p) {
			t.Errorf("%s %s is allowed", c.m, c.p)
		}
	}
	if !allowed("GET", path) {
		t.Error("the one top call is refused")
	}
}

func TestTheProcessListIsReadByTitlesAndNothingElse(t *testing.T) {
	titles := []string{"PID", "PPID", "STAT", "NLWP", "STARTED"}
	good := topAnswer{Titles: titles, Processes: [][]string{{"1", "0", "Ss", "1", "Mon Dec 24 10:00:00 2026"}, {"7", "1", "Z", "1", "Mon Dec 24 10:00:01 2026"}, {"8", "1", "Zl", "2", "Mon Dec 24 10:00:01 2026"}}}
	rows, err := parseTop(good)
	if err != nil || len(rows) != 3 || rows[1].pid != 7 || rows[1].ppid != 1 || !rows[1].zombie() || rows[0].zombie() || rows[2].zombie() || rows[2].nlwp != 2 {
		t.Fatalf("%v %v", rows, err)
	}
	many := make([][]string, maxTopRows+1)
	for i := range many {
		many[i] = []string{strconv.Itoa(i + 1), "0", "S", "1", "t"}
	}
	if _, err := parseTop(topAnswer{Titles: titles, Processes: many[:maxTopRows]}); err != nil {
		t.Errorf("exactly the bound is refused: %v", err)
	}
	row := func(c ...string) topAnswer { return topAnswer{Titles: titles, Processes: [][]string{c}} }
	bad := map[string]topAnswer{
		"other titles":       {Titles: []string{"PID", "PPID", "STAT", "NLWP", "CMD"}, Processes: good.Processes},
		"state title":        {Titles: []string{"PID", "PPID", "S", "NLWP", "STARTED"}, Processes: good.Processes},
		"threads title":      {Titles: []string{"PID", "PPID", "STAT", "THR", "STARTED"}, Processes: good.Processes},
		"swapped titles":     {Titles: []string{"PPID", "PID", "STAT", "NLWP", "STARTED"}, Processes: good.Processes},
		"the old four":       {Titles: []string{"PID", "PPID", "STAT", "STARTED"}, Processes: [][]string{{"1", "0", "S", "a"}}},
		"the old three":      {Titles: []string{"PID", "PPID", "STARTED"}, Processes: [][]string{{"1", "0", "a"}}},
		"six titles":         {Titles: append(append([]string(nil), titles...), "X"), Processes: good.Processes},
		"short row":          row("1", "0", "S", "1"),
		"long row":           row("1", "0", "S", "1", "a", "b"),
		"pid zero":           row("0", "0", "S", "1", "a"),
		"pid text":           row("x", "0", "S", "1", "a"),
		"empty state":        row("1", "0", " ", "1", "a"),
		"state with a space": row("1", "0", "S l", "1", "a"),
		"threads zero":       row("1", "0", "Z", "0", "a"),
		"threads negative":   row("1", "0", "Z", "-1", "a"),
		"threads text":       row("1", "0", "Z", "many", "a"),
		"threads empty":      row("1", "0", "Z", "", "a"),
		"threads absurd":     row("1", "0", "Z", "99999999", "a"),
		"empty start":        row("1", "0", "S", "1", " "),
		"repeated pid":       {Titles: titles, Processes: [][]string{{"1", "0", "S", "1", "a"}, {"1", "0", "S", "1", "b"}}},
		"too many":           {Titles: titles, Processes: many},
	}
	for n, a := range bad {
		if _, err := parseTop(a); err == nil {
			t.Errorf("%s was understood", n)
		}
	}
}

// A container that is not running has no process: the proof needs no list.
func TestAStoppedContainerHasNothingLeft(t *testing.T) {
	r := outsideRig(t)
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	ok, err := r.p.reapedFromOutside(context.Background(), wsA, reapBaseline{})
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
}

func TestWithoutABaselineNothingIsProven(t *testing.T) {
	r := outsideRig(t)
	if ok, err := r.p.reapedFromOutside(context.Background(), workspace.ID(wsA), nil); ok || err == nil {
		t.Fatalf("%v %v", ok, err)
	}
}

// A race with a run that starts at that moment (its exec is known to the daemon and its process is not in the list yet) is not proven for that look, and asked again.
func TestARaceWithARunThatIsStartingIsAskedAgainABoundedNumberOfTimes(t *testing.T) {
	old := reapGap
	reapGap = 10 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	for _, tc := range []struct {
		drops  int
		proven bool
	}{{1, true}, {reapAttempts - 1, true}, {reapAttempts, false}, {1000, false}} {
		r := outsideRig(t)
		r.d.Mu.Lock()
		r.d.ClaudeMode = "claude"
		r.d.Mu.Unlock()
		b, err := r.spawner(t).Start(r.spec())
		if err != nil {
			t.Fatal(err)
		}
		r.d.Mu.Lock()
		r.d.ClaudeMode = "sleep"
		r.d.Mu.Unlock()
		a, err := r.spawner(t).Start(r.spec())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Signal(runner.SigInt); _ = a.Signal(runner.SigTerm) })
		r.d.Mu.Lock()
		r.d.TopDropRunning = tc.drops
		r.d.Mu.Unlock()
		_, _ = b.WriteStdin([]byte("p"))
		_ = b.CloseStdin()
		done := make(chan runner.Exit, 1)
		go func() { _, _ = bufio.NewReader(b.Stdout()).WriteTo(discard{}); done <- b.Wait() }()
		select {
		case x := <-done:
			if x.Unknown == tc.proven {
				t.Errorf("%d lists without the running exec: %+v, proven want %v", tc.drops, x, tc.proven)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("B did not end")
		}
	}
}

func TestTheSamePidsAreTheSameSet(t *testing.T) {
	for _, tc := range []struct {
		a, b []int
		want bool
	}{{nil, nil, true}, {[]int{1, 2}, []int{2, 1}, true}, {[]int{1}, nil, false}, {[]int{1, 2}, []int{1, 3}, false}, {[]int{1, 1}, []int{1, 2}, false}} {
		if samePids(tc.a, tc.b) != tc.want {
			t.Errorf("%v %v", tc.a, tc.b)
		}
	}
}

// startBlockedExec starts a run whose exec has no process of its own (a script that blocks): the daemon lists only its row. It returns the exec and the way to end it.
func (r *execRig) startBlockedExec(t *testing.T) (runner.Child, func()) {
	t.Helper()
	gate := make(chan struct{})
	r.d.Mu.Lock()
	r.d.ExecScript = func(_, _, _ io.Writer) int { <-gate; return 0 }
	r.d.Mu.Unlock()
	c, err := r.spawner(t).Start(r.spec())
	r.d.Mu.Lock()
	r.d.ExecScript = nil
	r.d.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var once bool
	end := func() {
		if !once {
			once = true
			close(gate)
		}
	}
	t.Cleanup(end)
	return c, end
}

func (r *execRig) waitB(t *testing.T, b runner.Child) runner.Exit {
	t.Helper()
	_, _ = b.WriteStdin([]byte("p"))
	_ = b.CloseStdin()
	done := make(chan runner.Exit, 1)
	go func() { _, _ = bufio.NewReader(b.Stdout()).WriteTo(discard{}); done <- b.Wait() }()
	select {
	case x := <-done:
		return x
	case <-time.After(30 * time.Second):
		t.Fatal("B did not end")
	}
	return runner.Exit{}
}

func (r *execRig) startB(t *testing.T) runner.Child {
	t.Helper()
	r.d.Mu.Lock()
	r.d.ClaudeMode = "claude"
	r.d.Mu.Unlock()
	b, err := r.spawner(t).Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An own exec that runs and that the list does not show is a look that is not proven, even when it has no process at all to be a leftover.
func TestARunningOwnExecThatTheListDoesNotShowIsNotProven(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	r := outsideRig(t)
	b := r.startB(t)
	_, _ = r.startBlockedExec(t)
	r.d.Mu.Lock()
	r.d.TopDropRunning = 1000
	r.d.Mu.Unlock()
	if x := r.waitB(t, b); !x.Unknown {
		t.Fatalf("the other exec was not in the list and the end was proven: %+v", x)
	}
}

func TestARunningOwnExecWithNoProcessOfItsOwnIsNotALeftover(t *testing.T) {
	r := outsideRig(t)
	b := r.startB(t)
	_, _ = r.startBlockedExec(t)
	if x := r.waitB(t, b); x.Unknown || x.Code != 0 {
		t.Fatalf("%+v", x)
	}
}

// An own exec that ended during the look makes the look unstable: it is asked again, and the second look is the answer.
func TestALookWhoseOwnExecsChangedIsAskedAgain(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	r := outsideRig(t)
	b := r.startB(t)
	_, end := r.startBlockedExec(t)
	var once bool
	armed := false
	r.d.Mu.Lock()
	r.d.AfterTop = func() {
		r.d.Mu.Lock()
		fire := armed && !once
		if fire {
			once = true
		}
		r.d.Mu.Unlock()
		if fire {
			end()
			time.Sleep(200 * time.Millisecond) // the blocked exec's end is recorded by the fake
		}
	}
	r.d.Mu.Unlock()
	n0 := r.d.Count("GET", "/top")
	r.d.Mu.Lock()
	armed = true
	r.d.Mu.Unlock()
	x := r.waitB(t, b)
	if x.Unknown {
		t.Fatalf("%+v", x)
	}
	if n := r.d.Count("GET", "/top") - n0; n < 2 {
		t.Fatalf("%d lists read: a look whose own execs changed was taken as it was", n)
	}
}

// The container's first process is the container's own, with or without a baseline.
func TestTheContainersFirstProcessIsAlwaysItsOwn(t *testing.T) {
	r := outsideRig(t)
	ok, err := r.p.reapedFromOutside(context.Background(), wsA, reapBaseline{})
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
}

// An exec of the Bridge that has ended is not a live one: its pid is not looked for in the list.
func TestAnEndedOwnExecIsNotExpectedInTheList(t *testing.T) {
	r := outsideRig(t)
	if x, _ := r.runIn(t, "claude"); x.Unknown {
		t.Fatalf("%+v", x)
	}
	r.d.Mu.Lock()
	var ended string
	for id, e := range r.d.Execs {
		if e != nil && !e.Running && e.Started {
			ended = id
		}
	}
	r.d.Mu.Unlock()
	if ended == "" {
		t.Fatal("no ended exec")
	}
	r.p.ownAdd(ended)
	ok, err := r.p.reapedFromOutside(context.Background(), wsA, reapBaseline{})
	if err != nil || !ok {
		t.Fatalf("an ended exec held the proof: %v %v", ok, err)
	}
}

// ---- review #1768 / #1769 (task #1779) -------------------------------------------------------------------------------------------------------------------------

func (r *execRig) setExtra(rows ...dockerfake.TopRow) {
	r.d.Mu.Lock()
	r.d.TopExtra = rows
	r.d.Mu.Unlock()
}

// A background command that ended and that nobody reaps is a zombie: it runs no code and must not make the run "not proven" for good (P2-2 of #1768).
func TestAZombieOfTheRunDoesNotMakeItUnprovable(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	for _, tc := range []struct {
		stat   string
		proven bool
	}{{"Z", true}, {"Z+", true}, {"S", false}, {"R", false}, {"D", false}, {"X", false}, {"zS", false}, {"SZ", false}} {
		r := outsideRig(t)
		b := r.startB(t)
		r.setExtra(dockerfake.TopRow{Pid: 777001, PPid: dockerfake.InitPid, Stat: tc.stat, Start: "tz"}) // made after the run started: it is the run's own
		if x := r.waitB(t, b); x.Unknown == tc.proven {
			t.Errorf("state %q: %+v, proven want %v", tc.stat, x, tc.proven)
		}
	}
}

// A process that was there before the run is not its: same pid and same start. The same pid with another start is a new process, a leftover (review #1769 P3-2).
func TestTheBaselineNamesAProcessByPidAndStart(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	for _, tc := range []struct {
		later  string
		proven bool
	}{{"A", true}, {"B", false}} {
		r := outsideRig(t)
		r.setExtra(dockerfake.TopRow{Pid: 777002, PPid: dockerfake.InitPid, Stat: "S", Start: "A"})
		b := r.startB(t)
		r.setExtra(dockerfake.TopRow{Pid: 777002, PPid: dockerfake.InitPid, Stat: "S", Start: tc.later})
		if x := r.waitB(t, b); x.Unknown == tc.proven {
			t.Errorf("start %q after a baseline of A: %+v, proven want %v", tc.later, x, tc.proven)
		}
	}
}

// startServiceExec makes an exec the way every kind but a Claude run is made (ownAdd, never ownAddRun) and keeps it running with no process of its own beyond its row.
func (r *execRig) startServiceExec(t *testing.T, own bool) int {
	t.Helper()
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	r.d.Mu.Lock()
	r.d.ExecScript = func(_, _, _ io.Writer) int { <-gate; return 0 }
	r.d.Mu.Unlock()
	ctx := context.Background()
	eid, err := r.p.eng.CreateExec(ctx, ContainerName(wsA), ExecBody{AttachStdout: true, AttachStderr: true, Env: []string{}, WorkingDir: "/", Cmd: []string{"/bin/true"}})
	if err != nil {
		t.Fatal(err)
	}
	if own {
		r.p.ownAdd(eid)
		t.Cleanup(func() { r.p.ownDrop(eid) })
	}
	conn, _, err := r.p.eng.StartExec(ctx, eid)
	r.d.Mu.Lock()
	r.d.ExecScript = nil
	r.d.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	i, err := r.p.eng.InspectExec(ctx, eid)
	if err != nil || i.Pid <= 0 || !i.Running {
		t.Fatalf("%+v %v", i, err)
	}
	return i.Pid
}

// Only a Claude run's tree is accepted as another run's: what a relay, the agent, a probe, code-server or OpenCode started later is a leftover, and an exec the Bridge did not start has
// no tree at all (P2-1 of #1768; A's mutant "foreign execs counted as own" survived before).
func TestOnlyTheTreeOfAClaudeRunIsAcceptedAsAnotherRuns(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	// the control: a Claude run's child is accepted
	r := outsideRig(t)
	b := r.startB(t)
	a, _ := r.startBlockedExec(t)
	r.setExtra(dockerfake.TopRow{Pid: 777003, PPid: a.Pid(), Stat: "S", Start: "t"})
	if x := r.waitB(t, b); x.Unknown || x.Code != 0 {
		t.Fatalf("a child of another run: %+v", x)
	}
	for name, own := range map[string]bool{"a service exec of the Bridge": true, "an exec the Bridge did not start": false} {
		r := outsideRig(t)
		b := r.startB(t)
		pid := r.startServiceExec(t, own)
		r.setExtra(dockerfake.TopRow{Pid: 777004, PPid: pid, Stat: "S", Start: "t"})
		if x := r.waitB(t, b); !x.Unknown {
			t.Errorf("%s: a process born under it was accepted: %+v", name, x)
		}
	}
	// and its root alone is fine
	r2 := outsideRig(t)
	b2 := r2.startB(t)
	_ = r2.startServiceExec(t, true)
	if x := r2.waitB(t, b2); x.Unknown || x.Code != 0 {
		t.Fatalf("the root of a service exec: %+v", x)
	}
}

// Nothing but the Claude spawner makes a run: a new kind of exec is a service exec until someone changes this on purpose (and this test).
func TestOnlyTheClaudeSpawnerMakesARunExec(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "ownAddRun(") && !strings.HasPrefix(strings.TrimSpace(l), "//") {
				n++
				if f != "claude.go" && f != "attached.go" {
					t.Errorf("%s makes a run exec: %s", f, strings.TrimSpace(l))
				}
			}
		}
	}
	if n != 2 { // the definition in attached.go and the one call in claude.go
		t.Errorf("ownAddRun appears %d times, want 2", n)
	}
	p := &Provider{}
	p.ownAdd("x")
	if p.ownLive()["x"] != execService {
		t.Error("an exec made with ownAdd is not a service exec")
	}
	p.ownAddRun("y")
	if p.ownLive()["y"] != execRun {
		t.Error("ownAddRun does not make a run")
	}
	p.ownDrop("y")
	if _, ok := p.ownLive()["y"]; ok || p.ownRun["y"] != execService {
		t.Error("a dropped run is still known")
	}
}

// The inspects of one look are bounded, and an exec that ended is forgotten (P2-3 of #1768).
func TestTheOwnExecsOfALookAreBoundedAndAnEndedOneIsForgotten(t *testing.T) {
	r := outsideRig(t)
	ctx := context.Background()
	var ids []string
	for i := 0; i <= maxOwnInspects; i++ { // one more than the bound
		eid, err := r.p.eng.CreateExec(ctx, ContainerName(wsA), ExecBody{Cmd: []string{"/bin/true"}})
		if err != nil {
			t.Fatal(err)
		}
		r.p.ownAdd(eid)
		ids = append(ids, eid)
	}
	b := r.startB(t)
	if x := r.waitB(t, b); !x.Unknown {
		t.Fatalf("more own execs than the bound and the end was proven: %+v", x)
	}
	n0 := r.d.Count("GET", "/exec/")
	for _, id := range ids {
		r.p.ownDrop(id) // they ended
	}
	if x, _ := r.runIn(t, "claude"); x.Unknown || x.Code != 0 {
		t.Fatalf("after they ended: %+v", x)
	}
	// the ended ones are not inspected again: nothing near the bound was asked in that run
	if n := r.d.Count("GET", "/exec/") - n0; n > 2*maxOwnInspects {
		t.Fatalf("%d exec inspects after the execs ended", n)
	}
}

// A container in a state that is not "has no process" (dead, removing, unknown) is not proven; only created and exited are (review #1769 P3-1).
func TestOnlyAStoppedContainerIsProvenEmptyWithoutAList(t *testing.T) {
	for state, want := range map[string]bool{"exited": true, "created": true, "dead": false, "removing": false, "weird": false} {
		r := outsideRig(t)
		r.d.Mu.Lock()
		r.d.Containers[ContainerName(wsA)].State = state
		r.d.Mu.Unlock()
		ok, err := r.p.reapedFromOutside(context.Background(), wsA, reapBaseline{})
		if ok != want || (err == nil) != want {
			t.Errorf("state %q: proven %v err %v, want proven %v", state, ok, err, want)
		}
	}
}

// A list without the container's own first process is not understood (A's surviving mutant).
func TestAListWithoutTheContainersFirstProcessIsAnError(t *testing.T) {
	r := outsideRig(t)
	r.d.Mu.Lock()
	r.d.TopNoInit = true
	r.d.Mu.Unlock()
	ok, err := r.p.reapedFromOutside(context.Background(), wsA, reapBaseline{})
	if ok || err == nil {
		t.Fatalf("%v %v", ok, err)
	}
}

// FIX-REAP-2 (#1794, P1 of #1789): a zombie row is a process that ended ONLY when it is a lone one. A thread-group leader that exited while another thread still runs shows as `Zl` with
// more than one thread; that process runs code and is a leftover. A stopped process (T) is a leftover too (it can be continued).
func TestAZombieWithThreadsStillRunningIsALeftoverAndAStoppedProcessToo(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	for _, tc := range []struct {
		name   string
		stat   string
		nlwp   int
		proven bool
	}{
		{"a lone zombie", "Z", 1, true},
		{"a lone zombie with flags", "Zl", 1, true},
		{"a zombie whose second thread runs", "Zl", 2, false},
		{"a zombie with many threads", "Z", 3, false},
		{"a stopped process", "T", 1, false},
		{"a stopped process, traced", "t", 1, false},
		{"a stopped process with flags", "Tl", 1, false},
	} {
		r := outsideRig(t)
		b := r.startB(t)
		r.setExtra(dockerfake.TopRow{Pid: 777011, PPid: dockerfake.InitPid, NLwp: tc.nlwp, Stat: tc.stat, Start: "tz"})
		if x := r.waitB(t, b); x.Unknown == tc.proven {
			t.Errorf("%s: %+v, proven want %v", tc.name, x, tc.proven)
		}
	}
}

// WP2 (ADR-022 A1 section 5): NeverStarted is true only while the daemon says `created`; every other state, an unknown record and an invalid ID are "not known" (false and an error, or false).
func TestNeverStartedIsTrueOnlyForACreatedContainer(t *testing.T) {
	for state, want := range map[string]bool{"created": true, "running": false, "exited": false, "paused": false, "restarting": false, "dead": false, "removing": false, "weird": false} {
		r := outsideRig(t)
		r.d.Mu.Lock()
		r.d.Containers[ContainerName(wsA)].State = state
		r.d.Mu.Unlock()
		got, err := r.p.NeverStarted(context.Background(), wsA)
		if err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", state, got, err, want)
		}
	}
	r := outsideRig(t)
	if got, err := r.p.NeverStarted(context.Background(), "ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); got || err == nil {
		t.Errorf("an unknown record: %v %v", got, err)
	}
	if got, err := r.p.NeverStarted(context.Background(), "bad"); got || err == nil {
		t.Errorf("an invalid ID: %v %v", got, err)
	}
	r.d.Mu.Lock()
	delete(r.d.Containers, ContainerName(wsA))
	r.d.Mu.Unlock()
	if got, err := r.p.NeverStarted(context.Background(), wsA); got || err == nil {
		t.Errorf("a record without a container: %v %v", got, err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := r.p.NeverStarted(cctx, wsA); got || err == nil {
		t.Errorf("a cancelled context: %v %v", got, err)
	}
}

// IDLE-MAIN: the container's first process is now the wrapper's `idle`, a PID 1 that reaps what is reparented to it. A zombie of the run is therefore gone at once (the row is absent, not
// `Z`), and a leftover that still runs is still a leftover: the witness's answer is the same either way.
func TestAFirstProcessThatReapsLeavesTheWitnessesAnswersAsTheyAre(t *testing.T) {
	old := reapGap
	reapGap = 5 * time.Millisecond
	t.Cleanup(func() { reapGap = old })
	r := outsideRig(t) // the run's descendants ended and were reaped: no row of them is left
	b := r.startB(t)
	if x := r.waitB(t, b); x.Unknown {
		t.Errorf("a run whose descendants were all reaped is not proven: %+v", x)
	}
	r2 := outsideRig(t) // a descendant that still runs, reparented to the first process, is a leftover whoever reaps
	b2 := r2.startB(t)
	r2.setExtra(dockerfake.TopRow{Pid: 777002, PPid: dockerfake.InitPid, Stat: "S", Start: "tz"})
	if x := r2.waitB(t, b2); !x.Unknown {
		t.Errorf("a leftover that runs was proven away: %+v", x)
	}
}
