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
	// a client's source is never in ::/96 (IPv4-compatible, ::1, ::2 ...) nor in 64:ff9b::/96 (a NAT64 prefix is a destination range): all of them would share one /64 key (reviews #2257 P3-6, NITS-26)
	if b := a.As16(); allZero(b[:12]) || (b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && allZero(b[4:12])) {
		return "", ErrNoAddress
	}
	p, err := a.Prefix(64)
	if err != nil {
		return "", ErrNoAddress
	}
	return Key(p.String()), nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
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
	Name        string // machine.address_waiting, machine.address_approved, machine.address_refused, machine.address_expired, machine.unpaired_refused, machine.address_unknown, machine.suspended, machine.revoked
	Owner       string
	MachineID   string
	MachineName string
	Address     Key
	Answer      Answer // the owner's answer, on approved and refused lines
	By          string // who answered
	Replaced    string // the approval the ninth replaced
	Suppressed  int    // rate-limited lines counted into this one
}

// Admitter is what the listener of M1.1 depends on: one call per connection after the signature, one when it ends. End must be called as soon as
// the connection ends, including when the heartbeat limit ends a half-open session: until then the machine's one live slot is held, and a reconnect
// from a new address gets connection_live and makes no entry (review #2250 P3-4).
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

type limit struct {
	at   time.Time
	skip int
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
	lines     map[string]*limit // the rate limit of the lines a key holder can repeat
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
	out          []Event // the lines of the call that holds mu, written by unlock after it is released
}

// lock and unlock bracket every exported method: the audit callback runs after the lock is released (review #2250 P3-7), so a slow sink blocks no
// other decision and a sink may ask the state.
func (a *Approvals) lock() { a.mu.Lock() }

func (a *Approvals) unlock() {
	out := a.out
	a.out = nil
	a.mu.Unlock()
	for _, e := range out {
		a.audit(e)
	}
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
		m = &machine{waiting: map[Key]*entry{}, approved: map[Key]*approval{}, once: map[Key]time.Time{}, refused: map[Key]time.Time{}, strikes: map[Key]time.Time{}, lines: map[string]*limit{}}
		a.machines[k] = m
	}
	return m
}

// emit queues one line for unlock. Every value in it was validated where it entered: names by clean, addresses by Normalize.
func (a *Approvals) emit(e Event) { a.out = append(a.out, e) }

// limited emits a line that a key holder can repeat at will (refused, unknown) at most once per AuditEvery per machine and line name, with the count
// of the ones it stands for (review #2250 P2-1, section 14.4: one machine's flood cannot hide another's lines). It is per machine, not per address,
// so a flood that varies its address is still one line a minute and the state it keeps is bounded by the paired machines.
func (a *Approvals) limited(m *machine, e Event, now time.Time) {
	l := m.lines[e.Name]
	if l == nil {
		l = &limit{}
		m.lines[e.Name] = l
	}
	if !l.at.IsZero() && now.Sub(l.at) < a.p.AuditEvery {
		l.skip++
		return
	}
	e.Suppressed, l.at, l.skip = l.skip, now, 0
	a.emit(e)
}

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
			if m.live != nil && m.live.Key == k && m.live.Answer == Always { // in use: its end is its last use (review #2250 P3-3)
				continue
			}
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
	a.lock()
	defer a.unlock()
	now := a.now()
	// an id of no shape of a name is the same as an unpaired one: the ids go into audit lines and into the keys of the state (reviews #2257 P3-3, NITS-26)
	if !at.Proven || !at.Paired || clean(at.Owner) == "" || clean(at.MachineID) == "" {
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
		a.limited(m, Event{Name: "machine.address_unknown", Owner: at.Owner, MachineID: at.MachineID, MachineName: m.name}, now)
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
		a.limited(m, Event{Name: "machine.address_refused", Owner: at.Owner, MachineID: at.MachineID, MachineName: m.name, Address: k}, now)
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
	a.lock()
	defer a.unlock()
	if m := a.machines[mkey{c.Owner, c.MachineID}]; m != nil && m.live == c {
		m.live = nil
		if ap := m.approved[c.Key]; ap != nil && c.Answer == Always {
			ap.lastUsed = a.now()
		}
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
	a.lock()
	defer a.unlock()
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
			res.Replaced = oldestUnused(m.approved, m.live, now)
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
		*m = machine{name: m.name, revoked: true, waiting: map[Key]*entry{}, approved: map[Key]*approval{}, once: map[Key]time.Time{}, refused: map[Key]time.Time{}, strikes: map[Key]time.Time{}, lines: m.lines}
		ev.Name = "machine.revoked"
	}
	a.emit(ev)
	return res, nil
}

// oldestUnused is the approval the ninth "always" replaces. The approval a live connection came in by is in use now, whatever its lastUsed says (its end is its last use):
// it is the newest, so a connection that has lasted long is never the one replaced (reviews #2256 P3-1, #2257 P3-8, NITS-26).
func oldestUnused(m map[Key]*approval, live *Conn, now time.Time) Key {
	var out Key
	var at time.Time
	for _, k := range sortedKeys(m) {
		used := m[k].lastUsed
		if live != nil && live.Answer == Always && live.Key == k {
			used = now
		}
		if out == "" || used.Before(at) {
			out, at = k, used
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
	a.lock()
	defer a.unlock()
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
	a.lock()
	defer a.unlock()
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
	a.lock()
	defer a.unlock()
	m := a.machines[mkey{owner, machineID}]
	if m == nil || m.approved[k] == nil {
		return ErrNoEntry
	}
	delete(m.approved, k)
	return nil
}

// Lift is the owner's end of a suspension.
func (a *Approvals) Lift(owner, machineID string) error {
	a.lock()
	defer a.unlock()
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
	a.lock()
	defer a.unlock()
	m := a.machines[mkey{owner, machineID}]
	return m != nil && m.suspended
}

// Replace is the owner's act that ends the machine's live connection so that a new one may come (section 14.5); the caller closes the returned one.
func (a *Approvals) Replace(owner, machineID string) (*Conn, error) {
	a.lock()
	defer a.unlock()
	m := a.machines[mkey{owner, machineID}]
	if m == nil || m.live == nil {
		return nil, ErrNoMachine
	}
	c := m.live
	m.live = nil
	return c, nil
}
