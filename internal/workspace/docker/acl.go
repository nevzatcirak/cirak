package docker

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// W7-ACL (task #1659, D103, ADR-038 7.1): the workspace plane is reached through named POSIX access-list entries, not through a group of the Bridge's user. The Bridge reads the list of
// every directory and file it relies on, from the file system (system.posix_acl_access and system.posix_acl_default), and accepts EXACTLY the expected entries and mask: an extra user
// or group, a missing entry, a wider mask, or a list on a file that must have none is refused. The Bridge makes the entries itself, as the owner, by writing the attribute
// (the encoding below is eight bytes per entry): no setfacl of its own, no chgrp, no setgid.

// ACLTag is the tag of an entry, as the kernel encodes it.
type ACLTag uint16

const (
	ACLUserObj  ACLTag = 0x01 // the owner
	ACLUser     ACLTag = 0x02 // a named user
	ACLGroupObj ACLTag = 0x04 // the owning group
	ACLGroup    ACLTag = 0x08 // a named group
	ACLMask     ACLTag = 0x10
	ACLOther    ACLTag = 0x20
)

// Permission bits of an entry.
const (
	PermR uint16 = 4
	PermW uint16 = 2
	PermX uint16 = 1
)

// ACLEntry is one entry. ID is the user or group id of a named entry and 0 otherwise.
type ACLEntry struct {
	Tag  ACLTag
	Perm uint16
	ID   uint32
}

// ACL is a list of entries.
type ACL []ACLEntry

const (
	aclXattrVersion = 2
	aclHeaderSize   = 4
	aclEntrySize    = 8
	maxACLEntries   = 32
	aclUndefinedID  = 0xFFFFFFFF // ACL_UNDEFINED_ID: the id field of an entry that names nobody
)

var errACLShape = errors.New("docker: not a POSIX access list")

// DecodeACL reads the kernel's attribute value. Anything but version 2, whole entries, a known tag and permission bits within rwx is an error (fail closed).
func DecodeACL(b []byte) (ACL, error) {
	if len(b) < aclHeaderSize || (len(b)-aclHeaderSize)%aclEntrySize != 0 || binary.LittleEndian.Uint32(b) != aclXattrVersion {
		return nil, errACLShape
	}
	n := (len(b) - aclHeaderSize) / aclEntrySize
	if n > maxACLEntries {
		return nil, errACLShape
	}
	out := make(ACL, 0, n)
	for i := 0; i < n; i++ {
		e := b[aclHeaderSize+i*aclEntrySize:]
		t, p, id := ACLTag(binary.LittleEndian.Uint16(e)), binary.LittleEndian.Uint16(e[2:]), binary.LittleEndian.Uint32(e[4:])
		switch t {
		case ACLUserObj, ACLUser, ACLGroupObj, ACLGroup, ACLMask, ACLOther:
		default:
			return nil, errACLShape
		}
		if p&^(PermR|PermW|PermX) != 0 {
			return nil, errACLShape
		}
		if t != ACLUser && t != ACLGroup {
			id = 0 // the kernel stores ACL_UNDEFINED_ID (all ones) for an entry that names nobody; here it is 0
		}
		out = append(out, ACLEntry{Tag: t, Perm: p, ID: id})
	}
	return out, nil
}

func (a ACL) sorted() ACL {
	c := append(ACL(nil), a...)
	sort.Slice(c, func(i, j int) bool {
		if c[i].Tag != c[j].Tag {
			return c[i].Tag < c[j].Tag
		}
		return c[i].ID < c[j].ID
	})
	return c
}

// Encode is the kernel's attribute value, entries in the order it requires (by tag, named entries by id).
func (a ACL) Encode() []byte {
	s := a.sorted()
	b := make([]byte, aclHeaderSize+len(s)*aclEntrySize)
	binary.LittleEndian.PutUint32(b, aclXattrVersion)
	for i, e := range s {
		o := aclHeaderSize + i*aclEntrySize
		binary.LittleEndian.PutUint16(b[o:], uint16(e.Tag))
		binary.LittleEndian.PutUint16(b[o+2:], e.Perm)
		id := e.ID
		if e.Tag != ACLUser && e.Tag != ACLGroup {
			id = aclUndefinedID
		}
		binary.LittleEndian.PutUint32(b[o+4:], id)
	}
	return b
}

// Equal is exact equality as a set of entries: the same entries with the same permissions, no extra, none missing, none twice (a list with a repeated entry equals nothing).
func (a ACL) Equal(b ACL) bool {
	x, y := a.sorted(), b.sorted()
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] || i > 0 && x[i] == x[i-1] {
			return false
		}
	}
	return true
}

// The expected lists. d is the daemon's uid (the owner of its socket), b the Bridge's. No named group appears in any of them, and group:: and other:: are always empty.

// TraverseACL is the list of `<state_dir>`, `<state_dir>/<id>` and the profile directories: the daemon may search, nobody else may do anything. Its mode reads 0710.
//
// TRIAL-FIX-9: with the filtered mode the FILTER's user walks these folders too, to look at what it must judge (each component of a bind source, Lstat: a link, or not): it gets the same search entry
// and nothing else (no read of a file, no write; never root, never the Bridge's or the daemon's own uid). `filter` is that uid, or none (0, or left out: the rootless mode, where nothing else looks).
func TraverseACL(d uint32, filter ...uint32) ACL {
	a := ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermX, d}, {ACLGroupObj, 0, 0}, {ACLMask, PermX, 0}, {ACLOther, 0, 0}}
	if f := filterUID(filter); f != 0 && f != d {
		a = append(a, ACLEntry{ACLUser, PermX, f})
	}
	return a
}

// filterUID is the filter's uid of the optional argument: none given is 0, and 0 is none.
func filterUID(f []uint32) uint32 {
	if len(f) == 1 {
		return f[0]
	}
	return 0
}

// WorkACL is the access list of `work/`, `claude/`, `opencode/` and `code/`: the container's own user (c, its mapped host uid, CONTAINER-UID #1763) has all of it, and the daemon (d, the
// container's root) may only search it, which is what resolving the bind source of `claude/settings.json` needs; it no longer reads or writes what a workspace holds. Its mode reads 0770.
//
// TRIAL-FIX-9: of the four, only `claude/` is a folder the filter walks INTO (its bind sources `claude/settings.json` and `claude/gitconfig`): its list also has the filter's search entry (`filter`, as
// in TraverseACL). `work/`, `cache/`, `opencode/` and `code/` are bind sources themselves: looked at from the workspace folder, not entered.
func WorkACL(d, c uint32, filter ...uint32) ACL {
	a := ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermX, d}, {ACLUser, PermR | PermW | PermX, c}, {ACLGroupObj, 0, 0}, {ACLMask, PermR | PermW | PermX, 0}, {ACLOther, 0, 0}}
	if f := filterUID(filter); f != 0 && f != d && f != c {
		a = append(a, ACLEntry{ACLUser, PermX, f})
	}
	return a
}

// WorkDefaultACL is the default list of those directories, which everything made inside inherits whoever makes it: the Bridge and the container's user are the only users named (the
// daemon is not: nothing inside is a bind source). It names them; it does not promise what they can do: the kernel makes a named entry's effective right the entry AND the mask, and the
// mask of a file made in a directory with a default list is that list's mask ANDed with the group bits of the mode the creator asked for (the umask is not applied). A file made with 0666
// or a directory with 0777 gives the Bridge rw- or rwx, 0644 or 0755 only r-- or r-x, 0600 or 0700 nothing at all (review #1673 P2-1): the Bridge's side of that is repaired for what the
// Bridge must read (the wrapper's mask repair of the transcript tree, wsrun) and, for what the Bridge itself writes, by GrantTree.
func WorkDefaultACL(b, c uint32) ACL {
	return ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermR | PermW | PermX, b}, {ACLUser, PermR | PermW | PermX, c}, {ACLGroupObj, 0, 0}, {ACLMask, PermR | PermW | PermX, 0}, {ACLOther, 0, 0}}
}

// FileACL is the list of a file the Bridge writes for the container's user (c) to read (0640) or to read and write (0660): the pinned settings.json, a profile's files, a secret.
func FileACL(c uint32, write bool) ACL {
	p := PermR
	if write {
		p |= PermW
	}
	return ACL{{ACLUserObj, PermR | PermW, 0}, {ACLUser, p, c}, {ACLGroupObj, 0, 0}, {ACLMask, p, 0}, {ACLOther, 0, 0}}
}

// SocketDirACL is the list of the daemon's socket directory: the Bridge may search it. SocketACL is the socket's: the Bridge may connect (read and write).
func SocketDirACL(b uint32) ACL {
	return ACL{{ACLUserObj, PermR | PermW | PermX, 0}, {ACLUser, PermX, b}, {ACLGroupObj, 0, 0}, {ACLMask, PermX, 0}, {ACLOther, 0, 0}}
}
func SocketACL(b uint32) ACL {
	return ACL{{ACLUserObj, PermR | PermW, 0}, {ACLUser, PermR | PermW, b}, {ACLGroupObj, 0, 0}, {ACLMask, PermR | PermW, 0}, {ACLOther, 0, 0}}
}

// aclIs reports whether a file's list is exactly want. A list that could not be read is never equal; want nil means the file must have none.
func aclIs(i FileInfo, def bool, want ACL) bool {
	if i.ACLUnknown {
		return false
	}
	got := i.Access
	if def {
		got = i.Default
	}
	if want == nil {
		return len(got) == 0
	}
	return got.Equal(want)
}

// entryName and permWord write an entry the way getfacl does: user::, user:1002:, group::, mask::, other:: and rwx with a dash for what is not there.
func entryName(e ACLEntry) string {
	switch e.Tag {
	case ACLUserObj:
		return "user::"
	case ACLUser:
		return fmt.Sprintf("user:%d:", e.ID)
	case ACLGroupObj:
		return "group::"
	case ACLGroup:
		return fmt.Sprintf("group:%d:", e.ID)
	case ACLMask:
		return "mask::"
	}
	return "other::"
}

func permWord(p uint16) string {
	b := []byte("---")
	if p&PermR != 0 {
		b[0] = 'r'
	}
	if p&PermW != 0 {
		b[1] = 'w'
	}
	if p&PermX != 0 {
		b[2] = 'x'
	}
	return string(b)
}

// Diff says in words how a differs from want: an entry that has another permission ("group:: is --x, wanted ---"), one that is missing and one that is there and must not be. "" when they are equal.
// It is for the person who reads a refusal: the refusal of an access list that is not exactly the expected one never said which entry it was (TRIAL-FIX-4).
func (a ACL) Diff(want ACL) string {
	if a.Equal(want) {
		return ""
	}
	have := map[string]uint16{}
	seen := map[string]int{}
	for _, e := range a {
		have[entryName(e)] = e.Perm
		seen[entryName(e)]++
	}
	var out []string
	wanted := map[string]bool{}
	for _, e := range want.sorted() {
		n := entryName(e)
		wanted[n] = true
		switch p, ok := have[n]; {
		case !ok:
			out = append(out, fmt.Sprintf("%s is missing (wanted %s)", n, permWord(e.Perm)))
		case p != e.Perm:
			out = append(out, fmt.Sprintf("%s is %s, wanted %s", n, permWord(p), permWord(e.Perm)))
		}
	}
	for _, e := range a.sorted() {
		if n := entryName(e); !wanted[n] {
			out = append(out, fmt.Sprintf("%s is there (%s) and must not be", n, permWord(e.Perm)))
		} else if seen[n] > 1 {
			out = append(out, n+" is there more than once")
			seen[n] = 1
		}
	}
	return strings.Join(out, "; ")
}
