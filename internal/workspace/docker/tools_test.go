package docker

import (
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (a) and (b)): the Bridge's exec of `cirak-ws-run prepare-tools /work` in the workspace's own container, and how its one line is read.

func toolsScript(r *execRig, f func(so, se io.Writer) int) {
	r.d.Mu.Lock()
	r.d.ExecScript = func(so, se, _ io.Writer) int { return f(so, se) }
	r.d.Mu.Unlock()
}

func TestPrepareToolsRunsTheWrappersCommandInTheWorkspaceAndReadsItsOneLine(t *testing.T) {
	r := newExecRig(t, nil)
	toolsScript(r, func(so, se io.Writer) int {
		_, _ = se.Write([]byte("DAEMONSECRET stderr is never read\n"))
		_, _ = so.Write([]byte(`{"present":[{"tool":"go","want":"1.25","dir":"/x"}],"installed":[{"tool":"node","want":"22","dir":"/y"}],"problems":[{"tool":"java","want":"21","reason":"no_network","say":"IGNORED sentence"}],"notes":[]}` + "\n"))
		return 0
	})
	rep, err := r.p.PrepareTools(context.Background(), wsA, "/work")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != "" || rep.Installed != 1 || rep.Present != 1 || len(rep.Problems) != 1 || rep.Problems[0] != (ToolProblem{"java", "21", "no_network"}) {
		t.Fatalf("%+v", rep)
	}
	var got []map[string]any
	for _, b := range r.execBodies() {
		if c := strs(b["Cmd"]); len(c) == 3 && c[1] == "prepare-tools" {
			got = append(got, b)
		}
	}
	if len(got) != 1 {
		t.Fatalf("%d prepare-tools execs", len(got))
	}
	c := strs(got[0]["Cmd"])
	if c[0] != WrapperPath || c[2] != "/work" || got[0]["WorkingDir"] != "/work" || len(strs(got[0]["Env"])) != 0 || got[0]["AttachStdin"] == true {
		t.Errorf("exec body %+v", got[0])
	}
	if s := ToolsSentence(rep.Problems[0]); strings.Contains(s, "IGNORED") || !strings.HasPrefix(s, "Java 21 was not installed: the vendor could not be reached") {
		t.Errorf("sentence %q", s)
	}
}

func TestPrepareToolsReadsOnlyClosedWordsAndNeverFailsTheOpen(t *testing.T) {
	good := `{"present":[],"installed":[],"problems":[],"notes":[]}`
	for name, c := range map[string]struct {
		out     string
		code    int
		skipped string
		nprob   int
	}{
		"an older wrapper (refused command)": {"", 125, "no_command", 0},
		"exit 1":                             {good + "\n", 1, "failed", 0},
		"not json":                           {"hello\n", 0, "failed", 0},
		"two lines":                          {good + "\n" + good + "\n", 0, "failed", 0},
		"nothing":                            {"", 0, "failed", 0},
		"too much output (a valid line)":     {`{"present":[],"installed":[],"problems":[],"notes":["` + strings.Repeat("a", 70<<10) + `"]}` + "\n", 0, "failed", 0},
		"a good empty line":                  {good + "\n", 0, "", 0},
		"hostile words are dropped": {`{"present":[],"installed":[],"problems":[` +
			`{"tool":"rm","want":"1","reason":"failed"},{"tool":"node","want":"22; rm -rf /","reason":"failed"},{"tool":"node","want":"22","reason":"pwned"},{"tool":"go","want":"1.25","reason":"bad_hash"}]}` + "\n", 0, "", 1},
	} {
		r := newExecRig(t, nil)
		toolsScript(r, func(so, _ io.Writer) int { _, _ = so.Write([]byte(c.out)); return c.code })
		rep, err := r.p.PrepareTools(context.Background(), wsA, "/work")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if rep.Skipped != c.skipped || len(rep.Problems) != c.nprob {
			t.Errorf("%s: %+v", name, rep)
		}
	}
}

func TestPrepareToolsRunsOnceAtATimePerWorkspaceAndSaysPreparing(t *testing.T) {
	r := newExecRig(t, nil)
	var now, peak, calls int32
	in := make(chan struct{}, 8)
	release := make(chan struct{})
	toolsScript(r, func(so, _ io.Writer) int {
		n := atomic.AddInt32(&now, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		atomic.AddInt32(&calls, 1)
		in <- struct{}{}
		<-release
		atomic.AddInt32(&now, -1)
		_, _ = so.Write([]byte(`{"present":[],"installed":[],"problems":[],"notes":[]}` + "\n"))
		return 0
	})
	if r.p.Preparing(wsA) {
		t.Fatal("preparing before anything runs")
	}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = r.p.PrepareTools(context.Background(), wsA, "/work") }()
	}
	<-in
	time.Sleep(100 * time.Millisecond) // the other two are waiting for the lock
	if !r.p.Preparing(wsA) {
		t.Error("not preparing while the installer runs")
	}
	if r.p.Preparing(wsB) {
		t.Error("another workspace is preparing")
	}
	for i := 0; i < 3; i++ {
		release <- struct{}{}
		if i < 2 {
			<-in
		}
	}
	wg.Wait()
	if atomic.LoadInt32(&peak) != 1 || atomic.LoadInt32(&calls) != 3 {
		t.Errorf("peak %d calls %d: one at a time, each asks again", peak, calls)
	}
	if r.p.Preparing(wsA) {
		t.Error("still preparing after the end")
	}
}

func TestPrepareToolsStopsWaitingWhenTheCallerGivesUp(t *testing.T) {
	r := newExecRig(t, nil)
	hold := make(chan struct{})
	started := make(chan struct{}, 1)
	toolsScript(r, func(so, _ io.Writer) int { started <- struct{}{}; <-hold; return 0 })
	go func() { _, _ = r.p.PrepareTools(context.Background(), wsA, "/work") }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := r.p.PrepareTools(ctx, wsA, "/work"); err == nil {
		t.Error("a waiter that gave up got an answer")
	}
	close(hold)
}

// The real wrapper code (wsrun.Run, in the fake daemon) answers the Bridge's exec: a repository that asks for nothing is an empty, successful report and no request leaves (the fake has no
// vendor to reach, and a request would be a failure here).
func TestTheRealWrapperAnswersAProjectThatAsksForNothingWithAnEmptyReport(t *testing.T) {
	r := newExecRig(t, nil)
	rep, err := r.p.PrepareTools(context.Background(), wsA, "/work")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != "" || rep.Installed != 0 || rep.Present != 0 || len(rep.Problems) != 0 {
		t.Errorf("%+v", rep)
	}
}

func TestPrepareToolsKeepsAtMostEightProblems(t *testing.T) {
	one := `{"tool":"node","want":"22","reason":"no_network"}`
	r := newExecRig(t, nil)
	toolsScript(r, func(so, _ io.Writer) int {
		_, _ = so.Write([]byte(`{"present":[],"installed":[],"problems":[` + strings.Repeat(one+",", 11) + one + `]}` + "\n"))
		return 0
	})
	rep, err := r.p.PrepareTools(context.Background(), wsA, "/work")
	if err != nil || len(rep.Problems) != 8 {
		t.Errorf("%d problems, err %v", len(rep.Problems), err)
	}
}

// FIX-2057 (task #2060): the installer is asked about /work or /work/<name> and nothing else.
func TestPrepareToolsTakesOnlyWorkOrAnAgentDirectoryBelowIt(t *testing.T) {
	r := newExecRig(t, nil)
	toolsScript(r, func(so, _ io.Writer) int {
		_, _ = so.Write([]byte(`{"present":[],"installed":[],"problems":[],"notes":[]}` + "\n"))
		return 0
	})
	for _, bad := range []string{"", "work", "/", "/etc", "/work/", "/work/..", "/work/a/b", "/work/a b", "/work/-x/../..", "/workx", "/work/\x00", "/work/" + strings.Repeat("a", 65), "/work/.."} {
		if _, err := r.p.PrepareTools(context.Background(), wsA, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, c := range r.execBodies() {
		if x := strs(c["Cmd"]); len(x) == 3 && x[1] == "prepare-tools" {
			t.Errorf("an exec was made for a refused directory: %v", x)
		}
	}
	for _, ok := range []string{"/work", "/work/main", "/work/a2", "/work/docs.v2"} {
		if _, err := r.p.PrepareTools(context.Background(), wsA, ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	var got []string
	for _, c := range r.execBodies() {
		if x := strs(c["Cmd"]); len(x) == 3 && x[1] == "prepare-tools" {
			got = append(got, x[2])
		}
	}
	if strings.Join(got, ",") != "/work,/work/main,/work/a2,/work/docs.v2" {
		t.Errorf("asked about %v", got)
	}
}
