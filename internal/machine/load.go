package machine

import "math"

// NODE-N3 (ADR-042 A2 section 4, N4's frame): what a machine reports, as a closed frame. Numbers and words of a closed set and nothing else: no process list, no host name, no path, and no login (D185): a
// field added here is a decision, and a test pins the set. The server clamps every number and keeps only the clamped report; a machine's lie only changes the placement on that machine.

const (
	maxBytes     = 1 << 50 // a petabyte: more is not a report
	maxCores     = 1024
	maxWorkspace = 1000
)

// Share is the owner's ceiling on a machine (ADR-042 section 8).
type Share struct {
	Memory      uint64 `json:"memory,omitempty"`
	Cores       int    `json:"cores,omitempty"`
	Disk        uint64 `json:"disk,omitempty"`
	Workspaces  int    `json:"workspaces,omitempty"`
	OnlyOnMains bool   `json:"only_on_mains,omitempty"`
}

// Load is the report of a machine.
type Load struct {
	MemoryTotal     uint64  `json:"memory_total"`
	MemoryAvailable uint64  `json:"memory_available"`
	CPUCores        int     `json:"cpu_cores"`
	CPUUsed         float64 `json:"cpu_used"`
	AgentsCPU       float64 `json:"agents_cpu"`
	AgentsMemory    uint64  `json:"agents_memory"`
	DiskFree        uint64  `json:"disk_free"`
	Arch            string  `json:"arch"`
	AgentsRunning   int     `json:"agents_running"`
	Docker          string  `json:"docker"`
	Power           string  `json:"power"`
	Accept          string  `json:"accept"`
	Share           *Share  `json:"share,omitempty"`
}

func oneOf(s string, set ...string) bool {
	for _, x := range set {
		if s == x {
			return true
		}
	}
	return false
}

// valid is the closed words: an arch, a Docker state, a power state and an accept choice outside their sets make the frame one outside the set.
func (l *Load) valid() bool {
	return oneOf(l.Arch, "amd64", "arm64") && oneOf(l.Docker, "ok", "rootful_refused", "down") && oneOf(l.Power, "mains", "battery", "unknown") && oneOf(l.Accept, "always", "idle", "never")
}

func clampU(v, max uint64) uint64 {
	if v > max {
		return max
	}
	return v
}

func clampI(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampF(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// clamped is the report with every number brought into range: a size is at most what the computer has, a fraction is within 0..1, a count is bounded. The receiver is not changed.
func (l Load) clamped() Load {
	c := l
	c.MemoryTotal = clampU(l.MemoryTotal, maxBytes)
	c.MemoryAvailable = clampU(l.MemoryAvailable, c.MemoryTotal)
	c.AgentsMemory = clampU(l.AgentsMemory, c.MemoryTotal)
	c.CPUCores = clampI(l.CPUCores, 1, maxCores)
	c.CPUUsed = clampF(l.CPUUsed)
	c.AgentsCPU = clampF(l.AgentsCPU)
	c.DiskFree = clampU(l.DiskFree, maxBytes)
	c.AgentsRunning = clampI(l.AgentsRunning, 0, maxWorkspace)
	if l.Share != nil {
		s := *l.Share
		s.Memory = clampU(s.Memory, c.MemoryTotal)
		s.Cores = clampI(s.Cores, 0, c.CPUCores)
		s.Disk = clampU(s.Disk, maxBytes)
		s.Workspaces = clampI(s.Workspaces, 0, maxWorkspace)
		c.Share = &s
	}
	return c
}
