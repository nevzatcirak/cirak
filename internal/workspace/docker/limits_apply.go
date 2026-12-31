package docker

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-2 (ADR-022 A2 5.2, 5.4 and 5.5; D139 DQ-8 and DQ-9): a limit is changed in place. The Bridge asks what the limits of a workspace should be (Config.WantedLimits: its project's
// settings under its template), compares it with what its container carries, and sends the update call with the closed body. Raising is applied at once; lowering the memory only to a container
// that is not running (so no run's process is reclaimed or killed: the next start applies it); CPUs and processes either way (they slow, they do not kill). A raise of a running workspace's
// memory is checked against the host sum before the call (refused workspace_host_full with the numbers the policy gives, DQ-9). The record gets the new limits only after the daemon answered.

// LimitsEffect says what an apply did.
type LimitsEffect string

const (
	LimitsSame    LimitsEffect = "same"    // nothing to change (or nothing known to change it to)
	LimitsApplied LimitsEffect = "applied" // the container and the record carry the wanted limits
	LimitsWaits   LimitsEffect = "waits"   // everything else was applied; a memory lowering waits for the next start (the container runs)
)

// SetWantedLimits sets Config.WantedLimits after the provider was made: the project registry is wired after the workspace runtime (LIMITS-2).
func (p *Provider) SetWantedLimits(f func(ctx context.Context, r workspace.Record) (workspace.Limits, bool)) {
	p.limMu.Lock()
	defer p.limMu.Unlock()
	p.cfg.WantedLimits = f
}

// ApplyWanted brings the container of one workspace to the limits Config.WantedLimits names for it.
func (p *Provider) ApplyWanted(ctx context.Context, id workspace.ID) (LimitsEffect, error) {
	if _, err := p.known(ctx, id); err != nil {
		return LimitsSame, err
	}
	if err := p.verify(ctx); err != nil {
		return LimitsSame, err
	}
	_, eff, err := p.settleLimits(ctx, id)
	return eff, err
}

// settleLimits is the apply, under one lock for all workspaces (the daemon's answer and the record are one step, and two applies of one workspace never cross); it returns the record as it is after.
func (p *Provider) settleLimits(ctx context.Context, id workspace.ID) (workspace.Record, LimitsEffect, error) {
	p.limMu.Lock()
	defer p.limMu.Unlock()
	r, err := p.cfg.Registry.Get(ctx, id)
	if err != nil {
		return r, LimitsSame, err
	}
	if p.cfg.WantedLimits == nil {
		return r, LimitsSame, nil
	}
	want, ok := p.cfg.WantedLimits(ctx, r)
	if !ok || want.IsZero() {
		return r, LimitsSame, nil
	}
	main := ContainerName(id)
	c, have, err := p.peek(ctx, main)
	if err != nil {
		return r, LimitsSame, err
	}
	if !have {
		return r, LimitsSame, nil // no container: the start finds none and says so as it always did
	}
	recorded, _ := p.limitsOf(r)
	// what the container carries is what decides (a crash between the daemon's answer and the record leaves them apart): memory in MiB, whole CPUs, processes
	actual := recorded
	actual.MemoryMiB, actual.CPUs, actual.PIDs = int(c.HostConfig.Memory>>20), int(c.HostConfig.NanoCpus/1_000_000_000), c.HostConfig.PidsLimit
	running := stateOf(c.State.Status) == workspace.StatusRunning
	next, waits := want, false
	if running && want.MemoryMiB < actual.MemoryMiB { // lowering memory under a running container's use would make the kernel reclaim or kill: it waits for the stop
		next.MemoryMiB, waits = actual.MemoryMiB, true
	}
	if next == recorded && next.MemoryMiB == actual.MemoryMiB && next.CPUs == actual.CPUs && next.PIDs == actual.PIDs {
		if waits {
			return r, LimitsWaits, nil
		}
		return r, LimitsSame, nil
	}
	if next.DiskGiB > recorded.DiskGiB { // RESOURCES-BY-JOB: a disk raised in place is asked against workspace.host_disk_gib first, as a create is (the others at their own)
		recs, err := p.cfg.Registry.List(ctx)
		if err != nil {
			return r, LimitsSame, err
		}
		others := recs[:0:0]
		for _, o := range recs {
			if o.ID != id {
				others = append(others, o)
			}
		}
		if err := p.checkDiskSum(others, next.DiskGiB); err != nil {
			return r, LimitsSame, err
		}
	}
	if running && next.MemoryMiB > actual.MemoryMiB { // the sum counts this workspace at its new value before anything is sent
		r2 := r
		r2.Limits = next
		release, err := p.reserveHostMemory(ctx, r2)
		if err != nil {
			return r, LimitsSame, err
		}
		defer release()
	}
	if next.MemoryMiB != actual.MemoryMiB || next.CPUs != actual.CPUs || next.PIDs != actual.PIDs {
		mem := int64(next.MemoryMiB) << 20
		if err := p.eng.UpdateContainer(ctx, main, UpdateBody{Memory: mem, MemorySwap: p.swapFor(mem), NanoCpus: int64(next.CPUs) * 1_000_000_000, PidsLimit: int64(next.PIDs)}); err != nil {
			return r, LimitsSame, fail(err)
		}
	}
	r.Limits = next
	nr, err := p.put(ctx, r, r.Status) // the record only after the daemon answered
	if err != nil {
		return r, LimitsSame, fail(err)
	}
	if waits {
		return nr, LimitsWaits, nil
	}
	return nr, LimitsApplied, nil
}

// Usage is one sample of what a running workspace uses: memory in MiB (the cache the kernel may take back is left out, as `docker stats` does) and processes.
type Usage struct{ MemoryMiB, PIDs int }

// Usage reads the use of a workspace's harness container from the daemon's one-shot stats; ok is false when the container does not run.
func (p *Provider) Usage(ctx context.Context, id workspace.ID) (u Usage, ok bool, err error) {
	if _, err := p.known(ctx, id); err != nil {
		return u, false, err
	}
	if err := p.verify(ctx); err != nil {
		return u, false, err
	}
	c, have, err := p.peek(ctx, ContainerName(id))
	if err != nil || !have || stateOf(c.State.Status) != workspace.StatusRunning {
		return u, false, err
	}
	s, err := p.eng.Stats(ctx, ContainerName(id))
	if err != nil {
		return u, false, fail(err)
	}
	used := s.MemoryStats.Usage
	for _, k := range []string{"inactive_file", "total_inactive_file"} { // cgroup v2, then v1
		if f, ok := s.MemoryStats.Stats[k]; ok && f <= used {
			used -= f
			break
		}
	}
	const maxMiB = 1 << 20
	mib, pids := used>>20, s.PidsStats.Current
	if mib > maxMiB {
		mib = maxMiB
	}
	if pids > 1<<20 {
		pids = 1 << 20
	}
	return Usage{MemoryMiB: int(mib), PIDs: int(pids)}, true, nil
}
