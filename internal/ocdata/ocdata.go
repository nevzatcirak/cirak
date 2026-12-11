// Package ocdata inspects the OpenCode data directory of the service user for `cirak doctor` and the console Health page (task #1090).
//
// Live findings (2026-12-10): opencode.db grew to 4.1 GB (the event log keeps the whole message on every update) and was freed only by a session
// delete plus a VACUUM window; the database and its directory were 0644 and 0755, readable by every local user. Inspect reports:
//
//   - a data directory or an opencode.db, -wal or -shm with any group or other permission bit (refuse; `doctor --fix` removes those bits);
//   - a database file larger than 2 GiB (warn);
//   - a freelist over 25 % of the pages (warn).
//
// It reads nothing of the database but the first 100 bytes, the SQLite header (page size, page count, free page count), through an injected FS. It
// opens no row, no WAL content and no other file of the directory (no auth.json), links are never followed, and nothing here needs cgo or a SQLite library.
package ocdata

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	// WarnBytes is the size above which the database is reported (2 GiB).
	WarnBytes int64 = 2 << 30
	// WarnFreePercent is the share of free pages above which the database is reported.
	WarnFreePercent = 25
	headerLen       = 100
)

// Finding levels, the words `doctor` maps to ok, warn, refuse and unverified lines.
const (
	OK         = "ok"
	Warn       = "warn"
	Refuse     = "refuse"
	Unverified = "unverified"
)

// Fix is what `doctor --fix` may do for a finding: remove every group and other bit of Path (a directory or a regular file).
type Fix struct {
	Path string
	Dir  bool
	Mode fs.FileMode
}

// Finding is one line of the report.
type Finding struct {
	Level string
	Msg   string
	Fix   *Fix
}

// Remediation is the text of the size and freelist warnings: the way back to disk space (ADR-036 "Disk space").
const Remediation = "free it by archiving dead sessions (archive_session) and, at least 24 hours later, deleting them (delete_session), then a VACUUM window with OpenCode stopped: " +
	"back the file up, check that the disk has free space about the size of the database, and run `sqlite3 opencode.db 'PRAGMA wal_checkpoint(TRUNCATE); VACUUM;'` (docs/adr/ADR-036-session-delete.md, CONTRACTS \"Disk space\")"

// FS is the file system Inspect uses: Lstat never follows a link, ReadHeader reads at most the first 100 bytes of one regular file.
type FS interface {
	Lstat(path string) (fs.FileInfo, error)
	ReadHeader(path string) ([]byte, error)
}

// OS is the real file system.
type OS struct{}

// Lstat implements FS.
func (OS) Lstat(p string) (fs.FileInfo, error) { return os.Lstat(p) }

// headerHook is a test seam between the Lstat and the open of ReadHeader. Nil in production.
var headerHook func()

// cause is the underlying error of a *PathError (the part worth printing), or the error itself.
func cause(err error) error {
	if u := errors.Unwrap(err); u != nil {
		return u
	}
	return err
}

// ReadHeader opens the file read-only without following a link and reads at most 100 bytes.
func (OS) ReadHeader(p string) ([]byte, error) {
	li, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if headerHook != nil {
		headerHook()
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// the descriptor, not the name, is what is checked: a regular file, and the very file the Lstat described (a name swapped in between, a FIFO or a device is refused)
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || !os.SameFile(st, li) {
		return nil, errors.New("the file is not the regular file that was inspected")
	}
	buf := make([]byte, headerLen)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:n], nil
}

// Dir is the OpenCode data directory: $XDG_DATA_HOME/opencode when XDG_DATA_HOME is an absolute path (a relative one is ignored, as the XDG
// specification says), else <home>/.local/share/opencode.
func Dir(env func(string) string, home func() (string, error)) (string, error) {
	if x := env("XDG_DATA_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "opencode"), nil
	}
	h, err := home()
	if err != nil || !filepath.IsAbs(h) {
		return "", errors.New("the service user's home directory is unknown")
	}
	return filepath.Join(h, ".local", "share", "opencode"), nil
}

var dbNames = []string{"opencode.db", "opencode.db-wal", "opencode.db-shm"}

func ownerOf(info fs.FileInfo) (int, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid), true
	}
	return 0, false
}

// Inspect reports on dir for the service user uid. A directory that does not exist is a hint, not a problem (the OpenCode server may be remote).
func Inspect(dir string, uid int, fsys FS) []Finding {
	var out []Finding
	add := func(level, format string, a ...any) *Finding {
		out = append(out, Finding{Level: level, Msg: fmt.Sprintf(format, a...)})
		return &out[len(out)-1]
	}
	di, err := fsys.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		add(OK, "opencode data: %s does not exist (a remote OpenCode server, or none started yet): nothing to check", dir)
		return out
	case err != nil:
		add(Unverified, "opencode data: %s cannot be inspected: %v", dir, cause(err))
		return out
	case di.Mode()&fs.ModeSymlink != 0 || !di.IsDir():
		add(Unverified, "opencode data: %s is a symbolic link or not a directory; it is not followed and not checked", dir)
		return out
	}
	checkMode(&out, dir, di, uid, true)

	for _, name := range dbNames {
		p := filepath.Join(dir, name)
		fi, err := fsys.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			add(Unverified, "opencode data: %s cannot be inspected: %v", p, cause(err))
			continue
		case fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular():
			add(Unverified, "opencode data: %s is a symbolic link or not a regular file; it is not followed and not checked", p)
			continue
		}
		checkMode(&out, p, fi, uid, false)
		if name == "opencode.db" {
			inspectDB(&out, p, fi, fsys)
		}
	}
	return out
}

func checkMode(out *[]Finding, path string, fi fs.FileInfo, uid int, dir bool) {
	perm := fi.Mode().Perm()
	if perm&0o077 == 0 {
		*out = append(*out, Finding{Level: OK, Msg: fmt.Sprintf("opencode data: %s is mode %04o (private)", path, perm)})
		return
	}
	what := "file"
	want := "0600"
	if dir {
		what, want = "directory", "0700"
	}
	f := Finding{Level: Refuse}
	owner, known := ownerOf(fi)
	switch {
	case known && owner == uid:
		f.Msg = fmt.Sprintf("opencode data: the %s %s is mode %04o: other local users can read the sessions and messages stored there; make it %s (`cirak doctor --fix`)", what, path, perm, want)
		f.Fix = &Fix{Path: path, Dir: dir, Mode: perm}
	default:
		f.Msg = fmt.Sprintf("opencode data: the %s %s is mode %04o and not owned by the service user (uid %d): other local users can read the sessions stored there; its owner must make it %s", what, path, perm, uid, want)
	}
	*out = append(*out, f)
}

func inspectDB(out *[]Finding, path string, fi fs.FileInfo, fsys FS) {
	size := fi.Size()
	if size > WarnBytes {
		*out = append(*out, Finding{Level: Warn, Msg: fmt.Sprintf("opencode data: %s is %.1f GiB, larger than 2 GiB; %s", path, float64(size)/float64(1<<30), Remediation)})
	}
	hdr, err := fsys.ReadHeader(path)
	if err != nil {
		*out = append(*out, Finding{Level: Unverified, Msg: fmt.Sprintf("opencode data: the freelist of %s was not read (%v)", path, cause(err))})
		return
	}
	pages, free, ok := parseHeader(hdr, size)
	if !ok {
		*out = append(*out, Finding{Level: Unverified, Msg: fmt.Sprintf("opencode data: %s has no readable SQLite header, so its freelist is not known", path)})
		return
	}
	pct := int(uint64(free) * 100 / uint64(pages))
	if uint64(free)*100 > uint64(pages)*WarnFreePercent {
		*out = append(*out, Finding{Level: Warn, Msg: fmt.Sprintf("opencode data: %d of %d pages of %s are free pages (%d %%, over %d %%): the file holds space that deleted data left behind; %s", free, pages, path, pct, WarnFreePercent, Remediation)})
		return
	}
	*out = append(*out, Finding{Level: OK, Msg: fmt.Sprintf("opencode data: %s is %.1f GiB with %d %% free pages (from the file header; a WAL not yet checkpointed is not counted)", path, float64(size)/float64(1<<30), pct)})
}

// parseHeader reads the page count and the free page count from the 100-byte SQLite header. The in-header page count is used only when the file
// change counter equals the version-valid-for number (otherwise a writer that does not maintain it, or a stale header, would mislead): then the
// count is the file size over the page size. An impossible header (more free pages than pages, a bad page size) is not believed.
func parseHeader(h []byte, size int64) (pages, free uint32, ok bool) {
	if len(h) < headerLen || string(h[:16]) != "SQLite format 3\x00" {
		return 0, 0, false
	}
	ps := uint32(binary.BigEndian.Uint16(h[16:18]))
	if ps == 1 {
		ps = 65536
	}
	if ps < 512 || ps&(ps-1) != 0 {
		return 0, 0, false
	}
	pages = binary.BigEndian.Uint32(h[28:32])
	counter, valid := binary.BigEndian.Uint32(h[24:28]), binary.BigEndian.Uint32(h[92:96])
	if pages == 0 || counter != valid {
		if size < int64(ps) {
			return 0, 0, false
		}
		pages = uint32(size / int64(ps))
	}
	free = binary.BigEndian.Uint32(h[36:40])
	if pages == 0 || free > pages {
		return 0, 0, false
	}
	return pages, free, true
}

// Summarize reduces findings to the one closed line of the console Health page: the worst level and a fixed text. It carries no path, size or message of
// the doctor; the page points at `cirak doctor` for the details.
func Summarize(fs []Finding) (level, text string) {
	worst := map[string]bool{}
	for _, f := range fs {
		worst[f.Level] = true
	}
	switch {
	case worst[Refuse]:
		return Refuse, "other local users can read the OpenCode data; run `cirak doctor --fix`"
	case worst[Warn]:
		return Warn, "the OpenCode database is large or mostly free pages; run `cirak doctor` for the steps"
	case worst[Unverified]:
		return Unverified, "the OpenCode data could not be fully checked; run `cirak doctor`"
	case len(fs) == 0:
		return OK, "no local OpenCode data"
	}
	return OK, "the OpenCode data is private and within bounds"
}
