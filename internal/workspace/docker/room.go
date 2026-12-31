package docker

import (
	"context"
	"sort"
	"time"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ROOM (D222, task #2759): whether one more workspace (or the start of one that sleeps) has room, said BEFORE a session is opened, with the same functions that refuse it in Create and
// Start: the server's number of workspaces (the lifecycle file's max_workspaces), the free disk and the sum of the disk limits (host_disk_gib), and the sum of the running workspaces'
// memory limits (host_memory_mib). None of these calls the daemon, writes or reserves anything; a refusal is the closed workspace error Create or Start would answer, numbers included.

// countBound is the server's number of workspaces: running plus stopped, never a deleted one (a tombstone takes no slot), against the lifecycle file's max_workspaces.
func (p *Provider) countBound(recs []workspace.Record) error {
	if live := liveCount(recs); live >= p.cfg.MaxWorkspaces {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota,
			Detail: &reasontext.Detail{Quota: reasontext.QuotaCount, Count: live, Max: p.cfg.MaxWorkspaces}}
	}
	return nil
}

func liveCount(recs []workspace.Record) int {
	n := 0
	for _, r := range recs {
		if r.Status != workspace.StatusDeleted {
			n++
		}
	}
	return n
}

// RoomCreate says whether a new workspace of the template with the project's limits has room: the bounds of a Create before the daemon (count, free disk, disk sum), then the memory
// bound of its first start. nil is room; else the closed error Create or Start would answer: the FIRST bound that refuses in this fixed order, not the numerically tightest.
func (p *Provider) RoomCreate(ctx context.Context, template string, limits workspace.Limits) error {
	tpl, ok := p.cfg.Templates.Lookup(template)
	if !ok {
		return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return fail(err)
	}
	if err := p.countBound(recs); err != nil {
		return err
	}
	lim, err := tpl.Effective(limits)
	if err != nil {
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonLimits}
	}
	if err := CheckSpace(p.cfg.FS, p.cfg.StateDir, lim.DiskGiB); err != nil {
		return err
	}
	if err := p.checkDiskSum(recs, lim.DiskGiB); err != nil {
		return err
	}
	return p.memoryRoom(recs, workspace.Record{Template: template, Limits: lim})
}

// RoomStart says whether a workspace that exists and is stopped has room to start: the free disk of a start (START-SPACE) and the memory bound. A running workspace has room; nil is
// room, else the closed error Start would answer.
func (p *Provider) RoomStart(ctx context.Context, id workspace.ID) error {
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	if r.Status == workspace.StatusRunning {
		return nil
	}
	disk := p.disk(r.Template)
	if !r.Limits.IsZero() {
		disk = r.Limits.DiskGiB
	}
	if err := CheckSpaceStart(p.cfg.FS, p.cfg.StateDir, disk, p.cfg.StartMinFreeGiB); err != nil {
		return err
	}
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return fail(err)
	}
	return p.memoryRoom(recs, r)
}

// memoryRoom is reserveHostMemory's sum without the reservation (and without settling records the daemon says are stopped: that writes): a start of r over the bound is the same refusal.
func (p *Provider) memoryRoom(recs []workspace.Record, r workspace.Record) error {
	if p.cfg.HostMemoryMiB <= 0 {
		return nil
	}
	own, _ := p.limitsOf(r)
	p.memMu.Lock()
	sum, names := p.memorySumLocked(recs, r, own.MemoryMiB)
	p.memMu.Unlock()
	if sum > p.cfg.HostMemoryMiB {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonHostFull,
			Detail: &reasontext.Detail{Used: int64(sum - own.MemoryMiB), Own: int64(own.MemoryMiB), Bound: int64(p.cfg.HostMemoryMiB), Names: names}}
	}
	return nil
}

// CensusEntry is one workspace that is not deleted, as ROOM lists it: its id, project and name (the binding; empty for a workspace of no project), its state, when its record last
// changed (for a stopped one: since when it sleeps) and its disk limit.
type CensusEntry struct {
	ID        workspace.ID
	Project   string
	Name      string
	Status    workspace.Status
	UpdatedAt time.Time
	DiskGiB   int
}

// Census is the server's number of workspaces against max_workspaces, and the workspaces, the ones that sleep longest first, then the others by id.
type Census struct {
	Live, Max  int
	Workspaces []CensusEntry
}

// Census reads the records (no daemon call).
func (p *Provider) Census(ctx context.Context) (Census, error) {
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return Census{}, fail(err)
	}
	c := Census{Live: liveCount(recs), Max: p.cfg.MaxWorkspaces}
	for _, r := range recs {
		if r.Status == workspace.StatusDeleted {
			continue
		}
		l, _ := p.limitsOf(r)
		e := CensusEntry{ID: r.ID, Status: r.Status, UpdatedAt: r.UpdatedAt, DiskGiB: l.DiskGiB}
		if r.Binding.Bound() {
			e.Project, e.Name = r.Binding.Project, r.Binding.Name()
		}
		c.Workspaces = append(c.Workspaces, e)
	}
	sort.SliceStable(c.Workspaces, func(i, j int) bool {
		a, b := c.Workspaces[i], c.Workspaces[j]
		if (a.Status == workspace.StatusStopped) != (b.Status == workspace.StatusStopped) {
			return a.Status == workspace.StatusStopped
		}
		if a.Status == workspace.StatusStopped && !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.Before(b.UpdatedAt)
		}
		return a.ID < b.ID
	})
	return c, nil
}
