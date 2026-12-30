package machine

// NODE-N3 (ADR-042 A2 section 4): what a machine reports, as a closed frame. STUBS: the tests come first.

// Share is the owner's ceiling on a machine (ADR-042 section 8).
type Share struct {
	Memory      uint64 `json:"memory,omitempty"`
	Cores       int    `json:"cores,omitempty"`
	Disk        uint64 `json:"disk,omitempty"`
	Workspaces  int    `json:"workspaces,omitempty"`
	OnlyOnMains bool   `json:"only_on_mains,omitempty"`
}

// Load is the report of a machine: numbers and words of a closed set, nothing else.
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

func (l *Load) valid() bool { return true }

func (l Load) clamped() Load { return l }
