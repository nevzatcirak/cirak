package workspace

import (
	"errors"
	"testing"
)

// FIX-2865 (D's P2-1 in #2880): one own value the template no longer allows falls back alone; the person's other values stay the ceiling, so a lower CPU ceiling is never lost.
func TestTheCeilingFallsBackFieldByField(t *testing.T) {
	tpl := Template{MemoryMiB: 2048, CPUs: 2, PIDs: 512, DiskGiB: 10, MaxMemoryMiB: 4096}
	c, runs := tpl.Ceiling(Limits{CPUs: 1, MemoryMiB: 8192}, 0)
	if c != (Limits{MemoryMiB: 2048, CPUs: 1, PIDs: 512, DiskGiB: 10}) || runs != tpl.RunsLimitFor(2048) {
		t.Fatalf("mixed own values: %+v %d", c, runs)
	}
	var oc *OverCeiling
	if _, _, err := (Choice{CPUs: 2}).Within(c, runs); !errors.As(err, &oc) || *oc != (OverCeiling{Field: "cpus", Want: 2, Ceiling: 1}) {
		t.Errorf("two CPUs under the person's one: %v", err)
	}
	if c, _ := tpl.Ceiling(Limits{CPUs: -1, DiskGiB: 20, PIDs: 300}, 0); c != (Limits{MemoryMiB: 2048, CPUs: 2, PIDs: 300, DiskGiB: 20}) { // a negative own value is no ceiling either
		t.Errorf("negative cpus: %+v", c)
	}
}

// FIX-2865 (D's P2-2): the agents of a choice are bounded by the runs its memory gives, as the runtime will count them (runsLimit: the project's max_runs, else the template's, else
// one agent per RunMemoryMiB of the workspace's memory); a choice without agents is told what it will really have.
func TestTheAgentsOfAChoiceAreWhatItsMemoryLetsWork(t *testing.T) {
	tpl := Template{MemoryMiB: 4096, CPUs: 2, PIDs: 512, DiskGiB: 10}
	var oc *OverCeiling
	if _, _, err := tpl.Sized(Limits{}, 0, Choice{MemoryMiB: 1024, Agents: 4}); !errors.As(err, &oc) || *oc != (OverCeiling{Field: "agents", Want: 4, Ceiling: 1, MemoryMiB: 1024}) {
		t.Errorf("memory 1024 and four agents: %v", err)
	}
	for _, tc := range []struct {
		own    Limits
		runs   int
		tpl    Template
		c      Choice
		mem, n int
	}{
		{tpl: tpl, c: Choice{MemoryMiB: 1024}, mem: 1024, n: 1},
		{tpl: tpl, c: Choice{MemoryMiB: 2048, Agents: 2}, mem: 2048, n: 2},
		{tpl: tpl, c: Choice{MemoryMiB: 3072, Agents: 2}, mem: 3072, n: 2},
		{tpl: tpl, c: Choice{CPUs: 1}, mem: 4096, n: 4},
		{tpl: tpl, mem: 4096, n: 4},
		{tpl: tpl, runs: 3, c: Choice{MemoryMiB: 1024, Agents: 3}, mem: 1024, n: 3}, // the project's max_runs is what the runtime uses, whatever the memory
		{tpl: tpl, runs: 3, c: Choice{MemoryMiB: 1024}, mem: 1024, n: 3},
		{tpl: Template{MemoryMiB: 4096, CPUs: 2, MaxRuns: 4}, c: Choice{MemoryMiB: 1024, Agents: 4}, mem: 1024, n: 4}, // the template's max_runs too
	} {
		lim, n, err := tc.tpl.Sized(tc.own, tc.runs, tc.c)
		if err != nil || lim.MemoryMiB != tc.mem || n != tc.n {
			t.Errorf("%+v: %+v %d %v, want memory %d and %d agents", tc, lim, n, err, tc.mem, tc.n)
		}
	}
	if _, _, err := tpl.Sized(Limits{}, 0, Choice{MemoryMiB: 2048, Agents: 3}); !errors.As(err, &oc) || *oc != (OverCeiling{Field: "agents", Want: 3, Ceiling: 2, MemoryMiB: 2048}) {
		t.Errorf("memory 2048 and three agents: %v", err)
	}
	if _, _, err := tpl.Sized(Limits{}, 0, Choice{Agents: 5}); !errors.As(err, &oc) || *oc != (OverCeiling{Field: "agents", Want: 5, Ceiling: 4}) { // over the ceiling itself: no memory named
		t.Errorf("five agents: %v", err)
	}
	if _, _, err := tpl.Sized(Limits{}, 0, Choice{CPUs: 3}); !errors.As(err, &oc) || oc.Field != "cpus" {
		t.Errorf("three cpus: %v", err)
	}
}

// MERGE-2865 (#2954, D's surviving mutant of #2943): an own value exactly at the template's max_* is one the template allows, so it is the ceiling, field by field; one above it is not.
func TestAnOwnValueExactlyAtTheTemplatesMaxIsKept(t *testing.T) {
	tpl := Template{MemoryMiB: 2048, CPUs: 2, PIDs: 512, DiskGiB: 10, MaxMemoryMiB: 4096, MaxCPUs: 4, MaxPIDs: 1024, MaxDiskGiB: 20}
	if c, _ := tpl.Ceiling(Limits{MemoryMiB: 4096, CPUs: 4, PIDs: 1024, DiskGiB: 20}, 0); c != (Limits{MemoryMiB: 4096, CPUs: 4, PIDs: 1024, DiskGiB: 20}) {
		t.Errorf("own values at the max: %+v", c)
	}
	if c, _ := tpl.Ceiling(Limits{MemoryMiB: 4097, CPUs: 5, PIDs: 1025, DiskGiB: 21}, 0); c != (Limits{MemoryMiB: 2048, CPUs: 2, PIDs: 512, DiskGiB: 10}) {
		t.Errorf("own values one over the max: %+v", c)
	}
}
