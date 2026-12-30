package docker

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// SHARE-1 (ADR-022 A2 2.5, D139 DQ-3): at most max_runs runs of one workspace at once, counted where the starts are made; one more is refused with the closed word and the limit, not queued.

// runsTemplates is appsTemplates with limits.max_runs (0: not said, the default).
func runsTemplates(t *testing.T, pin string, maxRuns int) *workspace.Templates {
	t.Helper()
	lim := `"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20`
	if maxRuns > 0 {
		lim += `,"max_runs":` + strconv.Itoa(maxRuns)
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"claude-ws":{"version":1,"image":"` + image + `","harnesses":["claudecode"],` + lim + `},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + pin + `"}}}}`))
	if err != nil {
		t.Fatalf("templates: %v", err)
	}
	return ts
}

func newRunsRig(t *testing.T, maxRuns int) *execRig {
	t.Helper()
	tree := goodTree()
	return newExecRig(t, func(c *Config) {
		c.Templates = runsTemplates(t, digestOf(t, tree), maxRuns)
		c.AppsFS = func(string) fs.FS { return tree }
	})
}

func startHeld(t *testing.T, r *execRig, sp runner.Spawner, sub string) runner.Child {
	t.Helper()
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", sub)
	c, err := sp.Start(s)
	if err != nil {
		t.Fatalf("start in %s: %v", sub, err)
	}
	return c // its stdin is open: the helper waits for the prompt, so the run holds its slot
}

func finish(t *testing.T, c runner.Child) {
	t.Helper()
	_, _ = c.WriteStdin([]byte("x\n"))
	_ = c.CloseStdin()
	_, _ = io.ReadAll(c.Stdout())
	c.Wait()
}

func TestTheNextRunOverMaxRunsIsRefusedWithTheLimitAndNothingIsExeced(t *testing.T) {
	r := newRunsRig(t, 2)
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	c2 := startHeld(t, r, sp, "sub2")
	before := len(r.execBodies())
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub3")
	_, err := sp.Start(s)
	var sr runner.StartRefusal
	var lim runner.StartRefusalLimit
	if err == nil || !asRefusal(err, &sr) || sr.StartRefusedWord() != workspace.ReasonRunsFull || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Fatalf("a third run with max_runs 2: %v", err)
	}
	if n := len(r.execBodies()); n != before {
		t.Errorf("a refused run created an exec (%d before, %d after)", before, n)
	}
	if got := r.p.RunsOf(wsA); got != 2 {
		t.Errorf("the workspace holds %d slots, want 2", got)
	}
	finish(t, c1) // a slot is free again
	if got := r.p.RunsOf(wsA); got != 1 {
		t.Errorf("after one run ended: %d slots, want 1", got)
	}
	c3 := startHeld(t, r, sp, "sub3")
	finish(t, c2)
	finish(t, c3)
	if got := r.p.RunsOf(wsA); got != 0 {
		t.Errorf("after every run ended: %d slots", got)
	}
}

func TestATemplateWithoutMaxRunsHasTheDefaultOfFour(t *testing.T) {
	r := newRunsRig(t, 0)
	sp := r.spawner(t)
	var held []runner.Child
	for i := 0; i < workspace.DefaultMaxRuns; i++ {
		held = append(held, startHeld(t, r, sp, "sub"))
	}
	s := r.spec()
	if _, err := sp.Start(s); err == nil {
		t.Errorf("a fifth run started with the default limit %d", workspace.DefaultMaxRuns)
	}
	for _, c := range held {
		finish(t, c)
	}
}

func TestAWaitThatIsCalledTwiceGivesTheSlotBackOnce(t *testing.T) {
	r := newRunsRig(t, 2)
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	c2 := startHeld(t, r, sp, "sub") // the same directory: a slot given back twice would be the other run's
	finish(t, c1)
	c1.Wait() // a second Wait is the first one's answer
	if got := r.p.RunsOf(wsA); got != 1 {
		t.Errorf("two Waits of one run left %d slots, want 1 (the other run still holds its own)", got)
	}
	finish(t, c2)
}

func TestAnAgentIsRunningWhileARunHoldsASlotInItsDirectoryOrBelow(t *testing.T) {
	r := newRunsRig(t, 4)
	sp := r.spawner(t)
	c := startHeld(t, r, sp, "sub")
	if !r.p.AgentRunning(wsA, "/work/sub") || !r.p.AgentRunning(wsA, "/work") || r.p.AgentRunning(wsA, "/work/su") || r.p.AgentRunning(wsA, "/work/other") {
		t.Error("AgentRunning does not follow the directory (the agent's own, or below it; never a name that only shares a prefix)")
	}
	finish(t, c)
	if r.p.AgentRunning(wsA, "/work/sub") {
		t.Error("an ended run still counts")
	}
}

func TestAStartThatFailsAfterTheSlotWasTakenGivesItBack(t *testing.T) {
	r := newRunsRig(t, 1)
	sp := r.spawner(t)
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "claude") // the spawner refuses what it cannot map
	if _, err := sp.Start(s); err == nil {
		t.Fatal("a Dir outside the work directory started")
	}
	if got := r.p.RunsOf(wsA); got != 0 {
		t.Errorf("a refused spec holds %d slots", got)
	}
	c := startHeld(t, r, sp, "sub") // the one slot is free
	finish(t, c)
}

func asRefusal(err error, sr *runner.StartRefusal) bool {
	e, ok := err.(runner.StartRefusal)
	if ok {
		*sr = e
	}
	return ok
}

func asLimit(err error, l *runner.StartRefusalLimit) bool {
	e, ok := err.(runner.StartRefusalLimit)
	if ok {
		*l = e
	}
	return ok
}

// P3-2 of #2027: the limit fails closed. A registry that cannot answer refuses the run (nothing is exec'd, no slot is held); a template that is gone limits the workspace to one run, never
// to the default that may be above what the template said.
func TestARegistryThatCannotAnswerRefusesTheRunAndATemplateThatIsGoneAllowsOne(t *testing.T) {
	r := newRunsRig(t, 3)
	sp := r.spawner(t)
	before := len(r.execBodies())
	r.st.err = errors.New("the state file is unreadable")
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub")
	if _, err := sp.Start(s); err == nil {
		t.Fatal("a run started while the registry could not say its limit")
	}
	if got := len(r.execBodies()); got != before || r.p.RunsOf(wsA) != 0 {
		t.Errorf("a refused run made %d execs and holds %d slots", got-before, r.p.RunsOf(wsA))
	}
	r.st.err = nil
	r.p.cfg.Templates = runsTemplatesNamed(t, "other", 3) // the workspace's template is gone
	c := startHeld(t, r, sp, "sub")
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub2")
	if _, err := sp.Start(s); err == nil {
		t.Error("a second run started although the template is gone and the limit is one")
	}
	finish(t, c)
}

// runsTemplatesNamed is a templates file with one template of another name (the workspace's own is not in it).
func runsTemplatesNamed(t *testing.T, name string, maxRuns int) *workspace.Templates {
	t.Helper()
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"` + name + `":{"version":1,"image":"` + image + `","harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_runs":` + strconv.Itoa(maxRuns) + `}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// task #2044 (ADR-022 A2 5.1): the project's max_runs counts when the console set one, else the template's; it is read at each run, so a change counts at the next run in the same container.
func TestAProjectsMaxRunsCountsWhenSetElseTheTemplatesAndAChangeCountsAtTheNextRun(t *testing.T) {
	r := newRunsRig(t, 2)
	rec := r.st.recs[wsA]
	rec.Binding = workspace.Binding{Project: "api", Remote: "acme/api", Dev: 1, Ino: 2}
	r.st.recs[wsA] = rec
	n := 3
	r.p.SetProjectRuns(func(p string) int {
		if p == "api" {
			return n
		}
		return 99
	})
	sp := r.spawner(t)
	var held []runner.Child
	for i := 0; i < 3; i++ { // the template says 2, the project says 3
		held = append(held, startHeld(t, r, sp, "sub"))
	}
	s := r.spec()
	var lim runner.StartRefusalLimit
	if _, err := sp.Start(s); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 3 {
		t.Fatalf("a fourth run with the project's 3: %v", err)
	}
	n = 1 // the console lowered it: the next run is counted against 1 (three still run: nothing is killed)
	if _, err := sp.Start(s); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 1 {
		t.Errorf("after the console set 1: %v", err)
	}
	n = 0 // not set: the template's 2 counts
	if _, err := sp.Start(s); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Errorf("after the project's value was cleared: %v", err)
	}
	n = 99 // out of the bound (the registry holds none): the template's counts
	if _, err := sp.Start(s); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Errorf("a value over 16: %v", err)
	}
	for _, c := range held {
		finish(t, c)
	}
}

// A workspace that is not a project's never reads a project's value.
func TestAWorkspaceWithoutAProjectReadsNoProjectsMaxRuns(t *testing.T) {
	r := newRunsRig(t, 2)
	r.p.SetProjectRuns(func(string) int { return 9 })
	sp := r.spawner(t)
	c1, c2 := startHeld(t, r, sp, "sub"), startHeld(t, r, sp, "sub")
	var lim runner.StartRefusalLimit
	if _, err := sp.Start(r.spec()); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Errorf("a third run: %v", err)
	}
	finish(t, c1)
	finish(t, c2)
}

// The free-space check of an agent's copy reads the disk the record says (the project's, as Start reads it), not the template's.
func TestCheckSpaceOfReadsTheDiskOfTheRecordAndATemplatesForARecordWithoutLimits(t *testing.T) {
	r := newRunsRig(t, 2)
	ctx := context.Background()
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 100<<30 // the template's 20 GiB needs 40 GiB free; a record's 80 GiB needs 160
	rec := r.st.recs[wsA]
	rec.Limits = workspace.Limits{}
	r.st.recs[wsA] = rec
	if err := r.p.CheckSpaceOf(ctx, wsA); err != nil {
		t.Fatalf("a record without limits is checked with its template's disk: %v", err)
	}
	rec.Limits = workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 80}
	r.st.recs[wsA] = rec
	if err := r.p.CheckSpaceOf(ctx, wsA); err == nil {
		t.Fatal("a record whose disk is 80 GiB passed with 100 GiB free")
	}
	rec.Limits.DiskGiB = 10
	r.st.recs[wsA] = rec
	if err := r.p.CheckSpaceOf(ctx, wsA); err != nil {
		t.Errorf("a record whose disk is 10 GiB: %v", err)
	}
}

// RESOURCES-BY-JOB (task #2781): the agents Chat chose for a workspace are its runs, never above the project's (or the template's) max_runs, which stays the ceiling and is read at each run.
func TestTheAgentsChosenForAWorkspaceAreItsRunsUnderTheCeiling(t *testing.T) {
	r := newRunsRig(t, 3)
	rec := r.st.recs[wsA]
	rec.Binding = workspace.Binding{Project: "api", Remote: "acme/api", Dev: 1, Ino: 2}
	rec.Chosen = workspace.Choice{Agents: 2}
	r.st.recs[wsA] = rec
	n := 0
	r.p.SetProjectRuns(func(string) int { return n })
	sp := r.spawner(t)
	c1, c2 := startHeld(t, r, sp, "sub"), startHeld(t, r, sp, "sub")
	var lim runner.StartRefusalLimit
	if _, err := sp.Start(r.spec()); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Fatalf("a third run with 2 chosen under the template's 3: %v", err)
	}
	n = 1 // the console lowered the ceiling under the choice: the ceiling counts
	if _, err := sp.Start(r.spec()); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 1 {
		t.Errorf("a ceiling of 1 under a choice of 2: %v", err)
	}
	n = 8 // a higher ceiling does not raise the choice
	if _, err := sp.Start(r.spec()); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Errorf("a ceiling of 8 over a choice of 2: %v", err)
	}
	rec.Chosen = workspace.Choice{Agents: 1} // one agent chosen is one
	r.st.recs[wsA] = rec
	if _, err := sp.Start(r.spec()); err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 1 {
		t.Errorf("a choice of 1: %v", err)
	}
	finish(t, c1)
	finish(t, c2)
}
