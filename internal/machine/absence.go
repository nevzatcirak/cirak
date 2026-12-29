package machine

import (
	"errors"
	"time"
)

// ErrAbsenceChoice is the closed refusal of a time that is not one of the choices.
var ErrAbsenceChoice = errors.New("machines_absence_choice")

// NODE-N2 (ADR-042 A2 sections 3 and 7, slice N5 main side): how long a machine may be away, the away clock, the view of the machines, and the removal. STUBS: the tests come first.

const (
	// AbsenceDefaultDays is the time a machine may be away when nothing was chosen for it (D181).
	AbsenceDefaultDays = 30
	// AbsenceNever is the choice "never remove".
	AbsenceNever = -1
	// TickEvery is how often the running hub counts the time machines are away.
	TickEvery = time.Minute
	// maxTickGap bounds what one count may add: a clock that jumped, or a hub that stood still, never counts as absence.
	maxTickGap = 5 * time.Minute
)

// AbsenceChoices are the times the owner may choose (days); AbsenceNever is "never".
func AbsenceChoices() []int { return nil }

// MachineInfo is one machine as the owner sees it.
type MachineInfo struct {
	ID, Name        string
	State           string // "connected" or "away"
	AwayS           int64  // seconds away (0 when connected)
	RemoveAfterDays int    // the effective choice: 7, 30, 90 or AbsenceNever
	RemovesInS      int64  // seconds until the limit removes it, -1 for never
}

// Machines lists the paired machines.
func (p *Pairing) Machines() []MachineInfo { return nil }

// SetAbsence chooses how long a machine may be away.
func (p *Pairing) SetAbsence(own, id string, days int) error { return nil }

// Tick counts the time machines are away up to now and removes those whose time is over; it returns their ids.
func (p *Pairing) Tick(now time.Time) []string { return nil }

// RemoveAndForget removes a machine and leaves nothing of it behind (D187).
func (p *Pairing) RemoveAndForget(own, id string) error { return nil }
