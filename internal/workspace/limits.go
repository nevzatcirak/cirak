package workspace

import (
	"errors"
	"strconv"
)

// LIMITS-1 (ADR-022 A2 section 5, D129): the limits of a workspace belong to its project. The template gives the default (its own cpus, memory_mib, pids, disk_gib) and the ceiling
// (max_cpus, max_memory_mib, max_pids, max_disk_gib in its `limits` object; without one, the bound in code); the project's own values sit between them.

// Limits are the four limits of a workspace: memory (MiB), CPUs (whole), processes and disk (GiB). In a Spec or a project's settings a zero field means "the template's own"; in a
// Record it is what the container was made with.
type Limits struct {
	MemoryMiB int
	CPUs      int
	PIDs      int
	DiskGiB   int
}

// IsZero is whether no field is set.
func (l Limits) IsZero() bool { return l == Limits{} }

// TemplateLimits are the template's own values: what a project without settings gets.
func TemplateLimits(t Template) Limits {
	return Limits{MemoryMiB: t.MemoryMiB, CPUs: t.CPUs, PIDs: t.PIDs, DiskGiB: t.DiskGiB}
}

// Ceilings are the largest values a project may set on a workspace of the template: the template's own `max_*` or, where it states none, the bound in code (8 CPUs, 32 GiB, 4096
// processes, 200 GiB).
func (t Template) Ceilings() Limits {
	c := Limits{MemoryMiB: maxMemoryMiB, CPUs: maxCPUs, PIDs: maxPIDs, DiskGiB: maxDiskGiB}
	if t.MaxMemoryMiB != 0 {
		c.MemoryMiB = t.MaxMemoryMiB
	}
	if t.MaxCPUs != 0 {
		c.CPUs = t.MaxCPUs
	}
	if t.MaxPIDs != 0 {
		c.PIDs = t.MaxPIDs
	}
	if t.MaxDiskGiB != 0 {
		c.DiskGiB = t.MaxDiskGiB
	}
	return c
}

// Effective is the limits a workspace of the template gets when a project asks for want: a zero field is the template's own value, a negative field or one over the template's ceiling
// is refused with a sentence that names the field, the value and the ceiling (never a path or another project's value).
func (t Template) Effective(want Limits) (Limits, error) {
	own, ceil := TemplateLimits(t), t.Ceilings()
	out := own
	for _, f := range []struct {
		name      string
		want      int
		dst       *int
		ceiling   int
		unitLabel string
	}{
		{"memory", want.MemoryMiB, &out.MemoryMiB, ceil.MemoryMiB, " MiB"},
		{"cpus", want.CPUs, &out.CPUs, ceil.CPUs, ""},
		{"pids", want.PIDs, &out.PIDs, ceil.PIDs, ""},
		{"disk", want.DiskGiB, &out.DiskGiB, ceil.DiskGiB, " GiB"},
	} {
		switch {
		case f.want < 0:
			return Limits{}, errors.New(f.name + " must be a whole number from 1")
		case f.want > f.ceiling:
			return Limits{}, errors.New(f.name + " " + strconv.Itoa(f.want) + f.unitLabel + " is over the template's ceiling of " + strconv.Itoa(f.ceiling) + f.unitLabel)
		case f.want > 0:
			*f.dst = f.want
		}
	}
	return out, nil
}
