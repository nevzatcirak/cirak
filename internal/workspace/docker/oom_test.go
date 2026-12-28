package docker

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// OOM-SENTENCE (ADR-022 A2 5.5): the signal is the CHANGE of the container's OOMKilled during the run (false at its start, true at its end), a SIGKILL end, the same container start and no
// stop of the Bridge's own between. Every other case says nothing about memory.
func TestOnlyTheFlagsChangeDuringASIGKILLedRunSaysOutOfMemory(t *testing.T) {
	setFlag := func(r *execRig, v bool) {
		r.d.Mu.Lock()
		r.d.Containers[ContainerName(wsA)].OOMKilled = v
		r.d.Mu.Unlock()
	}
	limit := func(t *testing.T, r *execRig) int {
		rec, err := r.p.known(context.Background(), wsA)
		if err != nil {
			t.Fatal(err)
		}
		l, ok := r.p.limitsOf(rec)
		if !ok || l.MemoryMiB == 0 {
			t.Fatalf("the rig has no memory limit: %+v", l)
		}
		return l.MemoryMiB
	}
	cases := map[string]struct {
		mode    string
		before  bool             // the flag at the run's start
		between func(r *execRig) // during the run
		want    bool
	}{
		"the flag changed":           {mode: "oom", between: func(r *execRig) { setFlag(r, true) }, want: true},
		"the flag stayed false":      {mode: "oom"},
		"the flag was true already":  {mode: "oom", before: true, between: func(r *execRig) { setFlag(r, true) }},
		"a stop of the Bridge's own": {mode: "oom", between: func(r *execRig) { setFlag(r, true); r.p.stopped(wsA) }},
		"the container started again": {mode: "oom", between: func(r *execRig) {
			setFlag(r, true)
			r.d.Mu.Lock()
			r.d.Containers[ContainerName(wsA)].StartedAt = "2027-01-01T00:00:00Z"
			r.d.Mu.Unlock()
		}},
		"no SIGKILL, the flag changed": {mode: "claude", between: func(r *execRig) { setFlag(r, true) }},
	}
	for name, c := range cases {
		r := workOutsideRig(t)
		setFlag(r, c.before)
		var between func()
		if c.between != nil {
			between = func() { c.between(r) }
		}
		x, _ := workRun(t, r, c.mode, between)
		if x.Unknown {
			t.Fatalf("%s: the run was not proven ended: %+v", name, x)
		}
		if x.OutOfMemory != c.want {
			t.Errorf("%s: %+v", name, x)
		}
		if c.want && x.MemoryMiB != limit(t, r) {
			t.Errorf("%s: the limit %d, want %d", name, x.MemoryMiB, limit(t, r))
		}
		if !c.want && x.MemoryMiB != 0 {
			t.Errorf("%s: a limit without the sentence: %+v", name, x)
		}
		if c.mode == "oom" && x.Signal != "killed" {
			t.Errorf("%s: the helper did not end by SIGKILL: %+v", name, x)
		}
	}
}

// The daemon that cannot say the flag at the run's start: nothing is ever said about memory for that run.
func TestAFlagThatCouldNotBeReadAtTheStartSaysNothing(t *testing.T) {
	r := workOutsideRig(t)
	r.d.Mu.Lock()
	r.d.Containers[ContainerName(wsA)].OOMKilled = true // the flag is true at the end: only the missing start makes the answer "no"
	started := r.d.Containers[ContainerName(wsA)].StartedAt
	r.d.Mu.Unlock()
	w := oomWatch{startedAt: started, stops: r.p.stopsOf(wsA)} // what watchOOM gives when the inspect fails (ok false), with everything else as it would be
	if _, ok := r.p.outOfMemory(context.Background(), wsA, w); ok {
		t.Fatal("a run without the start's flag said out of memory")
	}
	var _ runner.Exit
}

// The Bridge's own Stop counts as its kill: it is counted before the stop is asked for.
func TestTheBridgesStopIsCountedBeforeTheDaemonIsAsked(t *testing.T) {
	r := workOutsideRig(t)
	before := r.p.stopsOf(wsA)
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if r.p.stopsOf(wsA) != before+1 {
		t.Fatalf("%d -> %d", before, r.p.stopsOf(wsA))
	}
}
