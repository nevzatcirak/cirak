// Package history is the History store of CONSOLE-S5a (task #2388; D182; ADR-045): who, when, which job and its state, kept for 90 days, in one file per day of
// the state directory, written as things happen. It keeps nothing of what was said: no conversation, no prompt, no output, no code. An Entry has six fields and no
// place to put more; the title is the one free text and is cleaned to one short plain line (CleanTitle).
//
// It is a record of its own and apart from the audit journal: another directory, another format, another lifetime. The journal is never read, written or removed
// here. A store that is full, broken or busy never stops a job: Append returns an error, the caller carries on, and the store remembers the gap so the reading can say
// from when it knows (Result.Since, Result.Gaps).
package history

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nevzatcirak/cirak/internal/owner"
)

const (
	// RetentionDays is D182: a day is kept while it is less than 90 days old, by the day in its name and never by the file's modification time.
	RetentionDays = 90
	// futureDays is how far ahead a day file may be named before the removal counts it as a mistake of the clock (a day or two is a time zone or a skew).
	futureDays = 2
	// MaxLine bounds one line: a line over it is never written.
	MaxLine = 1024
	// MaxTitleRunes bounds the title.
	MaxTitleRunes = 80
	// DefaultMaxDayBytes and DefaultMaxTotalBytes are the bounds on one day's file and on the whole store (an entry is about 200 bytes).
	DefaultMaxDayBytes   = 2 << 20
	DefaultMaxTotalBytes = 64 << 20
	// DefaultMaxRead bounds the entries one Read returns.
	DefaultMaxRead = 20000
	sinceName      = "since"
)

// Errors are closed words and carry nothing of an entry.
var (
	ErrInvalid    = errors.New("history: the entry is not made of the closed words")
	ErrFull       = errors.New("history: the day or the store is at its bound")
	ErrNotPrivate = errors.New("history: the directory is not a private directory of this user")
)

// States are the closed words of an entry's state (the execution's own).
var states = map[string]bool{"submitting": true, "running": true, "waiting_for_permission": true, "completed": true, "failed": true, "interrupted": true, "unknown": true}

var (
	idRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.-]{0,127}$`)
	ownerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	dayRe   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})\.jsonl$`)
)

// Entry is one line: who (Owner), when (T), which job (Exec, Session, Title) and its state. Owner is stored only when it is not the fixed owner (ADR-044), so a file
// written for one person is the same file with or without the second-person seam.
type Entry struct {
	T       time.Time `json:"t"`
	Owner   string    `json:"owner,omitempty"`
	Exec    string    `json:"exec"`
	Session string    `json:"session"`
	Title   string    `json:"title,omitempty"`
	State   string    `json:"state"`
}

// Gap is a span in which the store could not take entries: the day or the store was full, a write failed, or the writer was busy.
type Gap struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Why  string    `json:"why"` // full, error or busy
}

type line struct {
	T       time.Time `json:"t,omitempty"`
	Owner   string    `json:"owner,omitempty"`
	Exec    string    `json:"exec,omitempty"`
	Session string    `json:"session,omitempty"`
	Title   string    `json:"title,omitempty"`
	State   string    `json:"state,omitempty"`
	Gap     *Gap      `json:"gap,omitempty"`
}

// Store is the directory of day files. Its fields may be set after Open and before use.
type Store struct {
	Dir string
	// Now is the clock; tests replace it.
	Now func() time.Time
	// MaxDayBytes, MaxTotalBytes and MaxRead are the bounds (zero means the default).
	MaxDayBytes, MaxTotalBytes int64
	MaxRead                    int

	mu  sync.Mutex
	gap *Gap
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) dayBound() int64 {
	if s.MaxDayBytes > 0 {
		return s.MaxDayBytes
	}
	return DefaultMaxDayBytes
}

func (s *Store) totalBound() int64 {
	if s.MaxTotalBytes > 0 {
		return s.MaxTotalBytes
	}
	return DefaultMaxTotalBytes
}

// Open makes the directory (0700) when it is missing, narrows it when it is wider, refuses a symlink, a file or a directory of another user, records the first start in
// `since` (once) and removes the days older than 90.
func Open(dir string) (*Store, error) { return OpenAt(dir, nil) }

// OpenAt is Open with a clock.
func OpenAt(dir string, now func() time.Time) (*Store, error) {
	if !filepath.IsAbs(dir) {
		return nil, ErrNotPrivate
	}
	s := &Store{Dir: dir, Now: now}
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		fi, err = os.Lstat(dir)
		if err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || !ownedByMe(fi) {
		return nil, ErrNotPrivate
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, ErrNotPrivate
		}
	}
	if f, err := os.OpenFile(filepath.Join(dir, sinceName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
		_, _ = f.WriteString(s.now().Format(time.RFC3339) + "\n")
		_ = f.Close()
	}
	if _, err := s.Prune(); err != nil {
		return nil, err
	}
	return s, nil
}

// CleanTitle reduces a session title to one short line of plain text: the first line with something in it, controls and invisible or direction-changing characters
// removed, runs of blanks made one, at most MaxTitleRunes characters (the last one an ellipsis when it was cut). A title can carry a person's words, because a harness
// may make it from the first prompt: what is kept is this one line, nothing from the conversation behind it.
func CleanTitle(in string) string {
	var out []rune
	space := false
	started := false
scan:
	for _, r := range in {
		switch {
		case r == '\n' || r == '\r' || r == 0x85 || r == 0x2028 || r == 0x2029: // every kind of line end
			if started {
				break scan
			}
		case unicode.IsSpace(r):
			if started {
				space = true
			}
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || invisibleLetter(r):
		default:
			if space {
				out = append(out, ' ')
				space = false
			}
			started = true
			out = append(out, r)
		}
	}
	if len(out) > MaxTitleRunes {
		out = append(out[:MaxTitleRunes-1], '…')
	}
	return string(out)
}

// invisibleLetter is a character that draws nothing and is not a space or a control (the filler letters of Hangul, the Khmer inherent vowels, the blank braille cell):
// it would make a title look empty or make two titles look the same.
func invisibleLetter(r rune) bool {
	switch r {
	case 0x115F, 0x1160, 0x17B4, 0x17B5, 0x2800, 0x3164, 0xFFA0:
		return true
	}
	return false
}

func valid(e Entry) bool {
	if e.T.IsZero() || !states[e.State] || !idRe.MatchString(e.Exec) || !idRe.MatchString(e.Session) {
		return false
	}
	return e.Owner == "" || ownerRe.MatchString(e.Owner)
}

func (s *Store) dayPath(t time.Time) string {
	return filepath.Join(s.Dir, t.UTC().Format("2006-01-02")+".jsonl")
}

// Append writes one entry as one line, at the end of its day's file, and syncs it. It returns ErrInvalid before touching anything when the entry is not made of the
// closed words, ErrFull when the day or the store is at its bound, and the write error otherwise; the last two are remembered as a gap that the next successful
// write puts on record. A caller never waits for more than the write and never stops what it was doing because of the answer.
func (s *Store) Append(e Entry) error {
	e.T = e.T.UTC().Truncate(time.Second)
	if e.Owner == owner.Fixed {
		e.Owner = ""
	}
	if !valid(e) {
		return ErrInvalid
	}
	e.Title = CleanTitle(e.Title)
	b, err := json.Marshal(line{T: e.T, Owner: e.Owner, Exec: e.Exec, Session: e.Session, Title: e.Title, State: e.State})
	if err != nil {
		return ErrInvalid
	}
	if len(b)+1 > MaxLine { // cannot happen with the bounds above (the longest line is about 900 bytes: a test builds it); kept so a change of a bound cannot write a long line

		return ErrInvalid
	}
	b = append(b, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.write(e.T, b, now); err != nil {
		why := "error"
		if errors.Is(err, ErrFull) {
			why = "full"
		}
		s.noteGapLocked(now, why)
		return err
	}
	return nil
}

// openDay opens a day file for appending and makes sure it is the store's own: never through a symbolic link (also a dangling one: nothing is created at its
// target), a plain file of this user with no other name, and `0600` (an existing file of wider rights is narrowed). Anything else is ErrNotPrivate and the target of a
// link is not touched (review #2402 P2-1).
func (s *Store) openDay(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		if li, lerr := os.Lstat(path); lerr == nil && li.Mode()&os.ModeSymlink != 0 {
			return nil, ErrNotPrivate
		}
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !ownFile(fi) {
		_ = f.Close()
		return nil, ErrNotPrivate
	}
	if fi.Mode().Perm() != 0o600 {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, ErrNotPrivate
		}
	}
	return f, nil
}

// write appends to the day file of t. The caller holds s.mu.
func (s *Store) write(t time.Time, b []byte, now time.Time) error {
	total, err := s.total()
	if err != nil {
		return err
	}
	f, err := s.openDay(s.dayPath(t))
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	var out []byte
	if fi.Size() > 0 { // a crash can leave a torn last line: start on a fresh line so this one is not glued to it
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			out = append(out, '\n')
		}
	}
	if s.gap != nil {
		g := *s.gap
		if g.To.Before(now) {
			g.To = now
		}
		if gb, err := json.Marshal(line{Gap: &g}); err == nil && len(gb)+1 <= MaxLine {
			out = append(out, gb...)
			out = append(out, '\n')
		}
	}
	gapLen := len(out)
	out = append(out, b...)
	if fi.Size()+int64(len(out)) > s.dayBound() || total+int64(len(out)) > s.totalBound() {
		return ErrFull
	}
	if _, err := f.Write(out); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if fi.Size() == 0 { // a new file: the directory entry must survive a crash too
		if d, err := os.Open(s.Dir); err == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	if gapLen > 0 && s.gap != nil {
		s.gap = nil
	}
	return nil
}

// total is the bytes of all day files.
func (s *Store) total() (int64, error) {
	es, err := os.ReadDir(s.Dir)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, e := range es {
		if dayRe.MatchString(e.Name()) && e.Type().IsRegular() { // a link or a directory with the name of a day is not a day file
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
	}
	return n, nil
}

// NoteGap records that entries were lost from the given time for the given reason (full, error or busy). The next successful write puts it on record.
func (s *Store) NoteGap(from time.Time, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteGapLocked(from.UTC(), why)
}

func (s *Store) noteGapLocked(from time.Time, why string) {
	now := s.now()
	if s.gap == nil {
		s.gap = &Gap{From: from, To: now, Why: why}
		return
	}
	if from.Before(s.gap.From) {
		s.gap.From = from
	}
	s.gap.To = now
}

// Prune removes the day files older than 90 days and returns how many it removed. It acts only on files named like a day (a real date); anything else in the directory
// is left alone.
func (s *Store) Prune() (int, error) {
	es, err := os.ReadDir(s.Dir)
	if err != nil {
		return 0, err
	}
	today := s.now().Truncate(24 * time.Hour)
	cutoff := today.AddDate(0, 0, -RetentionDays)
	n := 0
	var first error
	for _, e := range es {
		m := dayRe.FindStringSubmatch(e.Name())
		if m == nil || e.IsDir() {
			continue
		}
		d, err := time.Parse("2006-01-02", m[1])
		if err != nil {
			continue
		}
		if !d.After(cutoff) || d.After(today.AddDate(0, 0, futureDays)) { // too old, or named for a day that cannot come (a clock that was wrong once)
			if err := os.Remove(filepath.Join(s.Dir, e.Name())); err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			n++
		}
	}
	return n, first
}

// Result is what a reading knows.
type Result struct {
	// Entries are in time order (then file order).
	Entries []Entry
	// Since is when the store was first started on this state directory: the History says "from when it knows". Zero when the marker is unreadable.
	Since time.Time
	// Gaps are the spans, inside the window, in which entries were lost.
	Gaps []Gap
	// Skipped counts the lines that were not read: a torn last line, garbage, an unknown field, a word outside the closed ones.
	Skipped int
	// Truncated says the window had more entries than MaxRead; the oldest were left out.
	Truncated bool
}

// Read returns the entries with from <= T <= to of one owner (all owners when owner is empty). A file that cannot be read whole is read as far as it can be.
func (s *Store) Read(from, to time.Time, who string) (Result, error) {
	var res Result
	if b, err := os.ReadFile(filepath.Join(s.Dir, sinceName)); err == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err == nil {
			res.Since = t.UTC()
		}
	}
	from, to = from.UTC(), to.UTC()
	if to.Before(from) {
		return res, nil
	}
	es, err := os.ReadDir(s.Dir)
	if err != nil {
		return res, err
	}
	var names []string
	for _, e := range es {
		m := dayRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		d, err := time.Parse("2006-01-02", m[1])
		if err != nil || d.Before(from.Truncate(24*time.Hour)) || d.After(to) {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		f, err := os.OpenFile(filepath.Join(s.Dir, name), os.O_RDONLY|noFollow, 0)
		if err != nil {
			res.Skipped++ // a file that was a link by now, or is gone: not read
			continue
		}
		if fi, err := f.Stat(); err != nil || !ownFile(fi) {
			_ = f.Close()
			res.Skipped++
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, 2*s.dayBound()))
		_ = f.Close()
		if err != nil {
			return res, err
		}
		parts := bytes.Split(data, []byte("\n"))
		for i, p := range parts {
			if len(p) == 0 {
				continue
			}
			if i == len(parts)-1 || len(p) > MaxLine { // no newline after it: a write that did not finish
				res.Skipped++
				continue
			}
			var l line
			dec := json.NewDecoder(bytes.NewReader(p))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&l); err != nil || dec.More() {
				res.Skipped++
				continue
			}
			if l.Gap != nil {
				g := *l.Gap
				if l.Exec != "" || (g.Why != "full" && g.Why != "error" && g.Why != "busy") || g.From.IsZero() || g.To.Before(g.From) {
					res.Skipped++
					continue
				}
				if !g.To.Before(from) && !g.From.After(to) {
					res.Gaps = append(res.Gaps, g)
				}
				continue
			}
			e := Entry{T: l.T.UTC(), Owner: l.Owner, Exec: l.Exec, Session: l.Session, Title: l.Title, State: l.State}
			if !valid(e) || len(e.Title) > MaxLine {
				res.Skipped++
				continue
			}
			e.Owner = owner.Read(e.Owner)
			if e.T.Before(from) || e.T.After(to) || (who != "" && e.Owner != who) {
				continue
			}
			res.Entries = append(res.Entries, e)
		}
	}
	sort.SliceStable(res.Entries, func(i, j int) bool { return res.Entries[i].T.Before(res.Entries[j].T) })
	max := s.MaxRead
	if max <= 0 {
		max = DefaultMaxRead
	}
	if len(res.Entries) > max {
		res.Entries = res.Entries[len(res.Entries)-max:]
		res.Truncated = true
	}
	return res, nil
}
