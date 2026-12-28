package machineaddr

import (
	"net/netip"
	"time"
)

// Key is an address as it is compared (section 14.4): an IPv4 address whole, an IPv4-mapped IPv6 address as its IPv4 address, an IPv6 address by its /64 prefix.
type Key string

// Normalize gives the Key of an address.
func Normalize(a netip.Addr) (Key, error) { return "", nil }

// Policy holds the numbers of sections 14.4 and 14.5. Every one is the record's proposal.
type Policy struct {
	MaxApproved, MaxWaitingOwner, MaxWaitingMachine, SuspendAfter     int
	WaitFor, RefuseFor, Backoff, UnusedFor, SuspendWithin, AuditEvery time.Duration
}

// ProposedPolicy is section 14's numbers.
func ProposedPolicy() Policy { return Policy{} }

// Outcome is what an attempt gets.
type Outcome int

const (
	Refused Outcome = iota
	Admitted
	Waiting
)

// Closed reasons.
const (
	ReasonWaiting   = "address_waiting"
	ReasonRefused   = "address_refused"
	ReasonUnpaired  = "unpaired_refused"
	ReasonUnknown   = "address_unknown"
	ReasonSuspended = "machine_suspended"
	ReasonRevoked   = "machine_revoked"
	ReasonLive      = "connection_live"
)

// Answer is the owner's answer to a waiting address.
type Answer string

const (
	Once   Answer = "once"
	Always Answer = "always"
	Refuse Answer = "refuse"
	Revoke Answer = "revoke"
)

// Attempt is one connection of a machine whose signature was checked.
type Attempt struct {
	Owner, MachineID, MachineName string
	Addr                          netip.Addr
	Proven, Paired                bool
}

// Conn is an admitted connection.
type Conn struct {
	Owner, MachineID string
	Key              Key
	Answer           Answer
}

// Decision is the answer to an attempt.
type Decision struct {
	Outcome Outcome
	Reason  string
	Key     Key
	Conn    *Conn
}

// Event is one audit line.
type Event struct {
	Name, Owner, MachineID, MachineName string
	Address                             Key
	Answer                              Answer
	By, Replaced                        string
	Suppressed                          int
}

// Admitter is what the listener needs.
type Admitter interface {
	Admit(Attempt) Decision
	End(*Conn)
}

// Approvals is the in-memory state.
type Approvals struct{}

// New makes the state.
func New(p Policy, now func() time.Time, audit func(Event)) *Approvals { return &Approvals{} }

func (a *Approvals) Admit(at Attempt) Decision { return Decision{} }
func (a *Approvals) End(c *Conn)               {}

// Result is what an answer did.
type Result struct {
	Replaced Key
	Closed   *Conn
}

func (a *Approvals) Answer(owner, machineID string, k Key, ans Answer, by string) (Result, error) {
	return Result{}, nil
}

// WaitingEntry is a line of the console's list.
type WaitingEntry struct {
	MachineID, MachineName string
	Key                    Key
	Since                  time.Time
}

// Approval is one approved address.
type Approval struct {
	Key             Key
	Added, LastUsed time.Time
}

func (a *Approvals) Waiting(owner string) []WaitingEntry            { return nil }
func (a *Approvals) Approved(owner, machineID string) []Approval    { return nil }
func (a *Approvals) Remove(owner, machineID string, k Key) error    { return nil }
func (a *Approvals) Lift(owner, machineID string) error             { return nil }
func (a *Approvals) Suspended(owner, machineID string) bool         { return false }
func (a *Approvals) Replace(owner, machineID string) (*Conn, error) { return nil, nil }
