// Package waitmsg is MSG-1 of ADR-043 (task #2423, D173/D174): a message for an agent that is working. It waits, one per session, as the Bridge's own record, and goes out as an
// ordinary prompt only when the execution it waits behind ended `completed` or `failed`; after an interrupt or an unresolved run it is held for an explicit act. The text lives in the
// file only while the message waits or is held, and is deleted when it is sent, taken back or expired.
package waitmsg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

const (
	fileName     = "waiting_messages.json"
	fileVersion  = 1
	maxFileBytes = 1 << 20
	maxDone      = 100
)

// Message states. A message that reached an end is not a Message any more: it is a Done line, with no text.
const (
	StateWaiting = "waiting"
	StateHeld    = "held"
)

// Message is one waiting or held message. Text is the person's own text: it is in the file only now and is never logged.
type Message struct {
	ID      string    `json:"id"`
	Session string    `json:"session"`
	From    string    `json:"from"`
	Text    string    `json:"text"`
	Bytes   int       `json:"bytes"`
	SHA8    string    `json:"sha8"`
	Key8    string    `json:"key8"`
	Behind  string    `json:"behind"`
	State   string    `json:"state"`
	Why     string    `json:"why,omitempty"` // for a held message: interrupted, unresolved
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	// Owner is the owner of the message (ADR-044 P1): absent for the fixed owner, so a file of today is byte-identical to one of before. A file that names a second owner is refused whole.
	Owner string `json:"owner,omitempty"`
}

// Done is what is kept of a message that ended: never its text.
type Done struct {
	ID          string    `json:"id"`
	Session     string    `json:"session"`
	From        string    `json:"from"`
	Bytes       int       `json:"bytes"`
	SHA8        string    `json:"sha8"`
	Key8        string    `json:"key8"`
	Created     time.Time `json:"created"`
	Ended       time.Time `json:"ended"`
	Outcome     string    `json:"outcome"` // sent, taken_back, expired, replaced, refused:<word>
	Owner       string    `json:"owner,omitempty"`
	ExecutionID string    `json:"execution_id,omitempty"`
}

type record struct {
	V       int       `json:"v"`
	Waiting []Message `json:"waiting"`
	Done    []Done    `json:"done"`
}

var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Bucket is the directory name of a project's messages: the project's own name when it is a plain name, else the one shared bucket.
func Bucket(project string) string {
	if projectName.MatchString(project) {
		return project
	}
	return "other"
}

type store struct{ dir string }

func (s store) path(project string) string { return filepath.Join(s.dir, Bucket(project), fileName) }

// load reads a project's record. A missing file is an empty record; a file that is not a regular file, is too big, has an unknown field or another version is an error (never guessed).
func (s store) load(project string) (record, error) {
	p := s.path(project)
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return record{V: fileVersion}, nil
	}
	if err != nil {
		return record{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxFileBytes {
		return record{}, errors.New("the messages file is not a plain file of a sane size")
	}
	f, err := os.Open(p)
	if err != nil {
		return record{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return record{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r record
	if err := dec.Decode(&r); err != nil || dec.More() || r.V != fileVersion {
		return record{}, errors.New("the messages file is not understood")
	}
	for _, m := range r.Waiting {
		if owner.Check(m.Owner) != nil {
			return record{}, errors.New("the messages file names a second owner, which this Bridge does not support yet")
		}
	}
	for _, d := range r.Done {
		if owner.Check(d.Owner) != nil {
			return record{}, errors.New("the messages file names a second owner, which this Bridge does not support yet")
		}
	}
	return r, nil
}

// save writes the record atomically (a temporary file in the same directory, flushed to disk, then renamed over the old one), 0600 in a 0700 directory. An empty record is written as an
// empty record: the file stays.
func (s store) save(project string, r record) error {
	r.V = fileVersion
	if len(r.Done) > maxDone {
		r.Done = r.Done[len(r.Done)-maxDone:]
	}
	dir := filepath.Join(s.dir, Bucket(project))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".msg-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, filepath.Join(dir, fileName)); err != nil {
		os.Remove(name)
		return fmt.Errorf("the messages file cannot be replaced: %w", err)
	}
	return nil
}

// buckets lists the projects that have a messages file.
func (s store) buckets() []string {
	es, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		if !e.IsDir() || !projectName.MatchString(e.Name()) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.dir, e.Name(), fileName)); err == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
