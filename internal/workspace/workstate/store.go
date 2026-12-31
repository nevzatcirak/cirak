package workstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// FileName is the record's name in the workspace's own directory (`<state_dir>/<id>/workstate.json`). The record is the Bridge's: the container cannot write it (nothing of
// `<state_dir>/<id>/` itself is mounted), and its text is read back only through Load, which accepts nothing but the closed shape and cleans every string again.
const FileName = "workstate.json"

// MaxBytes bounds the record.
const MaxBytes = 64 << 10

// ErrUnreadable is a record that is not the closed shape, or not a private regular file: it is read as no record ("Not known while it sleeps").
var ErrUnreadable = errors.New("workstate: the record cannot be read")

// Record is what the last stop of a workspace saw: for each folder (/work or /work/<agent>) its Work, and the time of the stop's read.
type Record struct {
	V    int             `json:"v"`
	At   time.Time       `json:"at"`
	Work map[string]Work `json:"work"`
}

// Save writes the record as a temporary file in dir, fsync, rename (0600), never through a link. At most MaxAgents folders are kept. Every string is cleaned before it is written.
func Save(dir string, at time.Time, work map[string]Work) error {
	rec := Record{V: 1, At: at.UTC().Truncate(time.Second), Work: map[string]Work{}}
	for k, w := range work {
		if len(rec.Work) >= MaxAgents {
			break
		}
		rec.Work[k] = w.Cleaned()
	}
	b, err := json.Marshal(rec)
	if err != nil || len(b) > MaxBytes {
		return ErrUnreadable
	}
	tmp := filepath.Join(dir, FileName+".tmp")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return errors.Join(werr, serr, cerr)
	}
	if err := os.Rename(tmp, filepath.Join(dir, FileName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(dir) // the new name is on disk too (FIX-2809 P3-3)
}

// syncDir is the fsync of a directory; a variable only so that a test can see it called after the rename.
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// folderKey says k is a folder a record may name: /work, or /work/<agent> with the agent's name of the provider's shape.
var folderKey = regexp.MustCompile(`^/work(/[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)

// Forget removes the record (a stop begins by it: an answer of an older stop is never shown as this one's).
func Forget(dir string) { _ = os.Remove(filepath.Join(dir, FileName)) }

// Load reads the record: a private regular file of at most MaxBytes, the exact shape, nothing after it.
func Load(dir string) (Record, error) {
	f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Record{}, ErrUnreadable
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || st.Size() > MaxBytes {
		return Record{}, ErrUnreadable
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil || len(b) > MaxBytes {
		return Record{}, ErrUnreadable
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var rec Record
	if err := dec.Decode(&rec); err != nil || rec.V != 1 || dec.More() || len(rec.Work) > MaxAgents {
		return Record{}, ErrUnreadable
	}
	for k, w := range rec.Work {
		if !folderKey.MatchString(k) || strings.Contains(k, "..") {
			return Record{}, ErrUnreadable
		}
		rec.Work[k] = w.Cleaned()
	}
	return rec, nil
}

// Cleaned is the Work with every text cleaned again and every count and word held to its closed set: what a page may show whatever the file or the copy said.
func (w Work) Cleaned() Work {
	switch w.Repo {
	case RepoOK, RepoNone, RepoNested, RepoNoGit:
	default:
		w.Repo = RepoNone
	}
	switch w.Pub {
	case PubUnknown, PubNever, PubSame, PubAhead, PubDiverge:
	default:
		w.Pub = PubUnknown
	}
	w.Branch = Clean(w.Branch, MaxNameRune)
	if !oidShape(w.Head) {
		w.Head = ""
	}
	w.Files.Names = cleanList(w.Files.Names, MaxNames, MaxNameRune)
	w.Commits.Titles = cleanList(w.Commits.Titles, MaxTitles, MaxTitle)
	w.Files.Count, w.Commits.Count, w.Ahead = clamp(w.Files.Count), clamp(w.Commits.Count), clamp(w.Ahead)
	return w
}

func clamp(n int) int {
	if n < 0 {
		return 0
	}
	if n > MaxCount {
		return MaxCount
	}
	return n
}

func cleanList(in []string, n, max int) []string {
	var out []string
	for _, s := range in {
		if len(out) >= n {
			break
		}
		if c := Clean(s, max); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func oidShape(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
