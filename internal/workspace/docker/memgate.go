package docker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// MEMORY-GATE (D224 (2), task #2774): a run starts only when the memory free now can take it, not only when the sum of the workspaces' limits allows it (LIMITS-1's bound stays as it
// is). Live, 30 December, a 7.7 GB host ran four agents of one project in one workspace: memory and swap were full and the tests were killed, while every bound said yes.
//
// What the gate asks, and why:
//   - MemAvailable of /proc/meminfo: the kernel's own estimate of what a new program can have without swapping, page cache it can drop included. Below one run's memory
//     (workspace.RunMemoryMiB) the run is refused. MemFree would refuse a host whose memory is only cache; the sum of the limits says nothing of what other programs use.
//   - Free swap together with the pressure numbers (/proc/pressure/memory, "some avg10": the share of the last ten seconds in which a task waited for memory): swap in use alone is
//     not a shortage (the kernel moves pages that nobody touches there, and MemAvailable stays good), so a nearly full swap (less than a tenth free) refuses only while programs wait
//     for memory (some avg10 of 10 % or more): then the work is growing into the last of the swap. A kernel without the pressure file leaves this out; MemAvailable still decides.
//   - The workspace's own memory (its harness container's use from the one-shot stats against its limit), only beside other runs in the same workspace: one more run needs its
//     share free in the container (one run's memory, or the limit over its agents at once when that is less), or it would push its siblings into the container's OOM. The first run
//     is held by the container's limit alone.
//
// It fails open, and says so in the log, when the host's memory or the workspace's use cannot be read: the closed bounds stay (the sum of the limits under workspace.host_memory_mib,
// a hard memory limit on every container, the OOM sentence when one is reached), so an unreadable number risks an OOM inside one workspace, never the host; refusing every run would
// stop all work on a host whose /proc is not the daemon's (a Bridge on macOS) for a number that is not the safety bound. A refusal is never a queue: the person is told the numbers
// and tries again.

// HostMemory is what the gate reads of the host, in MiB: MemAvailable, SwapTotal and SwapFree of /proc/meminfo, and "some avg10" of /proc/pressure/memory (HavePressure false: not read).
type HostMemory struct {
	AvailableMiB, SwapTotalMiB, SwapFreeMiB int64
	Pressure                                float64
	HavePressure                            bool
}

// The swap and pressure bounds of the gate: swap with less than a tenth of it free is nearly full; tasks that waited for memory in 10 % of the last ten seconds are waiting.
const (
	swapNearlyFullDiv = 10
	pressureWaiting   = 10.0
)

// ReadHostMemory reads the host's memory from the kernel's files (Linux). An error says MemAvailable cannot be read; a missing pressure file is not one.
func ReadHostMemory() (HostMemory, error) { return readHostMemory(os.ReadFile) }

func readHostMemory(read func(string) ([]byte, error)) (HostMemory, error) {
	mi, err := read("/proc/meminfo")
	if err != nil {
		return HostMemory{}, errors.New("memory gate: meminfo unreadable")
	}
	ps, _ := read("/proc/pressure/memory") // a kernel without PSI: the gate asks MemAvailable and the swap only
	h, ok := ParseHostMemory(mi, ps)
	if !ok {
		return HostMemory{}, errors.New("memory gate: meminfo has no MemAvailable")
	}
	return h, nil
}

// ParseHostMemory reads a /proc/meminfo text and a /proc/pressure/memory text; ok is false when MemAvailable is not a whole number of kB. A pressure line that is not
// "some avg10=<0 to 100>" leaves HavePressure false.
func ParseHostMemory(meminfo, pressure []byte) (h HostMemory, ok bool) {
	sc := bufio.NewScanner(bytes.NewReader(meminfo))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 || f[2] != "kB" {
			continue
		}
		kb, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil || kb < 0 || kb > 1<<40 {
			continue
		}
		switch f[0] {
		case "MemAvailable:":
			h.AvailableMiB, ok = kb/1024, true
		case "SwapTotal:":
			h.SwapTotalMiB = kb / 1024
		case "SwapFree:":
			h.SwapFreeMiB = kb / 1024
		}
	}
	for _, line := range strings.Split(string(pressure), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "some" || !strings.HasPrefix(f[1], "avg10=") {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimPrefix(f[1], "avg10="), 64)
		if err == nil && v >= 0 && v <= 100 {
			h.Pressure, h.HavePressure = v, true
		}
	}
	return h, ok
}

// hostVerdict is the refusal of the host's memory for one more run (nil: it may start); others are the runs of Cirak at work on the host besides this one.
func hostVerdict(h HostMemory, others int) *reasontext.Detail {
	need := int64(workspace.RunMemoryMiB)
	if h.AvailableMiB < need {
		return &reasontext.Detail{Memory: reasontext.MemoryHost, FreeMiB: h.AvailableMiB, NeedMiB: need, Count: others}
	}
	if h.SwapTotalMiB > 0 && h.SwapFreeMiB*swapNearlyFullDiv < h.SwapTotalMiB && h.HavePressure && h.Pressure >= pressureWaiting {
		return &reasontext.Detail{Memory: reasontext.MemorySwap, FreeMiB: h.SwapFreeMiB, TotalMiB: h.SwapTotalMiB, NeedMiB: need, Count: others}
	}
	return nil
}

// workspaceVerdict is the refusal of the workspace's own memory (limit and use in MiB) for one more run beside inWS runs already in it (nil: it may start). A run needs its share of
// the limit free: one run's memory, or the limit over the workspace's agents at once (runs) when that is less, so that an own max_runs above the memory's default (four agents in
// 512 MiB) stays what the person set. Without another run, or without a limit, it never refuses.
func workspaceVerdict(limit, used int64, inWS, runs int) *reasontext.Detail {
	if inWS < 1 || limit <= 0 {
		return nil
	}
	need := int64(workspace.RunMemoryMiB)
	if runs > 0 {
		need = min(need, limit/int64(runs))
	}
	free := max(limit-used, 0)
	if free < need {
		return &reasontext.Detail{Memory: reasontext.MemoryWorkspace, FreeMiB: free, Own: limit, NeedMiB: need, Count: inWS}
	}
	return nil
}

// runsNow is the runs that hold a slot: on the whole provider, and in the workspace id.
func (p *Provider) runsNow(id workspace.ID) (all, inWS int) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for _, l := range p.runN {
		all += len(l)
	}
	return all, len(p.runN[id])
}

// memoryGate is asked by a run's Start once it holds its slot (so the counts include it): a refusal is a closed workspace_memory_low with the numbers; nil lets the run go on. A
// provider without a HostMemoryRead has no gate.
func (p *Provider) memoryGate(ctx context.Context, id workspace.ID) error {
	if p.cfg.HostMemoryRead == nil {
		return nil
	}
	all, inWS := p.runsNow(id)
	if h, err := p.cfg.HostMemoryRead(); err != nil {
		log.Printf("workspace: the host's free memory cannot be read, the memory gate lets this run start (the workspace's memory limit still holds): %v", err) // a constant text of this file
	} else if d := hostVerdict(h, max(all-1, 0)); d != nil {
		return memoryLow(d)
	}
	if inWS < 2 {
		return nil
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return nil // the run's own Start refuses an unknown workspace on its next step
	}
	lim, ok := p.limitsOf(r)
	if !ok || lim.MemoryMiB <= 0 {
		return nil
	}
	u, have, err := p.Usage(ctx, id)
	if err != nil || !have {
		log.Printf("workspace: the memory in use of workspace %s cannot be read, the memory gate lets this run start (its memory limit still holds)", id)
		return nil
	}
	runs, err := p.runsLimit(ctx, id)
	if err != nil {
		runs = 0 // one run's memory is the need then
	}
	if d := workspaceVerdict(int64(lim.MemoryMiB), int64(u.MemoryMiB), inWS-1, runs); d != nil {
		return memoryLow(d)
	}
	return nil
}

func memoryLow(d *reasontext.Detail) error {
	return &startRefused{we: &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonMemoryLow, Detail: d}}
}

// RoomOf is a workspace's memory limit and the runs that may work in it at once (its project's or template's max_runs, else the default of its memory), for list_catalog
// (MEMORY-GATE, D224 (4)); ok is false when the registry cannot say. It sends nothing to the daemon.
func (p *Provider) RoomOf(ctx context.Context, id workspace.ID) (memMiB, runs int, ok bool) {
	r, err := p.known(ctx, id)
	if err != nil {
		return 0, 0, false
	}
	if lim, have := p.limitsOf(r); have {
		memMiB = lim.MemoryMiB
	}
	runs, err = p.runsLimit(ctx, id)
	if err != nil {
		return 0, 0, false
	}
	return memMiB, runs, true
}
