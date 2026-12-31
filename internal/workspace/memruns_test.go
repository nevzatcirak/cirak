package workspace

import "testing"

// MEMORY-GATE (D224 (2), task #2774): the default of "agents at once" follows the workspace's memory, one agent per RunMemoryMiB, never above DefaultMaxRuns; an own max_runs stays.
func TestTheDefaultAgentsAtOnceFollowTheWorkspacesMemory(t *testing.T) {
	if RunMemoryMiB != 1024 {
		t.Fatalf("RunMemoryMiB %d, want 1024", RunMemoryMiB)
	}
	for mem, want := range map[int]int{512: 1, 1024: 1, 1536: 1, 2047: 1, 2048: 2, 3072: 3, 4096: 4, 8192: 4, 0: DefaultMaxRuns, -5: DefaultMaxRuns} {
		if got := RunsFor(mem); got != want {
			t.Errorf("RunsFor(%d) = %d, want %d", mem, got, want)
		}
	}
	if got := (Template{MemoryMiB: 2048}).RunsLimit(); got != 2 {
		t.Errorf("a 2 GB template without max_runs: %d agents at once, want 2", got)
	}
	if got := (Template{MemoryMiB: 2048, MaxRuns: 4}).RunsLimit(); got != 4 {
		t.Errorf("an own max_runs of 4 on a 2 GB template became %d", got)
	}
	if got := (Template{MemoryMiB: 8192}).RunsLimitFor(1024); got != 1 {
		t.Errorf("a project's 1 GB under an 8 GB template: %d agents at once, want 1 (the memory the workspace has counts)", got)
	}
	if got := (Template{MemoryMiB: 1024, MaxRuns: 3}).RunsLimitFor(1024); got != 3 {
		t.Errorf("an own max_runs is not the memory's: %d", got)
	}
}
