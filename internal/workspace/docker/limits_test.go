package docker

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-1 (ADR-022 A2 section 5, D129, D139 DQ-6 and DQ-8): the limits a workspace's container is made with come from the project (checked against the template's ceiling), are
// recorded, and the swap is the memory (so a later raise is not held by a daemon's default swap); a start that would take the running workspaces' memory over the host's is refused.

func hostOf(t *testing.T, r *rig) map[string]any {
	t.Helper()
	c := r.d.Containers[ContainerName(wsA)]
	if c == nil {
		t.Fatal("no container")
	}
	return c.Body["HostConfig"].(map[string]any)
}

func TestCreateAppliesTheProjectsLimitsRecordsThemAndSetsSwapToMemory(t *testing.T) {
	r := newRig(t, nil)
	s := spec
	s.Limits = workspace.Limits{MemoryMiB: 3072, CPUs: 1, PIDs: 256, DiskGiB: 10}
	if _, err := r.p.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	h := hostOf(t, r)
	mem := float64(int64(3072) << 20)
	if h["Memory"] != mem || h["MemorySwap"] != mem || h["NanoCpus"] != float64(1_000_000_000) || h["PidsLimit"] != float64(256) {
		t.Errorf("host config: memory %v swap %v cpus %v pids %v", h["Memory"], h["MemorySwap"], h["NanoCpus"], h["PidsLimit"])
	}
	if got := r.st.recs[wsA].Limits; got != (workspace.Limits{MemoryMiB: 3072, CPUs: 1, PIDs: 256, DiskGiB: 10}) {
		t.Errorf("recorded limits: %+v", got)
	}
}

func TestAProjectWithoutSettingsGetsTheTemplatesValuesRecordedAndSwapEqualToMemory(t *testing.T) {
	r := newRig(t, nil)
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	h := hostOf(t, r)
	mem := float64(int64(4096) << 20)
	if h["Memory"] != mem || h["MemorySwap"] != mem || h["NanoCpus"] != float64(2_000_000_000) || h["PidsLimit"] != float64(1024) {
		t.Errorf("host config: %v", h)
	}
	if got := r.st.recs[wsA].Limits; got != (workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20}) {
		t.Errorf("recorded limits: %+v", got)
	}
}

func TestALimitOverTheTemplatesCeilingIsRefusedBeforeAnythingIsMade(t *testing.T) {
	r := newRig(t, func(c *Config) {
		ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"` + image + `","harnesses":["opencode"],"toolchain":{"source":"image"},` +
			`"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_memory_mib":6144}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		c.Templates = ts
	})
	s := spec
	s.Limits = workspace.Limits{MemoryMiB: 6145}
	_, err := r.p.Create(context.Background(), s)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonLimits)
	if r.d.Count("POST", "/containers/create") != 0 || len(r.st.recs) != 0 {
		t.Fatal("a workspace was made over the ceiling")
	}
	s.Limits = workspace.Limits{MemoryMiB: 6144}
	if _, err := r.p.Create(context.Background(), s); err != nil {
		t.Fatalf("the ceiling itself: %v", err)
	}
}

func TestAStartThatWouldTakeTheRunningMemoryOverTheHostsIsRefusedAndWhatIsRunningIsNotCounted(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000 // 4096 + 4096 would pass it
	})
	b := spec
	b.ID, b.Root = wsB, "/srv/work/other"
	for _, s := range []workspace.Spec{spec, b} {
		if _, err := r.p.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("the first start: %v", err)
	}
	err := r.p.Start(ctx, wsB)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
	if r.st.recs[wsB].Status == workspace.StatusRunning || r.d.Count("POST", "/containers/"+string(ContainerName(wsB))+"/start") != 0 {
		t.Fatal("the refused workspace was started")
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a second start of the running workspace is not a second share: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsB); err != nil {
		t.Fatalf("after the first stopped: %v", err)
	}
	// a workspace that records no limits (made before) counts with its template's memory
	rec := r.st.recs[wsB]
	rec.Limits = workspace.Limits{}
	r.st.recs[wsB] = rec
	if err := r.p.Stop(ctx, wsB); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	wantErr(t, r.p.Start(ctx, wsB), workspace.CodeUpstream, workspace.ReasonHostFull)
}

func TestWithoutAHostKeyNoSumIsCheckedAndOneWorkspaceOverTheKeyIsRefusedToo(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.HostMemoryMiB = 1024 }) // the template alone (4096) is over it
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonHostFull)
	r2 := newRig(t, nil)
	if _, err := r2.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r2.p.Start(ctx, wsA); err != nil {
		t.Fatalf("no key, no check: %v", err)
	}
}

// START-SPACE (task #2505): a Start is no longer held to twice the workspace's disk: it needs the start bound (2 GiB by default) whatever the workspace's disk limit is; a Create still wants
// the larger of 10 GiB and twice the disk.
func TestAStartNeedsTheStartBoundWhateverTheWorkspacesDiskIsAndACreateKeepsItsOwn(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	s := spec
	s.Limits = workspace.Limits{DiskGiB: 100} // 100 GiB of disk wants 200 GiB free to be CREATED
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 300<<30
	if _, err := r.p.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	r.fs.free = 150 << 30 // under what a create of it wants, far over what a start wants
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a start with 150 GiB free: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.fs.free = 1 << 30 // under the start bound
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonQuota)
	s2 := spec
	s2.ID, s2.Limits = wsB, workspace.Limits{DiskGiB: 100}
	r.fs.free = 150 << 30
	if _, err := r.p.Create(ctx, s2); err == nil {
		t.Error("a create of a 100 GiB workspace with 150 GiB free was accepted: it wants 200 GiB")
	}
}

func TestASumThatEqualsTheHostBoundIsAllowedAndOneMebibyteOverIsNot(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		bound int
		ok    bool
	}{{8192, true}, {8191, false}} {
		r := newRig(t, func(cfg *Config) {
			cfg.CheckRoot = func(context.Context, string) error { return nil }
			cfg.HostMemoryMiB = c.bound
		})
		b := spec
		b.ID, b.Root = wsB, "/srv/work/other"
		for _, s := range []workspace.Spec{spec, b} {
			if _, err := r.p.Create(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.p.Start(ctx, wsA); err != nil && c.bound >= 4096 {
			t.Fatalf("bound %d, first start: %v", c.bound, err)
		}
		err := r.p.Start(ctx, wsB) // 4096 + 4096 = 8192
		if c.ok && err != nil {
			t.Errorf("bound %d: the sum equals the bound: %v", c.bound, err)
		}
		if !c.ok {
			wantErr(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
		}
	}
}

// FIX-2022 (review #2024 P2-1): the check of the host memory bound and the status `running` were two steps with the whole of Start between them, so two starts at once both passed. The
// check now takes a reservation under a provider-wide lock, held until the start's record is `running` (or the start failed).

func twoWorkspaces(t *testing.T, r *rig) {
	t.Helper()
	b := spec
	b.ID, b.Root = wsB, "/srv/work/other"
	for _, s := range []workspace.Spec{spec, b} {
		if _, err := r.p.Create(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTwoStartsAtOnceCannotBothPassTheHostBound(t *testing.T) {
	for round := 0; round < 5; round++ {
		r := newRig(t, func(c *Config) {
			c.CheckRoot = func(context.Context, string) error { return nil }
			c.HostMemoryMiB = 6000 // one 4096 MiB workspace fits, two do not
		})
		twoWorkspaces(t, r)
		var arrived int32
		gate := make(chan struct{})
		r.st.putHook = func(rec workspace.Record) { // both starts are held where their record would become running: the interleaving that lets both pass an unlocked check
			if rec.Status != workspace.StatusRunning {
				return
			}
			if atomic.AddInt32(&arrived, 1) == 2 {
				close(gate)
			}
			select {
			case <-gate:
			case <-time.After(300 * time.Millisecond):
			}
		}
		errs := make(chan error, 2)
		for _, id := range []workspace.ID{wsA, wsB} {
			go func(id workspace.ID) { errs <- r.p.Start(context.Background(), id) }(id)
		}
		var ok, full int
		for i := 0; i < 2; i++ {
			switch err := <-errs; {
			case err == nil:
				ok++
			case isHostFull(err):
				full++
			default:
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if ok != 1 || full != 1 {
			t.Fatalf("round %d: %d started, %d refused: the bound was passed by two starts at once", round, ok, full)
		}
	}
}

func isHostFull(err error) bool {
	var e *workspace.Error
	return errors.As(err, &e) && e.Reason == workspace.ReasonHostFull
}

func TestAFailedStartGivesItsReservationBack(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000
	})
	twoWorkspaces(t, r)
	delete(r.d.Containers, "cirak-ws-"+string(wsA)) // A's start fails after its check
	if err := r.p.Start(ctx, wsA); err == nil {
		t.Fatal("the start of a workspace with no container worked")
	}
	if err := r.p.Start(ctx, wsB); err != nil {
		t.Fatalf("the failed start kept its 4096 MiB reserved: %v", err)
	}
}

func TestAReservationIsNotCountedTwiceWithItsRunningRecordAndASecondStartOfTheSameWorkspaceIsNotRefused(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.HostMemoryMiB = 4096 })
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- r.p.Start(ctx, wsA) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a start of the one workspace, with its own memory exactly the bound: %v", err)
		}
	}
}

func TestARunningWorkspaceWithASecondStartInFlightIsCountedOnce(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 8192 // A and B together are exactly the bound
	})
	twoWorkspaces(t, r)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	held, release := make(chan struct{}), make(chan struct{})
	r.st.putHook = func(rec workspace.Record) {
		if rec.ID == wsA && rec.Status == workspace.StatusRunning {
			close(held)
			<-release
		}
	}
	done := make(chan error, 1)
	go func() { done <- r.p.Start(ctx, wsA) }() // A's second start, held with its reservation in place while its record already runs
	<-held
	r.st.putHook = nil
	if err := r.p.Start(ctx, wsB); err != nil {
		t.Errorf("B was refused although A (4096, running and reserved) and B (4096) are exactly the bound: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTwoStartsOfOneWorkspaceHoldOneShareUntilTheLastIsGivenBack(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000
	})
	twoWorkspaces(t, r)
	a, b := r.st.recs[wsA], r.st.recs[wsB]
	rel1, err := r.p.reserveHostMemory(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	rel2, err := r.p.reserveHostMemory(ctx, a) // a second start of the same workspace: the same 4096 MiB, not 8192
	if err != nil {
		t.Fatalf("a second start of the workspace that holds the share: %v", err)
	}
	rel1()
	rel1() // giving back twice is one give-back
	if _, err := r.p.reserveHostMemory(ctx, b); !isHostFull(err) {
		t.Fatalf("the share was gone while the second start of A was still in flight: %v", err)
	}
	rel2()
	rel3, err := r.p.reserveHostMemory(ctx, b)
	if err != nil {
		t.Fatalf("after the last give-back: %v", err)
	}
	rel3()
}

// FIX-2022-2 (review #2025 P3-5, #2024 P3-3): a daemon whose kernel has no swap accounting stores MemorySwap -1 for a container made with a memory limit (moby's
// verifyPlatformContainerResources). Pinning swap == memory there would refuse and re-make every work container for ever; the value expected is read from GET /info (SwapLimit).

func TestOnAHostWithoutSwapAccountingTheContainerIsMadeAndPinnedWithMinusOne(t *testing.T) {
	r := newRig(t, nil)
	r.d.NoSwapLimit = true
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if got := hostOf(t, r)["MemorySwap"]; got != float64(-1) {
		t.Fatalf("MemorySwap %v on a host without swap accounting", got)
	}
	var sent bool
	for _, q := range r.d.Requests() {
		if q.Method == "POST" && strings.HasSuffix(q.Path, "/containers/create") && strings.Contains(string(q.Body), `"MemorySwap":-1`) {
			sent = true
		}
	}
	if !sent {
		t.Error("the create body did not ask for -1 (the daemon would only warn and rewrite it)")
	}
	if got := r.p.swapFor(4096 << 20); got != -1 {
		t.Errorf("swapFor %d", got)
	}
}

func TestWhereSwapIsAccountedTheSwapExpectedIsTheMemory(t *testing.T) {
	r := newRig(t, nil)
	if err := r.p.verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.p.swapFor(4096 << 20); got != 4096<<20 {
		t.Errorf("swapFor %d", got)
	}
}

// STOP-BTN (task #2123, point 3): a workspace whose container is in truth stopped (by hand, a reboot, an OOM kill) while its record says `running` counted for ever against
// workspace.host_memory_mib. Before a start is refused for memory the records of the running workspaces are brought to the daemon's word, and the sum is made again.
func TestAStartIsNotRefusedForTheMemoryOfAContainerThatIsInTruthStopped(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000 // one 4096 MiB workspace fits, two do not
	})
	twoWorkspaces(t, r)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.d.SetState(ContainerName(wsA), "exited") // stopped behind the record's back: the record still says running
	if r.st.recs[wsA].Status != workspace.StatusRunning {
		t.Fatalf("the rig's record says %s", r.st.recs[wsA].Status)
	}
	if err := r.p.Start(ctx, wsB); err != nil {
		t.Fatalf("a stopped container's memory still counts: %v", err)
	}
	if got := r.st.recs[wsA].Status; got != workspace.StatusStopped {
		t.Errorf("the record of the stopped container says %s", got)
	}
	if r.st.recs[wsB].Status != workspace.StatusRunning {
		t.Errorf("B is %s", r.st.recs[wsB].Status)
	}
}

// What is in truth running still counts, and a daemon that cannot answer counts as running (the record is kept), so the refusal stands.
func TestARunningContainerStillCountsAndAnUnreadableDaemonKeepsTheRecord(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000
	})
	twoWorkspaces(t, r)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	wantErr(t, r.p.Start(ctx, wsB), workspace.CodeUpstream, workspace.ReasonHostFull)
	if r.st.recs[wsA].Status != workspace.StatusRunning {
		t.Errorf("a running container's record was changed to %s", r.st.recs[wsA].Status)
	}
	delete(r.d.Containers, ContainerName(wsA)) // the daemon does not know it any more (failed): not "stopped", so the record stays and the refusal stands
	wantErr(t, r.p.Start(ctx, wsB), workspace.CodeUpstream, workspace.ReasonHostFull)
	if r.st.recs[wsA].Status != workspace.StatusRunning {
		t.Errorf("a missing container's record was changed to %s", r.st.recs[wsA].Status)
	}
}

// A workspace with a start or a raise in flight is not settled behind its back: its record stays and its share counts, whatever the daemon says at that moment.
func TestAWorkspaceWithAStartInFlightIsNotSettledToStoppedAndStillCounts(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 6000
	})
	twoWorkspaces(t, r)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.d.SetState(ContainerName(wsA), "exited")
	rel, err := r.p.reserveHostMemory(ctx, r.st.recs[wsA]) // a second start of A in flight: its reservation is held
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	if _, err := r.p.reserveHostMemory(ctx, r.st.recs[wsB]); !isHostFull(err) {
		t.Fatalf("the share of a workspace with a start in flight was dropped: %v", err)
	}
	if got := r.st.recs[wsA].Status; got != workspace.StatusRunning {
		t.Errorf("the record of a workspace with a start in flight was settled to %s", got)
	}
}

// FIX-2142 (task #2160, merge of STOP-BTN): a refusal made after the settle names the workspaces of the settled records, so a workspace whose container is in truth stopped is
// neither counted nor named in the sentence.
func TestAHostFullRefusalAfterTheSettleNamesOnlyWhatIsInTruthRunning(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) {
		c.CheckRoot = func(context.Context, string) error { return nil }
		c.HostMemoryMiB = 9000 // two 4096 MiB workspaces fit
	})
	twoWorkspaces(t, r)
	const wsC workspace.ID = "ws_cccccccccccccccccccccccccc"
	c := spec
	c.ID, c.Root = wsC, "/srv/work/third"
	if _, err := r.p.Create(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, id := range []workspace.ID{wsA, wsB} {
		if err := r.p.Start(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	r.d.SetState(ContainerName(wsB), "exited") // B is stopped behind its record's back
	r.p.cfg.HostMemoryMiB = 6000               // now A alone fits: C is refused even after B is settled
	err := r.p.Start(ctx, wsC)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonHostFull)
	var we *workspace.Error
	if !errors.As(err, &we) || we.Detail == nil {
		t.Fatalf("no detail: %v", err)
	}
	if !reflect.DeepEqual(we.Detail.Names, []string{string(wsA)}) || we.Detail.Used != 4096 {
		t.Fatalf("the refusal names %v with %d MiB used; want only %s with 4096", we.Detail.Names, we.Detail.Used, wsA)
	}
}

// RESOURCES-BY-JOB (task #2781): the record keeps what Chat chose beside the limits the container was made with.
func TestCreateKeepsTheChoiceInTheRecord(t *testing.T) {
	r := newRig(t, nil)
	s := spec
	s.Limits, s.Chosen = workspace.Limits{MemoryMiB: 2048, CPUs: 1, PIDs: 256, DiskGiB: 10}, workspace.Choice{MemoryMiB: 2048, CPUs: 1, Agents: 1}
	if _, err := r.p.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if got := r.st.recs[wsA].Chosen; got != (workspace.Choice{MemoryMiB: 2048, CPUs: 1, Agents: 1}) {
		t.Errorf("recorded choice: %+v", got)
	}
}
