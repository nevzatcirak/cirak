package workspace

import (
	"errors"
	"testing"
)

// RESOURCES-BY-JOB (task #2781, D227): the project's own values are the ceiling of one workspace, else what the template gives today; Chat's choice is each field at most its ceiling,
// and a field it leaves out is the ceiling (= what a workspace got before).

func choiceTemplate() Template {
	return Template{MemoryMiB: 2048, CPUs: 1, PIDs: 512, DiskGiB: 10, MaxMemoryMiB: 16 << 10, MaxCPUs: 8, MaxPIDs: 4096, MaxDiskGiB: 100}
}

func TestTheCeilingIsTheProjectsOwnValueElseTheTemplatesToday(t *testing.T) {
	tpl := choiceTemplate()
	c, runs := tpl.Ceiling(Limits{MemoryMiB: 8192, CPUs: 4}, 0)
	if c != (Limits{MemoryMiB: 8192, CPUs: 4, PIDs: 512, DiskGiB: 10}) || runs != tpl.RunsLimitFor(8192) {
		t.Errorf("%+v %d", c, runs)
	}
	if c, runs := tpl.Ceiling(Limits{}, 3); c != TemplateLimits(tpl) || runs != 3 {
		t.Errorf("no own values: %+v %d", c, runs)
	}
	if c, _ := tpl.Ceiling(Limits{MemoryMiB: 64 << 10}, 0); c != TemplateLimits(tpl) { // own values the template no longer allows are not a ceiling: today's own
		t.Errorf("an own value over the template: %+v", c)
	}
}

func TestAChoiceIsWithinItsCeilingFieldByField(t *testing.T) {
	ceil := Limits{MemoryMiB: 8192, CPUs: 4, PIDs: 512, DiskGiB: 20}
	got, runs, err := Choice{MemoryMiB: 4096, Agents: 2}.Within(ceil, 4)
	if err != nil || got != (Limits{MemoryMiB: 4096, CPUs: 4, PIDs: 512, DiskGiB: 20}) || runs != 2 {
		t.Errorf("%+v %d %v", got, runs, err)
	}
	if got, runs, err := (Choice{}).Within(ceil, 4); err != nil || got != ceil || runs != 0 {
		t.Errorf("no choice: %+v %d %v", got, runs, err)
	}
	if got, runs, err := (Choice{CPUs: 1, DiskGiB: 1, Agents: 1}).Within(ceil, 4); err != nil || got.CPUs != 1 || got.DiskGiB != 1 || runs != 1 { // the smallest choice is one
		t.Errorf("ones: %+v %d %v", got, runs, err)
	}
	if got, _, err := (Choice{MemoryMiB: 8192, CPUs: 4, DiskGiB: 20}).Within(ceil, 4); err != nil || got != ceil {
		t.Errorf("at the ceiling: %+v %v", got, err)
	}
	for c, want := range map[Choice]OverCeiling{
		{MemoryMiB: 8193}: {Field: "memory_mib", Want: 8193, Ceiling: 8192}, {CPUs: 5}: {Field: "cpus", Want: 5, Ceiling: 4},
		{DiskGiB: 21}: {Field: "disk_gib", Want: 21, Ceiling: 20}, {Agents: 5}: {Field: "agents", Want: 5, Ceiling: 4},
	} {
		_, _, err := c.Within(ceil, 4)
		var oc *OverCeiling
		if !errors.As(err, &oc) || *oc != want {
			t.Errorf("%+v: %v, want %+v", c, err, want)
		}
	}
	if _, _, err := (Choice{CPUs: -1}).Within(ceil, 4); err == nil {
		t.Error("a negative choice is accepted")
	}
}
