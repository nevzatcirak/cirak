// Package inbox is the folder an owner's file goes to for one agent (FILE-FOR-AGENT, task #2755 and #2883, D237 (6)): `/work/.inbox/<agent>/` in the container, `<state_dir>/<id>/work/.inbox/<agent>/` on the
// host. It is the store of slice 1: the folder, the file's name, the bounds and the closed refusals. It has no route, no socket and no page yet, and nothing calls it.
//
// The rules, from the proposal on #2755:
//   - the folder lies outside every agent's repository (layout 2: `/work/<agent>` is the repository; `/work` itself being a repository is the old shape and is refused, the Bridge never writes into an
//     agent's `.git` or tells git anything);
//   - the file's name is cleaned HERE, never taken from the browser: ASCII letters, digits, `.`, `_`, `-`, at most 64 characters, no leading dot, no separator, no control or direction character;
//     a name taken gets `-2`, `-3` before its extension; the extension is kept, nothing is sniffed, converted or unpacked;
//   - at most 16 MiB a file, 8 entries and 64 MiB in an agent's folder;
//   - a file is written to a temporary name through an os.Root (no link is followed out of the work directory), synced, given the container user's read entry (0640, never an execute bit) and linked
//     under its name without ever replacing a file that is there;
//   - the Bridge never reads, scans, runs or interprets the content: it counts the bytes and its SHA-256 (the first 12 hex digits go in the audit line, never the content or the browser's raw name).
package inbox

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// The bounds of the folder.
const (
	MaxFileBytes   = 16 << 20
	MaxEntries     = 8
	MaxFolderBytes = 64 << 20
	MaxNameLen     = 64
	maxExtLen      = 10
	maxRawName     = 255

	// Dir is the folder's name inside the work directory.
	Dir = ".inbox"
)

// The closed words of an outcome (the audit line's, D202 style) and of the reason that goes with a refusal.
const (
	Stored   = "stored"
	TooBig   = "too_big"
	TooMany  = "too_many"
	BadName  = "bad_name"
	NotReady = "not_ready"
	Refused  = "refused"

	ReasonOldShape = "old_shape" // /work itself is a repository: the folder is not made
	ReasonEmpty    = "empty"     // no byte was sent
	ReasonFolder   = "folder"    // the folder or its parent is not what the Bridge made (a link, another owner, not a directory)
	ReasonStore    = "store"     // a write failed
	ReasonShape    = "shape"     // the access entries could not be set
	ReasonAgent    = "agent"     // not an agent's name
	ReasonWork     = "work"      // the work directory is not there or not a plain directory
)

// Error is a refusal: Outcome is one of the closed words, Reason is "" or one of the Reason words. It never carries a path, a name or a byte of content.
type Error struct{ Outcome, Reason string }

func (e *Error) Error() string {
	if e.Reason == "" {
		return "inbox: " + e.Outcome
	}
	return "inbox: " + e.Outcome + " (" + e.Reason + ")"
}

func refuse(outcome, reason string) error { return &Error{outcome, reason} }

// Shaper gives what the Bridge made the container user's entry: a folder is searched and listed by it, a file read (never written, never executed). The Docker provider's is the file system's
// SetACL with `TraverseACL`/`FileACL` (slice 2); a test's is a recorder. A refusal of either is Refused/ReasonShape.
type Shaper interface {
	Dir(path string) error
	File(path string) error
}

// Folder is one agent's inbox.
type Folder struct {
	Work      string // the host path of the workspace's work directory: absolute and clean
	Agent     string // the agent's name (ADR-022 A2 2.1)
	BridgeUID uint32 // the folders and files the Bridge made are its own
	Shape     Shaper
}

var agentShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// ContainerPath is where the agent finds a file: the path inside its container, built from the cleaned names and nothing a person typed.
func ContainerPath(agent, name string) string { return "/work/" + Dir + "/" + agent + "/" + name }

// Result is what a stored file is.
type Result struct {
	Name  string // the cleaned name it was given
	Size  int64
	Sum12 string // the first 12 hex digits of its SHA-256
}

// Entry is one file in the folder as a page may list it.
type Entry struct {
	Name string
	Size int64
	At   time.Time
}

var putMu sync.Mutex // the Bridge is one process: counting and writing happen one at a time

// CleanName is the name a file is stored under, made from the one the browser sent: ok is false for a name that cannot be made safe. The result is of the closed shape: [A-Za-z0-9._-], 1 to 64
// characters, it starts with a letter or a digit, has no run of dots and holds at least one letter or digit; CleanName of a cleaned name is itself.
func CleanName(raw string) (string, bool) {
	if raw == "" || len(raw) > maxRawName || !utf8.ValidString(raw) {
		return "", false
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r == '/' || r == '\\': // a path, not a name: the browser sends the name alone
			return "", false
		case r == 0 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == utf8.RuneError:
			return "", false
		case r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-'):
			b.WriteRune(r)
		default:
			b.WriteByte('_') // a space, an accented letter, a bracket: one underscore
		}
	}
	s := b.String()
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	for strings.Contains(s, "..") || strings.Contains(s, "_.") || strings.Contains(s, "._") {
		s = strings.NewReplacer("..", ".", "_.", ".", "._", ".").Replace(s)
	}
	s = strings.TrimLeft(s, "._-")
	s = strings.TrimRight(s, "._-")
	if s == "" {
		return "", false
	}
	if len(s) > MaxNameLen {
		stem, ext := splitExt(s)
		if len(ext) > 0 && len(ext) <= maxExtLen+1 && len(ext) < MaxNameLen {
			stem = strings.TrimRight(stem[:MaxNameLen-len(ext)], "._-")
			s = stem + ext
		} else {
			s = strings.TrimRight(s[:MaxNameLen], "._-")
		}
		if s == "" {
			return "", false
		}
	}
	return s, true
}

// splitExt is the stem and the extension (with its dot) of a name: the extension is the part after the last dot when it is at most maxExtLen long and not the whole name.
func splitExt(n string) (stem, ext string) {
	i := strings.LastIndexByte(n, '.')
	if i <= 0 || len(n)-i-1 > maxExtLen || len(n)-i-1 == 0 {
		return n, ""
	}
	return n[:i], n[i:]
}

// numbered is the name with -k before its extension, within the name bound.
func numbered(name string, k int) string {
	stem, ext := splitExt(name)
	suf := "-" + strconv.Itoa(k)
	if over := len(stem) + len(suf) + len(ext) - MaxNameLen; over > 0 {
		stem = strings.TrimRight(stem[:len(stem)-over], "._-")
	}
	return stem + suf + ext
}

func (f Folder) valid() error {
	if !agentShape.MatchString(f.Agent) {
		return refuse(Refused, ReasonAgent)
	}
	if !filepath.IsAbs(f.Work) || filepath.Clean(f.Work) != f.Work || f.Shape == nil {
		return refuse(NotReady, ReasonWork)
	}
	return nil
}

// workRoot opens the work directory: it must be a plain directory (never a link) of the Bridge's own filesystem view.
func (f Folder) workRoot() (*os.Root, error) {
	fi, err := os.Lstat(f.Work)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, refuse(NotReady, ReasonWork)
	}
	r, err := os.OpenRoot(f.Work)
	if err != nil {
		return nil, refuse(NotReady, ReasonWork)
	}
	return r, nil
}

// uidOf is a file's owner.
func uidOf(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// ready makes sure the agent exists as a layout-2 repository folder and /work is not itself a repository, and returns the agent's inbox as a Root of its own, made if need be: every step by Lstat
// through the work Root, then opened and compared with what was looked at (an agent that swaps the folder for a link in between is refused, not followed).
func (f Folder) ready(root *os.Root, create bool) (*os.Root, error) {
	if _, err := root.Lstat(".git"); err == nil {
		return nil, refuse(Refused, ReasonOldShape)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, refuse(NotReady, ReasonWork)
	}
	if fi, err := root.Lstat(f.Agent); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, refuse(NotReady, ReasonAgent) // no such agent folder: nothing to give a file to
	}
	cur := root
	for i, part := range []string{Dir, f.Agent} {
		fi, err := cur.Lstat(part)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !create {
				return nil, refuse(NotReady, ReasonFolder)
			}
			if err := cur.Mkdir(part, 0o750); err != nil {
				return nil, refuse(Refused, ReasonStore)
			}
			if err := f.Shape.Dir(filepath.Join(f.Work, filepath.Join([]string{Dir, f.Agent}[:i+1]...))); err != nil {
				return nil, refuse(Refused, ReasonShape)
			}
			fi, err = cur.Lstat(part)
			if err != nil {
				return nil, refuse(Refused, ReasonFolder)
			}
		case err != nil:
			return nil, refuse(Refused, ReasonFolder)
		}
		if u, ok := uidOf(fi); !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || !ok || u != f.BridgeUID {
			return nil, refuse(Refused, ReasonFolder) // a link, a file, or a folder that is not the Bridge's
		}
		next, err := cur.OpenRoot(part)
		if err != nil {
			return nil, refuse(Refused, ReasonFolder)
		}
		if cur != root {
			_ = cur.Close()
		}
		if ofi, err := next.Stat("."); err != nil || !os.SameFile(fi, ofi) {
			_ = next.Close()
			return nil, refuse(Refused, ReasonFolder)
		}
		cur = next
	}
	return cur, nil
}

// load counts what the folder holds: every entry of any kind counts toward MaxEntries, the regular files' bytes toward MaxFolderBytes.
func load(dir *os.Root) (entries []fs.DirEntry, bytes int64, err error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	entries, err = f.ReadDir(MaxEntries + 64)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	for _, e := range entries {
		if fi, ierr := dir.Lstat(e.Name()); ierr == nil && fi.Mode().IsRegular() {
			bytes += fi.Size()
		}
	}
	return entries, bytes, nil
}

// Put stores one file: raw is the name the browser sent, r the bytes. It reads at most MaxFileBytes+1 of them. The refusals are *Error with the closed words; nothing is left behind by a refused call.
func (f Folder) Put(raw string, r io.Reader) (Result, error) {
	if err := f.valid(); err != nil {
		return Result{}, err
	}
	name, ok := CleanName(raw)
	if !ok {
		return Result{}, refuse(BadName, "")
	}
	putMu.Lock()
	defer putMu.Unlock()
	root, err := f.workRoot()
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	dir, err := f.ready(root, true)
	if err != nil {
		return Result{}, err
	}
	defer dir.Close()
	sweepStale(dir)
	entries, used, err := load(dir)
	if err != nil {
		return Result{}, refuse(Refused, ReasonFolder)
	}
	if len(entries) >= MaxEntries {
		return Result{}, refuse(TooMany, "")
	}
	have := map[string]bool{}
	for _, e := range entries {
		have[e.Name()] = true
	}
	final := name
	for k := 2; have[final]; k++ {
		if k > MaxEntries+2 {
			return Result{}, refuse(TooMany, "")
		}
		final = numbered(name, k)
	}
	// the bytes: into a temporary file the agent has no name for
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return Result{}, refuse(Refused, ReasonStore)
	}
	tmp := ".tmp-" + hex.EncodeToString(rnd[:])
	tf, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Result{}, refuse(Refused, ReasonStore)
	}
	cleanup := func() { _ = tf.Close(); _ = dir.Remove(tmp) }
	room := int64(MaxFileBytes)
	if left := MaxFolderBytes - used; left < room {
		room = left
	}
	h := sha256.New()
	n, cerr := io.Copy(io.MultiWriter(tf, h), io.LimitReader(r, room+1))
	if cerr != nil {
		cleanup()
		return Result{}, refuse(Refused, ReasonStore)
	}
	if n > room {
		cleanup()
		return Result{}, refuse(TooBig, "")
	}
	if n == 0 {
		cleanup()
		return Result{}, refuse(Refused, ReasonEmpty)
	}
	if err := tf.Sync(); err != nil {
		cleanup()
		return Result{}, refuse(Refused, ReasonStore)
	}
	if err := tf.Close(); err != nil {
		_ = dir.Remove(tmp)
		return Result{}, refuse(Refused, ReasonStore)
	}
	if err := f.Shape.File(filepath.Join(f.Work, Dir, f.Agent, tmp)); err != nil {
		_ = dir.Remove(tmp)
		return Result{}, refuse(Refused, ReasonShape)
	}
	// under its name, without ever replacing a file that is there (a link fails when the name exists)
	if err := dir.Link(tmp, final); err != nil {
		_ = dir.Remove(tmp)
		if errors.Is(err, fs.ErrExist) {
			return Result{}, refuse(TooMany, "") // another file took the name just now: nothing is replaced
		}
		return Result{}, refuse(Refused, ReasonStore)
	}
	_ = dir.Remove(tmp)
	return Result{Name: final, Size: n, Sum12: hex.EncodeToString(h.Sum(nil))[:12]}, nil
}

// staleTmp is how old a temporary file must be before the next Put removes it: a write that was cut (the Bridge stopped) leaves one, and it must not fill the folder for good.
const staleTmp = time.Hour

var nowFn = time.Now

func sweepStale(dir *os.Root) {
	f, err := dir.Open(".")
	if err != nil {
		return
	}
	defer f.Close()
	es, _ := f.ReadDir(MaxEntries + 64)
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		if fi, err := dir.Lstat(e.Name()); err == nil && fi.Mode().IsRegular() && nowFn().Sub(fi.ModTime()) > staleTmp {
			_ = dir.Remove(e.Name())
		}
	}
}

// List is the regular files of the agent's folder, by name. A folder that is not there is an empty list; one that is not what the Bridge made is an error.
func (f Folder) List() ([]Entry, error) {
	if err := f.valid(); err != nil {
		return nil, err
	}
	root, err := f.workRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := f.ready(root, false)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Outcome == NotReady && e.Reason == ReasonFolder {
			return nil, nil
		}
		return nil, err
	}
	defer dir.Close()
	entries, _, err := load(dir)
	if err != nil {
		return nil, refuse(Refused, ReasonFolder)
	}
	var out []Entry
	for _, e := range entries {
		fi, err := dir.Lstat(e.Name())
		if err != nil || !fi.Mode().IsRegular() || strings.HasPrefix(e.Name(), ".tmp-") || path.Base(e.Name()) != e.Name() {
			continue
		}
		out = append(out, Entry{Name: e.Name(), Size: fi.Size(), At: fi.ModTime()})
	}
	sortEntries(out)
	return out, nil
}

func sortEntries(es []Entry) {
	for i := 1; i < len(es); i++ {
		for j := i; j > 0 && es[j].Name < es[j-1].Name; j-- {
			es[j], es[j-1] = es[j-1], es[j]
		}
	}
}
