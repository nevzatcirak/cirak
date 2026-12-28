package machineaddr

import (
	"errors"
	"net/netip"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Key is an address as it is compared (section 14.4): an IPv4 address whole, an IPv4-mapped IPv6 address as its IPv4 address, an IPv6 address by
// its /64 prefix ("2001:db8:1:2::/64").
type Key string

// ErrNoAddress is an address that cannot be compared: absent, unspecified, multicast or link-local, or with a zone. It never stands for "the
// proxy's own address" (section 14.6 rule 2): the caller refuses with ReasonUnknown.
var ErrNoAddress = errors.New("no client address to compare")

// Normalize gives the Key of an address.
func Normalize(a netip.Addr) (Key, error) {
	if !a.IsValid() || a.Zone() != "" {
		return "", ErrNoAddress
	}
	a = a.Unmap()
	if a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
		return "", ErrNoAddress
	}
	if a.Is4() {
		return Key(a.String()), nil
	}
	p, err := a.Prefix(64)
	if err != nil {
		return "", ErrNoAddress
	}
	return Key(p.String()), nil
}

// Policy holds the numbers of sections 14.4 and 14.5. EVERY ONE IS THE RECORD'S PROPOSAL, for the maintainer's yes, except AuditEvery, which the
// record does not give (it says only "rate-limited") and is this slice's own; none is a decided value.
type Policy struct {
	MaxApproved       int // approved addresses per machine (8); the ninth replaces the oldest unused one
	MaxWaitingOwner   int // waiting entries per owner (8)
	MaxWaitingMachine int // waiting entries per machine (2)
	SuspendAfter      int // different new addresses refused or expired within SuspendWithin that suspend the machine (3)

	WaitFor       time.Duration // an entry with no answer expires (10 minutes); an unused "once" ends with it
	RefuseFor     time.Duration // a refused address may not ask again (24 hours)
	Backoff       time.Duration // an attempt sooner than this after the last renews nothing (30 seconds)
	UnusedFor     time.Duration // an "always" that is not used ends by itself (90 days)
	SuspendWithin time.Duration // the window of SuspendAfter (24 hours)
	AuditEvery    time.Duration // the rate limit of the waiting and unpaired lines (one a minute, per machine and address for waiting)
}

// ProposedPolicy is section 14's numbers in one place: a decision of the maintainer changes one value here.
func ProposedPolicy() Policy {
	return Policy{MaxApproved: 8, MaxWaitingOwner: 8, MaxWaitingMachine: 2, SuspendAfter: 3, WaitFor: 10 * time.Minute, RefuseFor: 24 * time.Hour, Backoff: 30 * time.Second,
		UnusedFor: 90 * 24 * time.Hour, SuspendWithin: 24 * time.Hour, AuditEvery: time.Minute}
}

// Outcome is what an attempt gets.
type Outcome int

const (
	// Refused: the connection is closed with Decision.Reason.
	Refused Outcome = iota
	// Admitted: the connection may get work; the caller calls End when it ends.
	Admitted
	// Waiting: an entry waits for the owner; the connection is closed at once with ReasonWaiting, so nothing is held for it.
	Waiting
)

// Closed reasons of a Decision. address_waiting and unpaired_refused are the record's; the other five are this slice's names for the refusals
// sections 14.4 to 14.6 describe without naming them (machine_suspended, machine_revoked, connection_live), and address_refused / address_unknown
// are also the record's audit names.
const (
	ReasonWaiting   = "address_waiting"
	ReasonRefused   = "address_refused"
	ReasonUnpaired  = "unpaired_refused"
	ReasonUnknown   = "address_unknown"
	ReasonSuspended = "machine_suspended"
	ReasonRevoked   = "machine_revoked"
	ReasonLive      = "connection_live"
)

// Answer is the owner's answer to a waiting address: D160's three, and section 14.5's fourth ("this was not me: revoke the machine").
type Answer string

const (
	Once   Answer = "once"
	Always Answer = "always"
	Refuse Answer = "refuse"
	Revoke Answer = "revoke"
)

// Attempt is one connection of a machine, after the signature was checked. Proven says the signature proved the key; Paired says the key is a
// paired machine of Owner. A machine that is not both is refused before any entry exists, with the same answer either way (section 14.4).
type Attempt struct {
	Owner, MachineID, MachineName string
	Addr                          netip.Addr
	Proven, Paired                bool
}

// Conn is an admitted connection. Its Key is fixed for its life: an address cannot change inside one TCP connection (section 14.4).
type Conn struct {
	Owner, MachineID string
	Key              Key
	Answer           Answer // once or always
}

// Decision is the answer to an attempt.
type Decision struct {
	Outcome Outcome
	Reason  string // closed; empty when admitted
	Key     Key    // the address as compared, when there is one
	Conn    *Conn  // when admitted
}

// Event is one audit line: closed names and validated values only. It has no field for a key, a code, a nonce or any text (section 14.4).
type Event struct {
	Name        string // machine.address_waiting, machine.address_approved, machine.address_refused, machine.address_expired, machine.unpaired_refused, machine.address_unknown, machine.suspended
	Owner       string
	MachineID   string
	MachineName string
	Address     Key
	Answer      Answer // the owner's answer, on approved and refused lines
	By          string // who answered
	Replaced    string // the approval the ninth replaced
	Suppressed  int    // rate-limited lines counted into this one
}

// Admitter is what the listener of M1.1 depends on: one call per connection after the signature, one when it ends.
type Admitter interface {
	Admit(Attempt) Decision
	End(*Conn)
}

var nameShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func clean(s string) string {
	if nameShape.MatchString(s) {
		return s
	}
	return ""
}

type mkey struct{ owner, machine string }

type entry struct {
	name     string
	made     time.Time
	last     time.Time // the last attempt that renewed it
	loggedAt time.Time
}

type approval struct {
	added, lastUsed time.Time
}

type machine struct {
	name      string
	waiting   map[Key]*entry
	approved  map[Key]*approval
	once      map[Key]time.Time // an owner's "once" that the next connection from that address takes; ends at the time, never stored
	refused   map[Key]time.Time // refused until
	strikes   map[Key]time.Time // a new address refused or expired, for the suspension
	suspended bool
	revoked   bool
	live      *Conn
}

// Approvals is the state of the approvals, in memory. Nothing here is written to disk in this slice (see the package's limits).
type Approvals struct {
	p     Policy
	now   func() time.Time
	audit func(Event)

	mu           sync.Mutex
	machines     map[mkey]*machine
	unpairedAt   time.Time
	unpairedSkip int
}

// New makes the state. now and audit are required; a nil audit drops the lines.
func New(p Policy, now func() time.Time, audit func(Event)) *Approvals {
	if audit == nil {
		audit = func(Event) {}
	}
	return &Approvals{p: p, now: now, audit: audit, machines: map[mkey]*machine{}}
}

func (a *Approvals) machine(owner, id string) *machine {
	k := mkey{owner, id}
	m := a.machines[k]
	if m == nil {
		m = &machine{waiting: map[Key]*entry{}, approved: map[Key]*approval{}, once: map[Key]time.Time{}, refused: map[Key]time.Time{}, strikes: map[Key]time.Time{}}
		a.machines[k] = m
	}
	return m
}

// emit writes one line. Every value in it was validated where it entered: names by clean, addresses by Normalize.
func (a *Approvals) emit(e Event) { a.audit(e) }

// sweep ends what has run out for one owner: entries without an answer (expired, a strike), unused approvals, ended refusals and onces, old strikes.
func (a *Approvals) sweep(owner string, now time.Time) {
	ids := make([]string, 0)
	for k := range a.machines {
		if k.owner == owner {
			ids = append(ids, k.machine)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		m := a.machines[mkey{owner, id}]
		for k, at := range m.strikes { // first, so that an expiry below counts only the strikes of the window
			if now.Sub(at) > a.p.SuspendWithin {
				delete(m.strikes, k)
			}
		}
		for _, k := range sortedKeys(m.waiting) {
			e := m.waiting[k]
			if now.Sub(e.made) > a.p.WaitFor {
				delete(m.waiting, k)
				a.emit(Event{Name: "machine.address_expired", Owner: owner, MachineID: id, MachineName: e.name, Address: k})
				a.strike(owner, id, m, k, now)
			}
		}
		for k, ap := range m.approved {
			if now.Sub(ap.lastUsed) > a.p.UnusedFor {
				delete(m.approved, k)
			}
		}
		for k, until := range m.once {
			if now.After(until) {
				delete(m.once, k)
			}
		}
		for k, until := range m.refused {
			if now.After(until) {
				delete(m.refused, k)
			}
		}
	}
}

func sortedKeys[V any](m map[Key]V) []Key {
	out := make([]Key, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// strike counts a new address refused or expired; the SuspendAfter-th different one within the window suspends the machine (section 14.5). The
// caller has swept first, so m.strikes holds only the window's.
func (a *Approvals) strike(owner, id string, m *machine, k Key, now time.Time) {
	m.strikes[k] = now
	if len(m.strikes) >= a.p.SuspendAfter && !m.suspended {
		m.suspended = true
		m.waiting = map[Key]*entry{}
		m.once = map[Key]time.Time{}
		a.emit(Event{Name: "machine.suspended", Owner: owner, MachineID: id, MachineName: m.name})
	}
}

func (a *Approvals) waitingOf(owner string) int {
	n := 0
	for k, m := range a.machines {
		if k.owner == owner {
			n += len(m.waiting)
		}
	}
	return n
}

// Admit decides one connection.
func (a *Approvals) Admit(at Attempt) Decision {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if !at.Proven || !at.Paired || at.Owner == "" || at.MachineID == "" {
		// nothing is stored per attempt: a count, and one line per AuditEvery with the count of the ones it stands for
		if a.unpairedAt.IsZero() || now.Sub(a.unpairedAt) >= a.p.AuditEvery {
			a.emit(Event{Name: "machine.unpaired_refused", Suppressed: a.unpairedSkip})
			a.unpairedAt, a.unpairedSkip = now, 0
		} else {
			a.unpairedSkip++
		}
		return Decision{Outcome: Refused, Reason: ReasonUnpaired}
	}
	a.sweep(at.Owner, now)
	m := a.machine(at.Owner, at.MachineID)
	if n := clean(at.MachineName); n != "" {
		m.name = n
	}
	k, err := Normalize(at.Addr)
	if err != nil {
		a.emit(Event{Name: "machine.address_unknown", Owner: at.Owner, MachineID: at.MachineID, MachineName: m.name})
		return Decision{Outcome: Refused, Reason: ReasonUnknown}
	}
	switch {
	case m.revoked:
		return Decision{Outcome: Refused, Reason: ReasonRevoked, Key: k}
	case m.suspended:
		return Decision{Outcome: Refused, Reason: ReasonSuspended, Key: k}
	case m.live != nil:
		return Decision{Outcome: Refused, Reason: ReasonLive, Key: k}
	}
	if ap := m.approved[k]; ap != nil {
		ap.lastUsed = now
		return a.admit(at, m, k, Always)
	}
	if _, ok := m.once[k]; ok {
		delete(m.once, k)
		return a.admit(at, m, k, Once)
	}
	if _, ok := m.refused[k]; ok {
		return Decision{Outcome: Refused, Reason: ReasonRefused, Key: k}
	}
	if e := m.waiting[k]; e != nil {
		if now.Sub(e.last) < a.p.Backoff {
			return Decision{Outcome: Waiting, Reason: ReasonWaiting, Key: k} // the Bridge's back-off: renews nothing, logs nothing
		}
		e.last = now
		if now.Sub(e.loggedAt) >= a.p.AuditEvery {
			e.loggedAt = now
			a.emit(Event{Name: "machine.address_waiting", Owner: at.Owner, MachineID: at.MachineID, MachineName: m.name, Address: k})
		}
		return Decision{Outcome: Waiting, Reason: ReasonWaiting, Key: k}
	}
	if len(m.waiting) >= a.p.MaxWaitingMachine || a.waitingOf(at.Owner) >= a.p.MaxWaitingOwner {
		a.emit(Event{Name: "machine.address_refused", Owner: at.Owner, MachineID: at.MachineID, MachineName: m.name, Address: k})
		return Decision{Outcome: Refused, Reason: ReasonRefused, Key: k}
	}
	m.waiting[k] = &entry{name: m.name, made: now, last: now, loggedAt: now}
	a.emit(Event{Name: "machine.address_waiting", Owner: at.Owner, MachineID: at.MachineID, MachineName: m.name, Address: k})
	return Decision{Outcome: Waiting, Reason: ReasonWaiting, Key: k}
}

func (a *Approvals) admit(at Attempt, m *machine, k Key, how Answer) Decision {
	c := &Conn{Owner: at.Owner, MachineID: at.MachineID, Key: k, Answer: how}
	m.live = c
	return Decision{Outcome: Admitted, Key: k, Conn: c}
}

// End is the end of an admitted connection: it frees the machine's one live slot if that connection still holds it. A "once" ends with it.
func (a *Approvals) End(c *Conn) {
	if c == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if m := a.machines[mkey{c.Owner, c.MachineID}]; m != nil && m.live == c {
		m.live = nil
	}
}

// Result is what an answer did.
type Result struct {
	Replaced Key   // the approval the ninth "always" replaced
	Closed   *Conn // the live connection "revoke" ended; the caller closes it
}

// Errors of the owner's acts.
var (
	ErrNoEntry   = errors.New("no such waiting address")
	ErrAnswer    = errors.New("not an answer")
	ErrNoMachine = errors.New("no such machine")
)

// Answer is the owner's answer to a waiting address of one of their machines. by is who answered (for the audit line).
func (a *Approvals) Answer(owner, machineID string, k Key, ans Answer, by string) (Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if ans != Once && ans != Always && ans != Refuse && ans != Revoke {
		return Result{}, ErrAnswer
	}
	a.sweep(owner, now)
	m := a.machines[mkey{owner, machineID}]
	if m == nil || m.waiting[k] == nil {
		return Result{}, ErrNoEntry
	}
	delete(m.waiting, k)
	ev := Event{Owner: owner, MachineID: machineID, MachineName: m.name, Address: k, Answer: ans, By: clean(by)}
	var res Result
	switch ans {
	case Once:
		m.once[k] = now.Add(a.p.WaitFor)
		ev.Name = "machine.address_approved"
	case Always:
		if len(m.approved) >= a.p.MaxApproved {
			res.Replaced = oldestUnused(m.approved)
			delete(m.approved, res.Replaced)
			ev.Replaced = string(res.Replaced)
		}
		m.approved[k] = &approval{added: now, lastUsed: now}
		ev.Name = "machine.address_approved"
	case Refuse:
		m.refused[k] = now.Add(a.p.RefuseFor)
		ev.Name = "machine.address_refused"
		a.emit(ev)
		a.strike(owner, machineID, m, k, now)
		return res, nil
	case Revoke:
		res.Closed = m.live
		*m = machine{name: m.name, revoked: true, waiting: map[Key]*entry{}, approved: map[Key]*approval{}, once: map[Key]time.Time{}, refused: map[Key]time.Time{}, strikes: map[Key]time.Time{}}
		ev.Name = "machine.address_refused"
	}
	a.emit(ev)
	return res, nil
}

func oldestUnused(m map[Key]*approval) Key {
	var out Key
	var at time.Time
	for _, k := range sortedKeys(m) {
		if ap := m[k]; out == "" || ap.lastUsed.Before(at) {
			out, at = k, ap.lastUsed
		}
	}
	return out
}

// WaitingEntry is a line of the console's list (D160: name, address, time).
type WaitingEntry struct {
	MachineID, MachineName string
	Key                    Key
	Since                  time.Time
}

// Waiting is the owner's list of addresses that wait, oldest first.
func (a *Approvals) Waiting(owner string) []WaitingEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(owner, a.now())
	var out []WaitingEntry
	for k, m := range a.machines {
		if k.owner != owner {
			continue
		}
		for key, e := range m.waiting {
			out = append(out, WaitingEntry{MachineID: k.machine, MachineName: e.name, Key: key, Since: e.made})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Since.Equal(out[j].Since) {
			return out[i].Since.Before(out[j].Since)
		}
		return out[i].MachineID+string(out[i].Key) < out[j].MachineID+string(out[j].Key)
	})
	return out
}

// Approval is one approved address of a machine, with its last use (section 14.5: the console shows it).
type Approval struct {
	Key             Key
	Added, LastUsed time.Time
}

// Approved is a machine's approved addresses.
func (a *Approvals) Approved(owner, machineID string) []Approval {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(owner, a.now())
	m := a.machines[mkey{owner, machineID}]
	if m == nil {
		return nil
	}
	var out []Approval
	for _, k := range sortedKeys(m.approved) {
		ap := m.approved[k]
		out = append(out, Approval{Key: k, Added: ap.added, LastUsed: ap.lastUsed})
	}
	return out
}

// Remove is the owner's removal of an approved address.
func (a *Approvals) Remove(owner, machineID string, k Key) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.machines[mkey{owner, machineID}]
	if m == nil || m.approved[k] == nil {
		return ErrNoEntry
	}
	delete(m.approved, k)
	return nil
}

// Lift is the owner's end of a suspension.
func (a *Approvals) Lift(owner, machineID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.machines[mkey{owner, machineID}]
	if m == nil || !m.suspended {
		return ErrNoMachine
	}
	m.suspended = false
	m.strikes = map[Key]time.Time{}
	return nil
}

// Suspended says whether the machine is suspended.
func (a *Approvals) Suspended(owner, machineID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.machines[mkey{owner, machineID}]
	return m != nil && m.suspended
}

// Replace is the owner's act that ends the machine's live connection so that a new one may come (section 14.5); the caller closes the returned one.
func (a *Approvals) Replace(owner, machineID string) (*Conn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.machines[mkey{owner, machineID}]
	if m == nil || m.live == nil {
		return nil, ErrNoMachine
	}
	c := m.live
	m.live = nil
	return c, nil
}
