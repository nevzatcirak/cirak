package ports

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nevzatcirak/cirak/internal/workspace/portrule"
	"github.com/nevzatcirak/cirak/internal/wshost"
)

// Store is the records of one state directory. Its zero value is not usable: StateDir is the Bridge's configured `workspace.state_dir`.
type Store struct {
	StateDir string
}

// writeMu is the one lock of every write of every record and token file of the process: the Bridge is the only writer (ADR-038 A5 section 4), so a process lock is the whole of it.
var writeMu sync.Mutex

// euid is the uid every file of the record must belong to: the Bridge's own (a seam for the test of a foreign owner, which needs no root).
var euid = os.Geteuid

func validID(id string) bool {
	_, ok := wshost.LabelFromID(id)
	return ok
}

// Read returns the workspace's record. A workspace with no record has no port open; ErrUnreadable means every port is closed. It is the reader of the provider and of the gate.
func (s Store) Read(id string) (Record, error) {
	if !validID(id) {
		return Record{}, ErrWorkspace
	}
	dfd, err := openDir(filepath.Join(s.StateDir, id))
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return Record{}, nil
		}
		return Record{}, ErrUnreadable
	}
	defer unix.Close(dfd)
	return readRecord(dfd)
}

func readRecord(dfd int) (Record, error) {
	raw, err := readPrivate(dfd, FileName)
	if errors.Is(err, unix.ENOENT) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, ErrUnreadable
	}
	return Decode(raw)
}

// ReadPublic returns what a public token names. A token with no file is ErrNotOpen; the caller also asks Active, and then the record, before it serves anything.
func (s Store) ReadPublic(token string) (Public, error) {
	if !wshost.ValidToken(token) {
		return Public{}, ErrToken
	}
	dfd, err := s.openPublicDir()
	if errors.Is(err, unix.ENOENT) {
		return Public{}, ErrNotOpen
	}
	if err != nil {
		return Public{}, ErrUnreadable
	}
	defer unix.Close(dfd)
	raw, err := readPrivate(dfd, token)
	if errors.Is(err, unix.ENOENT) {
		return Public{}, ErrNotOpen
	}
	if err != nil {
		return Public{}, ErrUnreadable
	}
	return DecodePublic(raw)
}

// Open opens port of the workspace, private, as by at now. An open of a port that is already open changes nothing (its by and its confirmation stay) and says so (ADR-038 A5,
// R1737-D2 P3-5): Chat cannot reset the interstitial or take over a port the console opened. The caller has checked that the workspace runs.
func (s Store) Open(id string, port int, by string, now time.Time) (already bool, err error) {
	if !portrule.App(port) {
		return false, ErrPort
	}
	if !ValidBy(by) {
		return false, ErrBy
	}
	err = s.update(id, func(r *Record, _ *publics) (bool, error) {
		if _, ok := r.Find(port); ok {
			already = true
			return false, nil
		}
		if len(r.Ports) >= MaxPorts {
			return false, ErrFull
		}
		r.Ports = append(r.Ports, Port{Port: port, Opened: now.UTC().Truncate(time.Second), By: by, HostHeader: HostOriginal})
		return true, nil
	})
	return already, err
}

// Close removes the port's entry (so a later open by Chat is asked again) and, when it was public, its token file first. Closing a port that is not open changes nothing.
func (s Store) Close(id string, port int) (was bool, err error) {
	if !portrule.App(port) {
		return false, ErrPort
	}
	err = s.update(id, func(r *Record, pub *publics) (bool, error) {
		for i, p := range r.Ports {
			if p.Port == port {
				was = true
				if err := pub.remove(id, port); err != nil {
					return false, err
				}
				r.Ports = append(r.Ports[:i], r.Ports[i+1:]...)
				return true, nil
			}
		}
		return false, nil
	})
	return was, err
}

// Confirm records the operator's yes to the interstitial of a port Chat opened. A port already confirmed keeps its first time.
func (s Store) Confirm(id string, port int, now time.Time) error {
	return s.change(id, port, func(p *Port) bool {
		if !p.Confirmed.IsZero() {
			return false
		}
		p.Confirmed = now.UTC().Truncate(time.Second)
		return true
	})
}

// Settings changes a port's host_header ("" keeps it) and siblings (nil keeps it).
func (s Store) Settings(id string, port int, hostHeader string, siblings *bool) error {
	if hostHeader != "" && hostHeader != HostOriginal && hostHeader != HostLocalhost {
		return ErrSetting
	}
	return s.change(id, port, func(p *Port) bool {
		changed := false
		if hostHeader != "" && p.HostHeader != hostHeader {
			p.HostHeader, changed = hostHeader, true
		}
		if siblings != nil && p.Siblings != *siblings {
			p.Siblings, changed = *siblings, true
		}
		return changed
	})
}

// Publish makes port public under token until the end time: the one public port of the Bridge (D112). A publication already there, of this port or any other, is ended first (its
// token file removed, then its record's public_until cleared), the record is written next, and the token file last, so a reader never finds a token whose record does not say so.
// The bounds of the end time (`console.ports_public_max_minutes`) are the caller's.
func (s Store) Publish(id string, port int, token string, until, now time.Time) error {
	if !portrule.App(port) {
		return ErrPort
	}
	if !wshost.ValidToken(token) || !until.Truncate(time.Second).After(now) {
		return ErrToken
	}
	return s.update(id, func(r *Record, pub *publics) (bool, error) {
		i := r.index(port)
		if i < 0 {
			return false, ErrNotOpen
		}
		if err := pub.removeAll(s, id, r); err != nil {
			return false, err
		}
		r.Ports[i].PublicUntil = until.UTC().Truncate(time.Second)
		pub.add = &pubFile{token: token, p: Public{ID: id, Port: port, Until: r.Ports[i].PublicUntil}}
		return true, nil
	})
}

// Unpublish makes port private again (its token file removed, then public_until cleared). A port that is not public changes nothing.
func (s Store) Unpublish(id string, port int) error {
	return s.update(id, func(r *Record, pub *publics) (bool, error) {
		i := r.index(port)
		if i < 0 {
			return false, ErrNotOpen
		}
		if err := pub.remove(id, port); err != nil {
			return false, err
		}
		if r.Ports[i].PublicUntil.IsZero() {
			return false, nil
		}
		r.Ports[i].PublicUntil = time.Time{}
		return true, nil
	})
}

// Stopped is the record's part of a stop (ADR-038 A5 section 4): every public port of the workspace reverts to private; the opened ports stay.
func (s Store) Stopped(id string) error {
	return s.update(id, func(r *Record, pub *publics) (bool, error) {
		changed := false
		for i := range r.Ports {
			if err := pub.remove(id, r.Ports[i].Port); err != nil {
				return false, err
			}
			if !r.Ports[i].PublicUntil.IsZero() {
				r.Ports[i].PublicUntil, changed = time.Time{}, true
			}
		}
		return changed, nil
	})
}

// Expire ends every publication whose end time is not after now (its token file is removed and the record's public_until cleared), removes a token file that is unreadable, and
// removes the temporary files a crashed token write left. A readable token file that has not ended stays, even when its record no longer names the port open: the gate asks the
// record too, so such a file serves nothing, and the change that closed the port removed its file. It is the Bridge timer's step; the gate also asks Public.Active on every new
// connection, so a missed step cannot extend a public port.
func (s Store) Expire(now time.Time) error {
	writeMu.Lock()
	defer writeMu.Unlock()
	pdfd, err := s.openPublicDir()
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return ErrUnreadable
	}
	defer unix.Close(pdfd)
	names, leftovers, err := tokenNames(pdfd)
	if err != nil {
		return err
	}
	// writeMu is held, so no token write of this Bridge is in flight: a temporary file of one is what a crash left
	for _, n := range leftovers {
		if err := unlinkAt(pdfd, n); err != nil {
			return err
		}
	}
	for _, t := range names {
		raw, rerr := readPrivate(pdfd, t)
		p, derr := DecodePublic(raw)
		if rerr == nil && derr == nil && p.Active(now) {
			continue
		}
		if err := unlinkAt(pdfd, t); err != nil {
			return err
		}
		if rerr == nil && derr == nil {
			if err := s.clearPublicLocked(p.ID, p.Port); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r Record) index(port int) int {
	for i, p := range r.Ports {
		if p.Port == port {
			return i
		}
	}
	return -1
}

func (s Store) change(id string, port int, f func(*Port) bool) error {
	return s.update(id, func(r *Record, _ *publics) (bool, error) {
		i := r.index(port)
		if i < 0 {
			return false, ErrNotOpen
		}
		return f(&r.Ports[i]), nil
	})
}

// publics is what one change does to the public directory: token files removed at once (before the record is written), and at most one added after it.
type publics struct {
	s   Store
	add *pubFile
}

type pubFile struct {
	token string
	p     Public
}

// remove removes every token file that names port of id.
func (pub *publics) remove(id string, port int) error {
	return pub.each(func(p Public) bool { return p.ID == id && p.Port == port })
}

// removeAll removes every token file of the Bridge (D112: one public port) and clears the public_until of the records they name: r for id itself, the file of any other workspace.
func (pub *publics) removeAll(s Store, id string, r *Record) error {
	var others []Public
	err := pub.each(func(p Public) bool {
		if p.ID != id {
			others = append(others, p)
		}
		return true
	})
	if err != nil {
		return err
	}
	for i := range r.Ports {
		r.Ports[i].PublicUntil = time.Time{}
	}
	for _, p := range others {
		if err := s.clearPublicLocked(p.ID, p.Port); err != nil {
			return err
		}
	}
	return nil
}

// each removes the token files for which match is true; an unreadable token file is removed too (fail closed: it cannot name a port).
func (pub *publics) each(match func(Public) bool) error {
	pdfd, err := pub.s.openPublicDir()
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return ErrUnreadable
	}
	defer unix.Close(pdfd)
	names, _, err := tokenNames(pdfd)
	if err != nil {
		return err
	}
	for _, t := range names {
		raw, rerr := readPrivate(pdfd, t)
		p, derr := DecodePublic(raw)
		if rerr == nil && derr == nil && !match(p) {
			continue
		}
		if err := unlinkAt(pdfd, t); err != nil {
			return err
		}
	}
	return nil
}

// clearPublicLocked clears public_until of port in another workspace's record; writeMu is held. A record that is gone or unreadable needs nothing (no port of it is served).
func (s Store) clearPublicLocked(id string, port int) error {
	if !validID(id) {
		return nil
	}
	dfd, err := openDir(filepath.Join(s.StateDir, id))
	if err != nil {
		return nil
	}
	defer unix.Close(dfd)
	r, err := readRecord(dfd)
	if err != nil {
		return nil
	}
	i := r.index(port)
	if i < 0 || r.Ports[i].PublicUntil.IsZero() {
		return nil
	}
	r.Ports[i].PublicUntil = time.Time{}
	raw, err := Encode(r)
	if err != nil {
		return err
	}
	return writeAt(dfd, FileName, raw)
}

// update is THE single writer of the records (ADR-038 A5 section 4: the console's write path and the MCP tools both end here, nothing else writes): under the one lock it reads the
// workspace's record, lets f change it, and when f reports a change writes it atomically, then writes the token file f added. An unreadable record is not overwritten: it stays
// unreadable (every port closed) until the operator removes it, so a change never silently replaces what it could not read.
func (s Store) update(id string, f func(*Record, *publics) (bool, error)) error {
	if !validID(id) {
		return ErrWorkspace
	}
	writeMu.Lock()
	defer writeMu.Unlock()
	dfd, err := openDir(filepath.Join(s.StateDir, id))
	if err != nil {
		return ErrWorkspace
	}
	defer unix.Close(dfd)
	r, err := readRecord(dfd)
	if err != nil {
		return err
	}
	pub := &publics{s: s}
	changed, err := f(&r, pub)
	if err != nil || !changed {
		return err
	}
	raw, err := Encode(r)
	if err != nil {
		return err
	}
	if err := writeAt(dfd, FileName, raw); err != nil {
		return err
	}
	if pub.add != nil {
		return s.writePublic(*pub.add)
	}
	return nil
}

func (s Store) writePublic(f pubFile) error {
	raw, err := encodePublic(f.p)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.StateDir, PublicDir)
	if err := unix.Mkdir(dir, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
		return ErrStore
	}
	pdfd, err := s.openPublicDir()
	if err != nil {
		return ErrStore
	}
	defer unix.Close(pdfd)
	return writeAt(pdfd, f.token, raw)
}

// errNotPrivate is a public directory that exists but is not the Bridge's private one; every caller maps it to its own closed error.
var errNotPrivate = errors.New("the public directory is not the private directory of the Bridge")

// openPublicDir is the one way the public directory is opened (FIX-1818, #1830 P3-2): never through a link at its last element, and only when it is the Bridge's, mode exactly
// 0700. Every path checks this, not only the write: a reader or a removal must not trust a directory a writer would refuse. A directory that does not exist is unix.ENOENT.
func (s Store) openPublicDir() (int, error) {
	fd, err := openDir(filepath.Join(s.StateDir, PublicDir))
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != uint32(euid()) || uint32(st.Mode)&0o7777 != 0o700 {
		unix.Close(fd)
		return -1, errNotPrivate
	}
	return fd, nil
}

// openDir opens a directory, never through a link at its last element.
func openDir(p string) (int, error) {
	return unix.Open(p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// readPrivate reads name of the directory: a regular file, never a link, of this uid, mode exactly 0600, one name, at most MaxBytes.
func readPrivate(dfd int, name string) ([]byte, error) {
	fd, err := unix.Openat(dfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, err
		}
		return nil, ErrUnreadable
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || uint32(st.Mode)&unix.S_IFMT != unix.S_IFREG || uint32(st.Mode)&0o7777 != 0o600 || st.Uid != uint32(euid()) ||
		uint64(st.Nlink) != 1 || st.Size > MaxBytes {
		return nil, ErrUnreadable
	}
	buf := make([]byte, MaxBytes+1)
	n := 0
	for n < len(buf) {
		m, err := f.Read(buf[n:])
		n += m
		if err != nil {
			break
		}
	}
	if n > MaxBytes {
		return nil, ErrUnreadable
	}
	return buf[:n], nil
}

// writeAt replaces name of the directory atomically: a new 0600 temporary file (O_EXCL|O_NOFOLLOW), the bytes, fsync, rename over name, fsync of the directory.
func writeAt(dfd int, name string, data []byte) error {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ErrStore
	}
	tmp := "." + name + "." + hex.EncodeToString(b[:]) + ".tmp"
	fd, err := unix.Openat(dfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return ErrStore
	}
	f := os.NewFile(uintptr(fd), tmp)
	werr := unix.Fchmod(fd, 0o600)
	if werr == nil {
		_, werr = f.Write(data)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = unix.Renameat(dfd, tmp, dfd, name)
	}
	if werr != nil {
		_ = unix.Unlinkat(dfd, tmp, 0)
		return ErrStore
	}
	if unix.Fsync(dfd) != nil {
		return ErrStore
	}
	return nil
}

func unlinkAt(dfd int, name string) error {
	if err := unix.Unlinkat(dfd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrStore
	}
	if unix.Fsync(dfd) != nil {
		return ErrStore
	}
	return nil
}

// maxPublicEntries bounds the tokens read from the public directory: it holds one token in normal use. maxPublicNames bounds every name read from it, so a directory full of
// other names cannot make a read long; the temporary files a crashed write leaves are not tokens and are not counted toward maxPublicEntries (FIX-1818, #1829 P3-5).
const (
	maxPublicEntries = 64
	maxPublicNames   = 1024
)

// leftoverName is the shape of writeAt's temporary file of a token file.
var leftoverName = regexp.MustCompile(`^\.([a-z2-7]+)\.[0-9a-f]{12}\.tmp$`)

// tokenNames lists the names of the public directory that are tokens, sorted, and the temporary files of token writes; anything else there is neither and is left alone.
func tokenNames(dfd int) (tokens, leftovers []string, err error) {
	nfd, err := unix.Dup(dfd)
	if err != nil {
		return nil, nil, ErrUnreadable
	}
	d := os.NewFile(uintptr(nfd), PublicDir)
	defer d.Close()
	names, err := d.Readdirnames(maxPublicNames + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, ErrUnreadable
	}
	if len(names) > maxPublicNames {
		return nil, nil, ErrUnreadable
	}
	for _, n := range names {
		switch {
		case wshost.ValidToken(n):
			tokens = append(tokens, n)
		case leftoverName.MatchString(n) && wshost.ValidToken(leftoverName.FindStringSubmatch(n)[1]):
			leftovers = append(leftovers, n)
		}
	}
	if len(tokens) > maxPublicEntries {
		return nil, nil, ErrUnreadable
	}
	sort.Strings(tokens)
	return tokens, leftovers, nil
}
