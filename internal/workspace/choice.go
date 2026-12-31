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
// else the template's own, and the runs the workspace would get today. An own value the template no longer allows (over its max_*, or negative) is no ceiling: that field alone is the
// template's own (FIX-2865, D's P2-1 in #2880), so the person's other values, a lower CPU ceiling say, stay the ceiling.
func (t Template) Ceiling(own Limits, runs int) (Limits, int) {
	c, bound := TemplateLimits(t), t.Ceilings()
	for _, f := range []struct {
		want, max int
		dst       *int
	}{{own.MemoryMiB, bound.MemoryMiB, &c.MemoryMiB}, {own.CPUs, bound.CPUs, &c.CPUs}, {own.PIDs, bound.PIDs, &c.PIDs}, {own.DiskGiB, bound.DiskGiB, &c.DiskGiB}} {
		if f.want > 0 && f.want <= f.max {
			*f.dst = f.want
		}
	}
	if runs < 1 {
		runs = t.RunsLimitFor(c.MemoryMiB)
	}
	return c, runs
}

// OverCeiling is the refusal of a choice over its ceiling: the field (memory_mib, cpus, disk_gib or agents), what was asked and the ceiling. Only the person raises a ceiling, in the
// console. MemoryMiB is set for agents over what the chosen memory lets work at once (FIX-2865): the ceiling is then that number, and more memory raises it.
type OverCeiling struct {
	Field         string
	Want, Ceiling int
	MemoryMiB     int
}

func (e *OverCeiling) Error() string {
	if e.MemoryMiB > 0 {
		return e.Field + " " + strconv.Itoa(e.Want) + " is more than a workspace of " + strconv.Itoa(e.MemoryMiB) + " MiB lets work at once (" + strconv.Itoa(e.Ceiling) + ")"
	}
	return e.Field + " " + strconv.Itoa(e.Want) + " is over the project's ceiling of " + strconv.Itoa(e.Ceiling)
}

// Sized is what a new workspace of the template is given for the choice c in a project with own values own and own max_runs runs: the limits within the ceiling, and the agents that
// will really work at once in it (FIX-2865, D's P2-2 in #2880), counted as the runtime counts them: the project's max_runs, else the template's, else one agent per RunMemoryMiB of the
// workspace's memory (RunsLimitFor). Chosen agents above that are refused with the memory named; no agents chosen is that number.
func (t Template) Sized(own Limits, runs int, c Choice) (Limits, int, error) {
	ceil, ceilRuns := t.Ceiling(own, runs)
	lim, n, err := c.Within(ceil, ceilRuns)
	if err != nil {
		return Limits{}, 0, err
	}
	at := runs
	if at < 1 {
		at = t.RunsLimitFor(lim.MemoryMiB)
	}
	switch {
	case n > at:
		return Limits{}, 0, &OverCeiling{Field: "agents", Want: n, Ceiling: at, MemoryMiB: lim.MemoryMiB}
	case n == 0:
		n = at
	}
	return lim, n, nil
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
