package machine

import (
	"errors"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// NODE-N2 (ADR-042 A2 sections 3 and 7, slice N5 main side): how long a machine may be away, the away clock, the view of the machines and the removal.
//
// The away clock of a machine counts the seconds it has not been linked while this Bridge was RUNNING: it is 0 while the machine is linked and starts again at 0 when it links. It is counted
// by Tick, driven once a minute by the running hub, and one count adds at most maxTickGap, so neither a clock that jumps nor a Bridge that was stopped for a month counts as absence (the first
// count after a start adds nothing). It is written to the registry file at most every ten minutes, so a restart loses at most ten minutes of it.

const (
	// AbsenceDefaultDays is the time a machine may be away when nothing was chosen for it (D181).
	AbsenceDefaultDays = 30
	// AbsenceNever is the choice "never remove".
	AbsenceNever = -1
	// TickEvery is how often the running hub counts the time machines are away.
	TickEvery = time.Minute
	// maxTickGap bounds what one count may add: a clock that jumped, or a hub that stood still, never counts as absence.
	maxTickGap = 5 * time.Minute
	// persistEvery is the growth of a clock that is worth a write of the registry file.
	persistEvery = 10 * time.Minute
	// maxAwayS bounds a stored clock: ten years.
	maxAwayS = 10 * 365 * 24 * 3600
)

// ErrPairingOn is the closed refusal of a second EnablePairing.
var ErrPairingOn = errors.New("machines_pairing_on")

// ErrAbsenceChoice is the closed refusal of a time that is not one of the choices.
var ErrAbsenceChoice = errors.New("machines_absence_choice")

// AbsenceChoices are the times the owner may choose (days); AbsenceNever is "never".
func AbsenceChoices() []int { return []int{7, 30, 90, AbsenceNever} }

func validChoice(days int) bool {
	for _, c := range AbsenceChoices() {
		if c == days {
			return true
		}
	}
	return false
}

// absenceFieldsOK is the rule of a registry entry's two new fields: no choice (0) or one of the choices, and a clock in range.
func absenceFieldsOK(e Entry) bool {
	return (e.RemoveAfterDays == 0 || validChoice(e.RemoveAfterDays)) && e.AwayS >= 0 && e.AwayS <= maxAwayS
}

// effectiveDays is the choice in force: the default when none was made.
func effectiveDays(e Entry) int {
	if e.RemoveAfterDays == 0 {
		return AbsenceDefaultDays
	}
	return e.RemoveAfterDays
}

// absenceLimit is how long the machine may be away; 0 means never.
func absenceLimit(e Entry) time.Duration {
	d := effectiveDays(e)
	if d == AbsenceNever {
		return 0
	}
	return time.Duration(d) * 24 * time.Hour
}

// MachineInfo is one machine as the owner sees it.
type MachineInfo struct {
	ID, Name        string
	State           string // "connected" or "away"
	AwayS           int64  // seconds away (0 when connected)
	RemoveAfterDays int    // the choice in force: 7, 30, 90 or AbsenceNever
	RemovesInS      int64  // seconds until the limit removes it, -1 for never
}

// clockOf is the away clock of an entry: the running count when there is one, else what the file says. The caller holds tmu.
func (p *Pairing) clockOf(e Entry) time.Duration {
	if c, ok := p.clocks[e.ID]; ok {
		return c
	}
	return time.Duration(e.AwayS) * time.Second
}

// Machines lists the paired machines with their state and the time left.
func (p *Pairing) Machines() []MachineInfo {
	entries := p.reg.Entries()
	p.tmu.Lock()
	defer p.tmu.Unlock()
	out := make([]MachineInfo, 0, len(entries))
	for _, e := range entries {
		m := MachineInfo{ID: e.ID, Name: e.Name, State: "away", RemoveAfterDays: effectiveDays(e), RemovesInS: -1}
		cur := p.clockOf(e)
		if p.h.session(e.ID) != nil {
			m.State, cur = "connected", 0
		}
		m.AwayS = int64(cur / time.Second)
		if lim := absenceLimit(e); lim > 0 {
			left := lim - cur
			if left < 0 {
				left = 0
			}
			m.RemovesInS = int64(left / time.Second)
		}
		out = append(out, m)
	}
	return out
}

// SetAbsence chooses how long a machine may be away: 7, 30, 90 days or AbsenceNever.
func (p *Pairing) SetAbsence(own, id string, days int) error {
	if owner.Check(own) != nil {
		return owner.ErrNotSupported
	}
	if !validChoice(days) {
		return ErrAbsenceChoice
	}
	// the choice and the clock change together: a new choice counts from now, so a limit made shorter, or taken up after "never", never removes a machine for an absence that was allowed when it happened
	p.tmu.Lock()
	var before Entry
	for _, e := range p.reg.Entries() {
		if e.ID == id {
			before = e
		}
	}
	ok, err := p.reg.SetAbsence(id, days)
	if err == nil && ok && effectiveDays(before) != effectiveDays(Entry{RemoveAfterDays: days}) {
		p.clocks[id] = 0
	}
	p.tmu.Unlock()
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoMachine
	}
	p.h.auditNow("machine_absence_set", id, strconv.Itoa(days))
	return nil
}

// Tick counts the time machines are away up to now and removes those whose time is over; it returns their ids. It is the whole of the away clock: the running hub calls it once a minute.
func (p *Pairing) Tick(now time.Time) []string {
	p.tmu.Lock()
	var delta time.Duration
	if !p.lastTick.IsZero() {
		if delta = now.Sub(p.lastTick); delta < 0 {
			delta = 0 // a clock that went back adds nothing
		} else if delta > p.gap {
			delta = p.gap
		}
	}
	p.lastTick = now
	entries := p.reg.Entries()
	keep := make(map[string]time.Duration, len(entries))
	write := map[string]int64{}
	var due []Entry
	for _, e := range entries {
		cur := p.clockOf(e)
		if p.h.session(e.ID) != nil || absenceLimit(e) == 0 {
			cur = 0 // linked, or under "never": nothing is counted
		} else {
			cur += delta
		}
		keep[e.ID] = cur
		secs := int64(cur / time.Second)
		if secs < e.AwayS || secs-e.AwayS >= int64(persistEvery/time.Second) {
			write[e.ID] = secs
		}
		if lim := absenceLimit(e); lim > 0 && cur >= lim {
			due = append(due, e)
		}
	}
	p.clocks = keep
	p.tmu.Unlock()
	if len(write) > 0 {
		if err := p.reg.setAway(write); err != nil {
			p.h.auditNow("machine_clock_not_saved", "", "")
		}
	}
	if p.afterDue != nil {
		p.afterDue()
	}
	var removed []string
	for _, e := range due {
		if !p.stillDue(e) {
			continue
		}
		if p.removeMachine(e.ID) == nil {
			p.h.auditNow("machine_removed_absent", e.ID, strconv.Itoa(effectiveDays(e)))
			removed = append(removed, e.ID)
		}
	}
	return removed
}

// stillDue asks again, at the moment of removal, whether the machine's time is over: it may have linked, or been given more time, since the decision was made.
func (p *Pairing) stillDue(was Entry) bool {
	if p.h.session(was.ID) != nil {
		return false
	}
	var now Entry
	found := false
	for _, e := range p.reg.Entries() {
		if e.ID == was.ID {
			now, found = e, true
		}
	}
	if !found || effectiveDays(now) != effectiveDays(was) {
		return false
	}
	p.tmu.Lock()
	defer p.tmu.Unlock()
	lim := absenceLimit(now)
	return lim > 0 && p.clockOf(now) >= lim
}

// removeMachine takes a machine out of the registry, ends its live session and forgets its clock.
func (p *Pairing) removeMachine(id string) error {
	ok, err := p.reg.Remove(id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoMachine
	}
	if s := p.h.session(id); s != nil {
		s.close()
	}
	p.tmu.Lock()
	delete(p.clocks, id)
	p.tmu.Unlock()
	return nil
}

// RemoveAndForget removes a machine and leaves nothing of it behind (D187): its key is a stranger's again, no entry and no tombstone stays, and the audit names the id, never the key. It is
// the button for a stolen computer. (A "Remove now" that keeps a tombstone for the way back is the next slice; until then the two differ only in the audit word.)
func (p *Pairing) RemoveAndForget(own, id string) error {
	if owner.Check(own) != nil {
		return owner.ErrNotSupported
	}
	if err := p.removeMachine(id); err != nil {
		return err
	}
	p.h.auditNow("machine_forgotten", id, "")
	return nil
}

// sweepLoop is the running hub's count of the away clocks.
func (p *Pairing) sweepLoop() {
	t := time.NewTicker(TickEvery)
	defer t.Stop()
	for {
		select {
		case <-p.h.done:
			return
		case <-t.C:
			p.Tick(p.h.now())
		}
	}
}
