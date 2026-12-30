// Package owner is the seam for several users of ADR-042 section 9 (slice M0), without building them: one fixed owner for everything that
// exists, one lookup (OwnerOf) every record and audit line asks, and the refusal of a second owner. A record stores the owner only when it is
// not the fixed one, which no release writes yet, so every file of this release is byte-identical to one of rc.24 and an older release reads it
// unchanged. The second person is a change of OwnerOf's source, not a hunt through the code; until the five conditions of section 9 hold and the
// maintainer records a D-item, a second owner is refused with Reason. The workspace's machine is the same kind of seam: always Machine.
package owner

import (
	"errors"
	"regexp"
)

const (
	// Fixed is the one owner of everything that exists.
	Fixed = "default"
	// Key is the attribute name of the owner in a record and on an audit line.
	Key = "owner"
	// Reason is the closed word of the refusal of a second owner.
	Reason = "owners_not_supported"
	// Machine is the one machine a workspace lives on until ADR-042 M1: the server.
	Machine = "server"
)

// ErrNotSupported is the refusal of a second owner (or a second machine).
var ErrNotSupported = errors.New(Reason + ": a second owner is not supported yet")

var errMachine = errors.New(Reason + ": a workspace lives on the server until another machine can join")

// OwnerOf is the owner of a subject (a principal, an identity, a record's id): the fixed owner, whatever it is asked about.
func OwnerOf(string) string { return Fixed }

// Check accepts a stored owner: absent or the fixed owner. Anything else is a second owner.
func Check(v string) error {
	if v == "" || v == Fixed {
		return nil
	}
	return ErrNotSupported
}

// Read is the owner of a stored value: absence is the fixed owner (every file of rc.24 and before). Call it after Check.
func Read(v string) string {
	if v == "" {
		return Fixed
	}
	return v
}

// Stored is what a record writes for an owner: nothing for the fixed owner, so the file is byte-identical to an older one.
func Stored(v string) string {
	if v == Fixed {
		return ""
	}
	return v
}

var personShape = regexp.MustCompile(`^[A-Za-z0-9._:@+-]{1,128}$`)

// ValidPerson says v is a shape a record may name as its owner (ADR-044 P2): 1 to 128 of letters, digits and ._:@+-. It says nothing about the person existing; a file still refuses
// any owner but the fixed one (Check).
func ValidPerson(v string) bool { return personShape.MatchString(v) }

// CheckMachine accepts a workspace's stored machine: absent or the server.
func CheckMachine(v string) error {
	if v == "" || v == Machine {
		return nil
	}
	return errMachine
}

// ReadMachine is the machine of a stored value: absence is the server.
func ReadMachine(v string) string {
	if v == "" {
		return Machine
	}
	return v
}

// StoredMachine is what a record writes for a machine: nothing for the server.
func StoredMachine(v string) string {
	if v == Machine {
		return ""
	}
	return v
}
