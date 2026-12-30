package machine

// NODE-N3 (ADR-042 A2 section 4): placement. STUBS: the tests come first.

// The closed reasons a machine is out, in the order they are asked.
const (
	WhyAway         = "away"
	WhyNoReport     = "no_report"
	WhyNotAllowed   = "not_allowed"
	WhyPaused       = "paused"
	WhyDocker       = "docker"
	WhyArch         = "arch"
	WhyNoRoomMemory = "no_room_memory"
	WhyNoRoomDisk   = "no_room_disk"
	WhyShareFull    = "share_full"
	WhyBusy         = "busy"
)

// PlaceRequest is what a new workspace asks of a machine.
type PlaceRequest struct {
	Owner      string
	MemoryNeed uint64
	DiskNeed   uint64
	Arch       string
	Only       []string
	HasCopy    func(machine string) bool
}

// MachineWhy is one machine's reason, as a word and a sentence.
type MachineWhy struct{ Machine, Reason, Sentence string }

// PlaceResult is the answer: a machine, or off, or a wait with the reasons.
type PlaceResult struct {
	Machine     string
	Off         bool
	Waiting     bool
	Why         []MachineWhy
	RetryAfterS int
}

// SetPlacement switches placement on or off; it is off until it is switched on.
func (h *Hub) SetPlacement(on bool) {}

// Place chooses a machine for a new workspace.
func (h *Hub) Place(req PlaceRequest) PlaceResult { return PlaceResult{} }

// Load is the last report of a connected machine, clamped.
func (h *Hub) Load(machine string) (Load, bool) { return Load{}, false }

type busyTrack struct{ busy bool }

func (b *busyTrack) observe(cpuUsed, agentsCPU float64) bool { return false }

func (h *Hub) isBusy(machine string) bool { return false }
