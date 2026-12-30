package machine

import (
	"sort"
	"strings"
)

// NODE-N3 (ADR-042 A2 section 4, slice N6): placement. The rules of the record as one function of the machines' reports: first the limits (a machine that fails one is out; the word is the first that
// fails), then the order (the project's copy, the most room, the name). It decides only where a NEW workspace goes: nothing here moves or stops what runs. It is off until it is switched on, and it only
// ever offers a machine of the person's own (a machine somebody else shares takes no agent: ADR-044, D186), and no frame it uses carries a login (D185).

// The closed reasons a machine is out, in the order they are asked. (ADR-042 names `left`, `removed` and `suspended` too: no such state exists yet.)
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

const (
	busyHigh   = 0.80 // busy at this or more for busySamplesOn samples in a row (45 seconds)
	busyLow    = 0.60 // free again at this or less for busySamplesOff samples in a row
	eps        = 1e-9 // the difference of two fractions is not exact: 0.85 - 0.05 is 0.80
	busyOn     = 3
	busyOff    = 4
	retryShort = 60  // seconds: a machine is busy or has not reported yet
	retryLong  = 300 // seconds: the rest
)

// PlaceRequest is what a new workspace asks of a machine.
type PlaceRequest struct {
	Owner      string                    // the person the workspace is for: only that person's machines are offered. Empty is nobody: every machine is not_allowed
	MemoryNeed uint64                    // bytes the new workspace's limit asks for
	DiskNeed   uint64                    // bytes
	Arch       string                    // "amd64" or "arm64" when the project's image has one digest only; empty: either
	Only       []string                  // the machines the project allows; empty: every machine of the owner
	HasCopy    func(machine string) bool // the machine already holds the project's repository copy
}

// MachineWhy is one machine's reason, as a closed word and a sentence of closed words.
type MachineWhy struct{ Machine, Reason, Sentence string }

// PlaceResult is the answer: a machine, or Off (placement is not switched on: the caller does what it did before), or a wait with a reason for every machine.
type PlaceResult struct {
	Machine     string
	Off         bool
	Waiting     bool
	Why         []MachineWhy
	RetryAfterS int
}

// busyTrack is the hysteresis of "busy": the computer's use minus the agents' own, at 0.80 or more for three samples in a row, free again at 0.60 or less for four.
type busyTrack struct {
	busy   bool
	hi, lo int
}

func (b *busyTrack) observe(cpuUsed, agentsCPU float64) bool {
	person := cpuUsed - agentsCPU
	// (agents above the whole are a lie and make it negative: that is below both lines and counts as free)
	if !b.busy {
		if person >= busyHigh-eps {
			if b.hi++; b.hi >= busyOn {
				b.busy, b.hi, b.lo = true, 0, 0
			}
		} else {
			b.hi = 0
		}
		return b.busy
	}
	if person <= busyLow+eps {
		if b.lo++; b.lo >= busyOff {
			b.busy, b.hi, b.lo = false, 0, 0
		}
	} else {
		b.lo = 0
	}
	return b.busy
}

// SetPlacement switches placement on or off; it is off until it is switched on.
func (h *Hub) SetPlacement(on bool) {
	h.mu.Lock()
	h.placement = on
	h.mu.Unlock()
}

// Load is the last report of a connected machine, clamped. The report ends with its session.
func (h *Hub) Load(machine string) (Load, bool) {
	s := h.session(machine)
	if s == nil {
		return Load{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.load == nil {
		return Load{}, false
	}
	return *s.load, true
}

func (h *Hub) isBusy(machine string) bool {
	s := h.session(machine)
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy.busy
}

// observeLoad keeps a report: only the clamped one, and the busy count goes on with it.
func (s *session) observeLoad(l Load) {
	c := l.clamped()
	s.mu.Lock()
	s.load = &c
	s.busy.observe(c.CPUUsed, c.AgentsCPU)
	s.mu.Unlock()
}

// placeEntries is the machines the hub knows, with their owner (a static registry's machines are the fixed owner's).
func (h *Hub) placeEntries() []Entry {
	switch r := h.reg.(type) {
	case *FileRegistry:
		r.mu.RLock()
		defer r.mu.RUnlock()
		return append([]Entry(nil), r.entries...)
	case StaticRegistry:
		var out []Entry
		for id := range r {
			out = append(out, Entry{ID: id, Name: id})
		}
		return out
	}
	return nil
}

var whySentence = map[string]string{
	WhyAway:         "%s is away",
	WhyNoReport:     "%s has not reported yet",
	WhyNotAllowed:   "%s is not for this",
	WhyPaused:       "%s is not taking new work",
	WhyDocker:       "%s has no working Docker",
	WhyArch:         "%s cannot run this image",
	WhyNoRoomMemory: "%s has no room for memory",
	WhyNoRoomDisk:   "%s has no room on disk",
	WhyShareFull:    "%s has used all it was given",
	WhyBusy:         "%s is busy",
}

// reasonFor is the first limit that fails for a machine, or "" when it fits.
func (h *Hub) reasonFor(e Entry, req PlaceRequest) (string, uint64) {
	if req.Owner == "" { // an absent person is nobody: the zero value is not the fixed owner (FIX-2608, R2608-A P2-1; as access.PersonFrom)
		return WhyNotAllowed, 0
	}
	s := h.session(e.ID)
	if s == nil {
		return WhyAway, 0
	}
	s.mu.Lock()
	var l Load
	has := s.load != nil
	if has {
		l = *s.load
	}
	busy := s.busy.busy
	s.mu.Unlock()
	if !has {
		return WhyNoReport, 0
	}
	if e.Owner != ownerStored(req.Owner) || (len(req.Only) > 0 && !contains(req.Only, e.ID)) {
		return WhyNotAllowed, 0
	}
	sh := Share{}
	if l.Share != nil {
		sh = *l.Share
	}
	if l.Accept == "never" || (l.Accept == "idle" && l.AgentsRunning > 0) || (sh.OnlyOnMains && l.Power == "battery") {
		return WhyPaused, 0
	}
	if l.Docker != "ok" {
		return WhyDocker, 0
	}
	if req.Arch != "" && req.Arch != l.Arch {
		return WhyArch, 0
	}
	room := l.MemoryAvailable
	if sh.Memory > 0 {
		left := uint64(0)
		if sh.Memory > l.AgentsMemory {
			left = sh.Memory - l.AgentsMemory
		}
		room = clampU(room, left)
	}
	if req.MemoryNeed > room {
		return WhyNoRoomMemory, room
	}
	disk := l.DiskFree
	if sh.Disk > 0 {
		disk = clampU(disk, sh.Disk)
	}
	if req.DiskNeed > disk {
		return WhyNoRoomDisk, room
	}
	if sh.Workspaces > 0 && l.AgentsRunning >= sh.Workspaces {
		return WhyShareFull, room
	}
	if busy {
		return WhyBusy, room
	}
	return "", room
}

func contains(set []string, s string) bool {
	for _, x := range set {
		if x == s {
			return true
		}
	}
	return false
}

// Place chooses a machine for a NEW workspace. It never holds the call and keeps nothing: the answer is a machine, or Off, or a wait with a plain reason for each machine and when to ask again.
func (h *Hub) Place(req PlaceRequest) PlaceResult {
	h.mu.Lock()
	on := h.placement
	h.mu.Unlock()
	if !on {
		return PlaceResult{Off: true}
	}
	entries := h.placeEntries()
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	type fit struct {
		id   string
		copy bool
		room uint64
	}
	var fits []fit
	res := PlaceResult{Waiting: true, RetryAfterS: retryLong}
	for _, e := range entries {
		why, room := h.reasonFor(e, req)
		if why == "" {
			fits = append(fits, fit{e.ID, req.HasCopy != nil && req.HasCopy(e.ID), room})
			continue
		}
		name := e.Name
		if name == "" {
			name = e.ID
		}
		res.Why = append(res.Why, MachineWhy{Machine: e.ID, Reason: why, Sentence: strings.Replace(whySentence[why], "%s", name, 1)})
		if why == WhyBusy || why == WhyNoReport {
			res.RetryAfterS = retryShort
		}
	}
	if len(fits) == 0 {
		return res
	}
	sort.SliceStable(fits, func(i, j int) bool {
		a, b := fits[i], fits[j]
		if a.copy != b.copy {
			return a.copy
		}
		if a.room != b.room {
			return a.room > b.room
		}
		return a.id < b.id
	})
	return PlaceResult{Machine: fits[0].id}
}
