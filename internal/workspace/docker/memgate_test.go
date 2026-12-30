package docker

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// MEMORY-GATE (D224 (2), task #2774): a run starts only when the host has the memory free for it (MemAvailable), not only when the sum of the workspaces' limits allows it; beside the
// runs already in a workspace, the workspace's own limit must leave one run's memory free too. Swap in use alone is not a shortage; swap nearly full while programs wait for memory is.

const meminfoSample = "MemTotal:        8060000 kB\nMemFree:          200000 kB\nMemAvailable:    2621440 kB\nBuffers:           10000 kB\nSwapTotal:       4194304 kB\nSwapFree:         204800 kB\n"

func TestHostMemoryIsReadFromMeminfoAndThePressureFile(t *testing.T) {
	h, ok := ParseHostMemory([]byte(meminfoSample), []byte("some avg10=12.50 avg60=3.00 avg300=1.00 total=123\nfull avg10=4.00 avg60=1.00 avg300=0.50 total=45\n"))
	if !ok || h.AvailableMiB != 2560 || h.SwapTotalMiB != 4096 || h.SwapFreeMiB != 200 || !h.HavePressure || h.Pressure != 12.5 {
		t.Fatalf("parsed %+v ok %v", h, ok)
	}
	for name, p := range map[string]string{"missing": "", "garbage": "some avg10=x avg60=1", "full only": "full avg10=50.00 avg60=1 avg300=1 total=1", "negative": "some avg10=-1.00 avg60=0 avg300=0 total=0", "over": "some avg10=100.01 avg60=0 avg300=0 total=0"} {
		h, ok := ParseHostMemory([]byte(meminfoSample), []byte(p))
		if !ok || h.HavePressure {
			t.Errorf("%s pressure %q: %+v ok %v (the gate then asks MemAvailable only)", name, p, h, ok)
		}
	}
	for name, m := range map[string]string{"no MemAvailable": "MemTotal: 8060000 kB\nMemFree: 200000 kB\n", "not kB": "MemAvailable: 2621440 MB\n", "not a number": "MemAvailable: lots kB\n", "negative": "MemAvailable: -5 kB\n", "empty": ""} {
		if _, ok := ParseHostMemory([]byte(m), nil); ok {
			t.Errorf("%s: read as known", name)
		}
	}
	if h, ok := ParseHostMemory([]byte("MemAvailable: 1048576 kB\n"), nil); !ok || h.SwapTotalMiB != 0 || h.AvailableMiB != 1024 {
		t.Errorf("a host without swap lines: %+v %v", h, ok)
	}
}

func TestReadHostMemoryReadsTheTwoKernelFilesAndFailsOnlyWithoutMemAvailable(t *testing.T) {
	files := map[string]string{"/proc/meminfo": meminfoSample, "/proc/pressure/memory": "some avg10=1.00 avg60=0 avg300=0 total=1\n"}
	read := func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, errors.New("no such file")
	}
	if h, err := readHostMemory(read); err != nil || h.AvailableMiB != 2560 || !h.HavePressure {
		t.Fatalf("%+v %v", h, err)
	}
	delete(files, "/proc/pressure/memory") // a kernel without PSI
	if h, err := readHostMemory(read); err != nil || h.HavePressure {
		t.Errorf("without the pressure file: %+v %v", h, err)
	}
	delete(files, "/proc/meminfo")
	if _, err := readHostMemory(read); err == nil {
		t.Error("an unreadable meminfo is not an error")
	}
}

func TestTheHostVerdictAsksMemAvailableAndSwapOnlyWithPressure(t *testing.T) {
	plenty := HostMemory{AvailableMiB: 3000}
	for name, c := range map[string]struct {
		h    HostMemory
		want string // "" lets the run start
	}{
		"enough free":                          {plenty, ""},
		"exactly one run":                      {HostMemory{AvailableMiB: workspace.RunMemoryMiB}, ""},
		"one MiB short":                        {HostMemory{AvailableMiB: workspace.RunMemoryMiB - 1}, reasontext.MemoryHost},
		"swap nearly full, nobody waits":       {HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4096, SwapFreeMiB: 200, HavePressure: true, Pressure: 9.99}, ""},
		"swap nearly full, pressure unknown":   {HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4096, SwapFreeMiB: 200}, ""},
		"swap nearly full and programs wait":   {HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4096, SwapFreeMiB: 200, HavePressure: true, Pressure: 10}, reasontext.MemorySwap},
		"swap a tenth free and programs wait":  {HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4000, SwapFreeMiB: 400, HavePressure: true, Pressure: 50}, ""},
		"swap just under a tenth, they wait":   {HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4000, SwapFreeMiB: 399, HavePressure: true, Pressure: 50}, reasontext.MemorySwap},
		"no swap at all, programs wait":        {HostMemory{AvailableMiB: 2560, HavePressure: true, Pressure: 80}, ""},
		"swap in use with room, programs wait": {HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4096, SwapFreeMiB: 3000, HavePressure: true, Pressure: 80}, ""},
	} {
		d := hostVerdict(c.h, 3)
		switch {
		case c.want == "" && d != nil:
			t.Errorf("%s: refused %+v", name, d)
		case c.want != "" && (d == nil || d.Memory != c.want || d.Count != 3 || d.NeedMiB != workspace.RunMemoryMiB):
			t.Errorf("%s: %+v, want a %s refusal with 3 agents and one run's need", name, d, c.want)
		}
	}
	if d := hostVerdict(HostMemory{AvailableMiB: 614}, 0); d == nil || d.FreeMiB != 614 {
		t.Errorf("the free memory is not in the refusal: %+v", d)
	}
	if d := hostVerdict(HostMemory{AvailableMiB: 2560, SwapTotalMiB: 4096, SwapFreeMiB: 200, HavePressure: true, Pressure: 20}, 1); d == nil || d.FreeMiB != 200 || d.TotalMiB != 4096 {
		t.Errorf("the swap is not in its refusal: %+v", d)
	}
}

func TestTheWorkspaceVerdictCountsOnlyBesideOtherRuns(t *testing.T) {
	for name, c := range map[string]struct {
		limit, used int64
		inWS, runs  int
		refuse      bool
		need        int64
	}{
		"first run, the workspace full":  {2048, 2048, 0, 2, false, 0}, // its own limit holds the first run; the host verdict decides
		"second run, room for one":       {2048, 1024, 1, 2, false, 0},
		"second run, one MiB short":      {2048, 1025, 1, 2, true, 1024},
		"third run, used over the limit": {2048, 4000, 2, 2, true, 1024},
		"limit not known":                {0, 4000, 2, 2, false, 0},
		// an own max_runs above the memory's default: each run's share of the limit, never more than one run's memory
		"own max_runs 4 in 512 MiB, room":  {512, 300, 1, 4, false, 0},
		"own max_runs 4 in 512 MiB, short": {512, 400, 1, 4, true, 128},
		"own max_runs 8 in 16 GiB":         {16384, 15000, 1, 8, false, 0},
		"own max_runs 8 in 16 GiB, short":  {16384, 15500, 1, 8, true, 1024},
		"runs not known":                   {2048, 1025, 1, 0, true, 1024},
	} {
		d := workspaceVerdict(c.limit, c.used, c.inWS, c.runs)
		if (d != nil) != c.refuse {
			t.Errorf("%s: %+v", name, d)
			continue
		}
		if d != nil && (d.Memory != reasontext.MemoryWorkspace || d.Own != c.limit || d.Count != c.inWS || d.FreeMiB != max(c.limit-c.used, 0) || d.NeedMiB != c.need) {
			t.Errorf("%s: %+v (want need %d)", name, d, c.need)
		}
	}
}

func TestAnOwnMaxRunsAboveTheMemorysDefaultStillLetsItsRunsStart(t *testing.T) {
	r := memRig(t, "512", 4, func() (HostMemory, error) { return HostMemory{AvailableMiB: 8192}, nil })
	r.d.StatsMemBytes = 200 << 20
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	c2 := startHeld(t, r, sp, "sub2") // 312 MiB free, a run's share of 512 MiB over 4 is 128
	finish(t, c1)
	finish(t, c2)
}

// memRig is a running workspace whose template has memMiB and maxRuns (0: not said), and whose host reads as host (nil reader: no gate).
func memRig(t *testing.T, memMiB string, maxRuns int, host func() (HostMemory, error)) *execRig {
	t.Helper()
	tree := goodTree()
	return newExecRig(t, func(c *Config) {
		lim := `"limits":{"cpus":2,"memory_mib":` + memMiB + `,"pids":1024,"disk_gib":20`
		if maxRuns > 0 {
			lim += `,"max_runs":` + strconv.Itoa(maxRuns)
		}
		ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"claude-ws":{"version":1,"image":"` + image + `","harnesses":["claudecode"],` + lim + `},"toolchain":{"source":"image"},"apps":{"claude_cli":true,"agent":true,"volume":"` + digestOf(t, tree) + `"}}}}`))
		if err != nil {
			t.Fatalf("templates: %v", err)
		}
		c.Templates = ts
		c.AppsFS = func(string) fs.FS { return tree }
		c.HostMemoryRead = host
	})
}

func refusedMemory(t *testing.T, err error) *reasontext.Detail {
	t.Helper()
	var sr runner.StartRefusal
	if err == nil || !asRefusal(err, &sr) || sr.StartRefusedWord() != workspace.ReasonMemoryLow {
		t.Fatalf("want a workspace_memory_low refusal, got %v", err)
	}
	dt, ok := err.(interface{ StartRefusedDetail() *reasontext.Detail })
	if !ok || dt.StartRefusedDetail() == nil {
		t.Fatalf("the refusal carries no numbers: %v", err)
	}
	return dt.StartRefusedDetail()
}

func TestARunIsRefusedWhenTheHostHasNotOneRunsMemoryFreeAndNothingIsExeced(t *testing.T) {
	free := int64(614)
	r := memRig(t, "4096", 4, func() (HostMemory, error) { return HostMemory{AvailableMiB: free}, nil })
	sp := r.spawner(t)
	before := len(r.execBodies())
	_, err := sp.Start(r.spec())
	d := refusedMemory(t, err)
	if d.Memory != reasontext.MemoryHost || d.FreeMiB != 614 || d.Count != 0 {
		t.Errorf("detail %+v", d)
	}
	if got := runner.StartRefusalTextDetail(workspace.ReasonMemoryLow, 0, d); !strings.Contains(got, "the server has 0.6 GB of memory free, and a run needs 1 GB") {
		t.Errorf("sentence %q", got)
	}
	if n := len(r.execBodies()); n != before {
		t.Errorf("a refused run created an exec (%d before, %d after)", before, n)
	}
	if got := r.p.RunsOf(wsA); got != 0 {
		t.Errorf("a refused run kept its slot: %d", got)
	}
	free = 4096 // memory is free again: the same run starts, nothing was queued
	finish(t, startHeld(t, r, sp, "sub"))
}

func TestTheHostRefusalCountsTheAgentsAtWorkOnTheHost(t *testing.T) {
	free := int64(8192)
	r := memRig(t, "4096", 4, func() (HostMemory, error) { return HostMemory{AvailableMiB: free}, nil })
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	c2 := startHeld(t, r, sp, "sub2")
	free = 500
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub3")
	_, err := sp.Start(s)
	if d := refusedMemory(t, err); d.Count != 2 {
		t.Errorf("%d agents at work in the refusal, want the 2 others", d.Count)
	}
	finish(t, c1)
	finish(t, c2)
}

func TestAHostWhoseMemoryCannotBeReadLetsTheRunStart(t *testing.T) {
	r := memRig(t, "4096", 4, func() (HostMemory, error) { return HostMemory{}, errors.New("no /proc here") })
	finish(t, startHeld(t, r, r.spawner(t), "sub"))
}

func TestASecondRunIsRefusedWhenTheWorkspacesOwnMemoryHasNoRoomForIt(t *testing.T) {
	r := memRig(t, "2048", 0, func() (HostMemory, error) { return HostMemory{AvailableMiB: 8192}, nil })
	r.d.StatsMemBytes = 1500 << 20
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub") // the first run: the workspace's own limit holds it, its use is not asked
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub2")
	_, err := sp.Start(s)
	d := refusedMemory(t, err)
	if d.Memory != reasontext.MemoryWorkspace || d.Own != 2048 || d.FreeMiB != 548 || d.NeedMiB != 1024 || d.Count != 1 {
		t.Errorf("detail %+v", d)
	}
	if got := r.p.RunsOf(wsA); got != 1 {
		t.Errorf("the refused run kept a slot: %d", got)
	}
	r.d.StatsMemBytes = 900 << 20 // the first run gave memory back
	c2 := startHeld(t, r, sp, "sub2")
	finish(t, c1)
	finish(t, c2)
}

func TestAWorkspaceWhoseUseCannotBeReadLetsTheSecondRunStart(t *testing.T) {
	r := memRig(t, "2048", 4, func() (HostMemory, error) { return HostMemory{AvailableMiB: 8192}, nil })
	r.d.StatsMemBytes = 2000 << 20
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	r.d.StatsStatus = 500
	c2 := startHeld(t, r, sp, "sub2")
	finish(t, c1)
	finish(t, c2)
}

func TestWithoutAHostReaderTheGateIsOff(t *testing.T) {
	r := memRig(t, "2048", 4, nil)
	r.d.StatsMemBytes = 4000 << 20
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	c2 := startHeld(t, r, sp, "sub2")
	finish(t, c1)
	finish(t, c2)
}

func TestTheDefaultAgentsAtOnceOfAWorkspaceFollowItsMemory(t *testing.T) {
	r := memRig(t, "2048", 0, nil)
	sp := r.spawner(t)
	c1 := startHeld(t, r, sp, "sub")
	c2 := startHeld(t, r, sp, "sub2")
	s := r.spec()
	s.Dir = filepath.Join(r.dir, string(wsA), "work", "sub3")
	_, err := sp.Start(s)
	var lim runner.StartRefusalLimit
	if err == nil || !asLimit(err, &lim) || lim.StartRefusedLimit() != 2 {
		t.Errorf("a third run in a 2 GB workspace without max_runs: %v (want workspace_runs_full with the limit 2)", err)
	}
	finish(t, c1)
	finish(t, c2)
	ctx := context.Background()
	if n, err := r.p.runsLimit(ctx, wsA); err != nil || n != 2 {
		t.Errorf("runsLimit %d %v", n, err)
	}
}

func TestRoomOfTellsTheWorkspacesMemoryAndAgentsAtOnceForTheCatalog(t *testing.T) {
	r := memRig(t, "2048", 0, nil)
	ctx := context.Background()
	if mem, runs, ok := r.p.RoomOf(ctx, wsA); !ok || mem != 2048 || runs != 2 {
		t.Errorf("RoomOf = %d %d %v, want 2048 2 true", mem, runs, ok)
	}
	if _, _, ok := r.p.RoomOf(ctx, workspace.ID("ws_"+strings.Repeat("a", 26))); ok {
		t.Error("a workspace the registry does not know has a room")
	}
	r2 := memRig(t, "2048", 3, nil)
	if mem, runs, ok := r2.p.RoomOf(ctx, wsA); !ok || mem != 2048 || runs != 3 {
		t.Errorf("with max_runs 3: %d %d %v", mem, runs, ok)
	}
}
