// Package cleanup is CLEAN-UP-REQUEST (task #2780, D226): Chat asks for a clean-up and the person says yes in the console. A request is a record in a file of the registry directory; the yes runs the
// removal's own code (the Executor), and nothing here can approve a request: the one place that decides is Service.Decide, which only the console's routes call.
package cleanup

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// The kinds of a clean-up, the states of a request and the words that end one.
const (
	KindAgent     = "agent"
	KindWorkspace = "workspace"
	KindProject   = "project"

	StatePending  = "pending"
	StateDeciding = "deciding" // a yes is being carried out; a second click finds it so and does nothing
	StateDone     = "done"
	StateDeclined = "declined"
	StateExpired  = "expired"
	StateChanged  = "changed" // the thing changed since the request was made: the yes does nothing
	StateFailed   = "failed"
	StateUnknown  = "unknown" // a "deciding" left by a stop of the process: whether the removal happened is not known

	FileName = "cleanup_requests.json"

	maxEntries    = 40
	MaxReason     = 200
	decidingLimit = 10 * time.Minute
)

var (
	idShape     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	targetShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}(/[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)
	keyShape    = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)
	callerShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
	wordShape   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// Record is one request. The reason is the asker's text: cleaned and cut, only ever shown as text.
type Record struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Target  string `json:"target"` // an agent: "<workspace>/<agent>"; a workspace: its id; a project: its name
	Caller  string `json:"caller"` // the asking Chat session, a closed label
	Key     string `json:"key"`    // the idempotency key
	Reason  string `json:"reason,omitempty"`
	Print   string `json:"print"` // the fingerprint of the thing when it was asked
	At      string `json:"at"`
	Expires string `json:"expires"`
	State   string `json:"state"`
	Word    string `json:"word,omitempty"` // the closed word that ended it, for failed
	By      string `json:"by,omitempty"`
	Decided string `json:"decided,omitempty"`
}

type file struct {
	V       int      `json:"v"`
	Entries []Record `json:"entries"`
}

func validTarget(kind, t string) bool {
	if !targetShape.MatchString(t) {
		return false
	}
	slash := bytes.IndexByte([]byte(t), '/') >= 0
	return slash == (kind == KindAgent)
}

func (r Record) valid() bool {
	if !idShape.MatchString(r.ID) || !keyShape.MatchString(r.Key) || !callerShape.MatchString(r.Caller) || len(r.Reason) > 4*MaxReason || len(r.Print) > 128 {
		return false
	}
	switch r.Kind {
	case KindAgent, KindWorkspace, KindProject:
	default:
		return false
	}
	if !validTarget(r.Kind, r.Target) {
		return false
	}
	switch r.State {
	case StatePending, StateDeciding, StateDone, StateDeclined, StateExpired, StateChanged, StateFailed, StateUnknown:
	default:
		return false
	}
	if r.Word != "" && !wordShape.MatchString(r.Word) {
		return false
	}
	for _, s := range []string{r.At, r.Expires} {
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return false
		}
	}
	if r.Decided != "" {
		if _, err := time.Parse(time.RFC3339, r.Decided); err != nil {
			return false
		}
	}
	return true
}

// ErrDamaged is a file that is not the shape the Bridge writes: it is never repaired and every request is refused while it stands.
var ErrDamaged = errors.New("cleanup: the requests file is not the shape the Bridge writes")

// load reads the file: absent is empty; anything but a plain 0600 file of ours, or any value outside the closed shapes, is ErrDamaged.
func load(dir string) (file, error) {
	f := file{V: 1}
	p := filepath.Join(dir, FileName)
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return f, ErrDamaged
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return f, ErrDamaged
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got file
	if err := dec.Decode(&got); err != nil || got.V != 1 || dec.More() || len(got.Entries) > maxEntries {
		return f, ErrDamaged
	}
	seen := map[string]bool{}
	for _, e := range got.Entries {
		if !e.valid() || seen[e.ID] {
			return f, ErrDamaged
		}
		seen[e.ID] = true
	}
	return got, nil
}

func save(dir string, f file) error {
	f.V = 1
	if len(f.Entries) > maxEntries { // the oldest ENDED entries go first: a request that still waits is never pushed out by ended ones (A's P3-3 of #2964)
		kept := make([]Record, 0, len(f.Entries))
		drop := len(f.Entries) - maxEntries
		for _, e := range f.Entries {
			if drop > 0 && e.State != StatePending && e.State != StateDeciding {
				drop--
				continue
			}
			kept = append(kept, e)
		}
		if len(kept) > maxEntries { // nothing but waiting ones: the oldest of them
			kept = kept[len(kept)-maxEntries:]
		}
		f.Entries = kept
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, FileName+".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, FileName)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}
