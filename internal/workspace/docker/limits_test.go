package docker

import (
	"context"
	"testing"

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

func TestADisksValueAtStartIsTheRecordedOne(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	s := spec
	s.Limits = workspace.Limits{DiskGiB: 100} // 100 GiB of disk wants 200 GiB free
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 300<<30
	if _, err := r.p.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	r.fs.free = 150 << 30
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonQuota)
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
