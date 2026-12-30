package workspace

import (
	"errors"
	"strconv"
)

// RESOURCES-BY-JOB (task #2781, D227): what one workspace gets is chosen by Chat for the job, inside the project's CEILING. The ceiling is the project's own values (set in the console,
// the second yes), else what a workspace of the template gets today; a field Chat leaves out is the ceiling, so a workspace made without a choice is what it was before.

// Choice is what Chat chose for a new workspace: memory in MiB, whole CPUs, disk in GiB and the agents that may work at once; 0 is "not chosen". Processes are never chosen.
type Choice struct {
	MemoryMiB, CPUs, DiskGiB, Agents int
}

// IsZero is whether nothing was chosen.
func (c Choice) IsZero() bool { return c == Choice{} }

// Ceiling is the most a workspace of the template may be given in a project whose own values are own (0: not set) and own max_runs is runs: the project's values under the template,
// else the template's own, and the runs the workspace would get today. Own values the template no longer allows are no ceiling: the template's own then.
func (t Template) Ceiling(own Limits, runs int) (Limits, int) {
	c, err := t.Effective(own)
	if err != nil {
		c = TemplateLimits(t)
	}
	if runs < 1 {
		runs = t.RunsLimitFor(c.MemoryMiB)
	}
	return c, runs
}

// OverCeiling is the refusal of a choice over its ceiling: the field (memory_mib, cpus, disk_gib or agents), what was asked and the ceiling. Only the person raises a ceiling, in the
// console.
type OverCeiling struct {
	Field         string
	Want, Ceiling int
}

func (e *OverCeiling) Error() string {
	return e.Field + " " + strconv.Itoa(e.Want) + " is over the project's ceiling of " + strconv.Itoa(e.Ceiling)
}

// Within is what a workspace is given for the choice c under the ceiling ceil and ceilRuns: each chosen field, the ceiling for the others (processes always the ceiling's), and the
// chosen agents (0: not chosen, the workspace's runs are then the project's as before). A field over its ceiling is an *OverCeiling; a negative one is refused.
func (c Choice) Within(ceil Limits, ceilRuns int) (Limits, int, error) {
	out := ceil
	for _, f := range []struct {
		name      string
		want, max int
		dst       *int
	}{{"memory_mib", c.MemoryMiB, ceil.MemoryMiB, &out.MemoryMiB}, {"cpus", c.CPUs, ceil.CPUs, &out.CPUs}, {"disk_gib", c.DiskGiB, ceil.DiskGiB, &out.DiskGiB}, {"agents", c.Agents, ceilRuns, nil}} {
		switch {
		case f.want < 0:
			return Limits{}, 0, errors.New(f.name + " must be a whole number from 1")
		case f.want > f.max:
			return Limits{}, 0, &OverCeiling{Field: f.name, Want: f.want, Ceiling: f.max}
		case f.want > 0 && f.dst != nil:
			*f.dst = f.want
		}
	}
	return out, c.Agents, nil
}
