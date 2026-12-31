package mcp

import (
	"context"
	"fmt"
)

// RESOURCES-BY-JOB (task #2781, D227): Chat chooses a new workspace's memory, CPUs, agents and disk at once, by the job, inside the project's ceiling. The ceiling is the person's (the
// console, the second yes): nothing here raises it.

// Resources is create_session's resources: each field optional (0: not chosen, the project's value), each in the code's bounds; the Bridge checks them again against the ceiling.
type Resources struct {
	MemoryMiB int `json:"memory_mib,omitempty" jsonschema:"memory in MiB, 512 to 32768: 2048 for text and docs, 4096 for a normal build, 8192 for a big build with a browser or several agents"`
	CPUs      int `json:"cpus,omitempty" jsonschema:"whole CPUs, 1 to 8: 1 for text and docs, 2 for a normal build, 4 for a big build or several agents"`
	Agents    int `json:"agents,omitempty" jsonschema:"agents that may work at once in the workspace, 1 to 16: 1 for one task, 2 for a build and its tests, 4 for 2+2 or more; at most one per 1024 MiB of its memory_mib unless the project or template sets max_runs"`
	DiskGiB   int `json:"disk_gib,omitempty" jsonschema:"disk in GiB, 1 to 200: enough for the repository, its dependencies and build outputs"`
}

// The code's bounds of a choice (a template and a project's ceiling are lower or equal).
const (
	minResMemoryMiB, maxResMemoryMiB = 512, 32 << 10
	maxResCPUs, maxResAgents         = 8, 16
	maxResDiskGiB                    = 200
)

// IsZero is whether nothing was chosen.
func (r Resources) IsZero() bool { return r == Resources{} }

// validResources is true for a choice with at least one field and every field 0 or in its bounds.
func validResources(r Resources) bool {
	in := func(v, lo, hi int) bool { return v == 0 || v >= lo && v <= hi }
	return !r.IsZero() && in(r.MemoryMiB, minResMemoryMiB, maxResMemoryMiB) && in(r.CPUs, 1, maxResCPUs) && in(r.Agents, 1, maxResAgents) && in(r.DiskGiB, 1, maxResDiskGiB)
}

type resourcesKey struct{}

// WithResources carries create_session's choice to the workspace source (as WithAgentTitle carries the title): the source applies it only to a workspace it makes now.
func WithResources(ctx context.Context, r Resources) context.Context {
	return context.WithValue(ctx, resourcesKey{}, r)
}

// ResourcesOf is the choice WithResources carried; false when there is none.
func ResourcesOf(ctx context.Context) (Resources, bool) {
	r, ok := ctx.Value(resourcesKey{}).(Resources)
	return r, ok && !r.IsZero()
}

// ResourcesInfo is what the workspace has, in the answer: memory, CPUs, agents at once and disk, and where they come from: `chosen` (this choice, or the one it was made with),
// `project` (the project's own values) or `template` (the template's, the project has none).
type ResourcesInfo struct {
	MemoryMiB int    `json:"memory_mib"`
	CPUs      int    `json:"cpus"`
	Agents    int    `json:"agents"`
	DiskGiB   int    `json:"disk_gib"`
	From      string `json:"from"`
}

var resourcesFrom = map[string]bool{"chosen": true, "project": true, "template": true}

// resourcesInfoOf is the answer's object, only for numbers in the code's bounds and a closed word: a source can put nothing else in front of Chat.
func resourcesInfoOf(r Resources, from string) *ResourcesInfo {
	if !resourcesFrom[from] || r.MemoryMiB < 1 || r.MemoryMiB > maxResMemoryMiB || r.CPUs < 1 || r.CPUs > maxResCPUs || r.Agents < 1 || r.Agents > maxResAgents || r.DiskGiB < 1 || r.DiskGiB > maxResDiskGiB {
		return nil
	}
	return &ResourcesInfo{MemoryMiB: r.MemoryMiB, CPUs: r.CPUs, Agents: r.Agents, DiskGiB: r.DiskGiB, From: from}
}

// resourcesKeptNote is the closed sentence of a choice given for a workspace that exists: it keeps its own.
const resourcesKeptNote = "The workspace already exists: it keeps its resources (resources applies only to a workspace made now)."

// RunMemoryMiB is the memory one agent is counted with when neither the project nor the template sets max_runs: workspace.RunMemoryMiB (the Bridge's test holds them equal; mcp
// does not import the workspace package).
const RunMemoryMiB = 1024

// ReasonOverCeiling is the closed word of a choice over the project's ceiling: only the person raises a ceiling, in the console.
const ReasonOverCeiling = "workspace_over_ceiling"

// Over is the field, the value asked and the ceiling of a workspace_over_ceiling refusal; MemoryMiB is set when the agents asked are more than the memory chosen lets work at once
// (FIX-2865): the ceiling is then that number, and more memory, not the console, raises it.
type Over struct {
	Field         string
	Want, Ceiling int
	MemoryMiB     int
}

var overFields = map[string]int{"memory_mib": maxResMemoryMiB, "cpus": maxResCPUs, "agents": maxResAgents, "disk_gib": maxResDiskGiB}

// overCeilingSentence is the closed sentence of workspace_over_ceiling, or "" when the numbers are no such refusal (a field that is not closed, a value not over its ceiling, a number
// out of the code's bounds).
func overCeilingSentence(o *Over) string {
	if o == nil {
		return ""
	}
	max := overFields[o.Field] // 0 for a field that is not closed: no value passes it
	if o.Ceiling < 1 || o.Want <= o.Ceiling || o.Want > max {
		return ""
	}
	if o.MemoryMiB != 0 {
		if o.Field != "agents" || o.MemoryMiB < minResMemoryMiB || o.MemoryMiB > maxResMemoryMiB {
			return ""
		}
		return fmt.Sprintf("%s: agents %d is more than a workspace of memory_mib %d lets work at once (one agent per %d MiB); ask for at most %d agents, or for more memory_mib", ReasonOverCeiling, o.Want, o.MemoryMiB, RunMemoryMiB, o.Ceiling)
	}
	return fmt.Sprintf("%s: %s %d is over this project's ceiling of %d; ask for at most %d, or the person raises the ceiling in the Cirak console, on the project's page (Limits)", ReasonOverCeiling, o.Field, o.Want, o.Ceiling, o.Ceiling)
}
