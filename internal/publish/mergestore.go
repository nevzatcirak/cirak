package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// MRG-1 (ADR-022 A4 sections 5 and 14): the two files of a merge. The merge mark lives in published.json (record.go); the request ledger is merge_requests.json beside it: 0600, written atomically,
// read strictly, and a file that is damaged is never repaired.

// mergeMark is what the Bridge knows of a merge of the pull request of one branch: pending (written BEFORE the call), merged (with the merge commit) or unknown (the outcome was not read).
type mergeMark struct {
	State  string `json:"state"`
	Head   string `json:"head"`
	Commit string `json:"commit,omitempty"`
	At     string `json:"at,omitempty"`
}

const (
	markPending = "pending"
	markMerged  = "merged"
	markUnknown = "unknown"
)

func (m mergeMark) valid() bool {
	if m.State != markPending && m.State != markMerged && m.State != markUnknown {
		return false
	}
	if !oidShape.MatchString(m.Head) || (m.Commit != "" && !oidShape.MatchString(m.Commit)) {
		return false
	}
	if m.At != "" {
		if _, err := time.Parse(time.RFC3339, m.At); err != nil {
			return false
		}
	}
	return true
}

const (
	ledgerFile       = "merge_requests.json"
	ledgerMaxEntries = 100
	ledgerKeep       = 24 * time.Hour
	ledgerWindow     = time.Hour
	kindCall         = "call"
	kindDeclined     = "declined"
)

type ledgerEntry struct {
	At   string `json:"at"`
	Kind string `json:"kind"`
	Head string `json:"head,omitempty"`
}

type ledger struct {
	V       int           `json:"v"`
	Entries []ledgerEntry `json:"entries"`
}

func loadLedger(registryDir, project string) (ledger, error) {
	l := ledger{V: 1}
	b, err := readRegular(filepath.Join(registryDir, project), ledgerFile)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got ledger
	if err := dec.Decode(&got); err != nil || got.V != 1 || dec.More() || len(got.Entries) > ledgerMaxEntries {
		return l, errors.New("the merge ledger is not the shape the Bridge writes")
	}
	for _, e := range got.Entries {
		if _, err := time.Parse(time.RFC3339, e.At); err != nil || (e.Kind != kindCall && e.Kind != kindDeclined) || (e.Head != "" && !oidShape.MatchString(e.Head)) {
			return l, errors.New("the merge ledger holds a value the Bridge does not write")
		}
	}
	return got, nil
}

// within counts the entries of a kind in the last hour; blocked says a declined head is still inside it.
func (l ledger) within(now time.Time, kind, head string) int {
	n := 0
	for _, e := range l.Entries {
		at, _ := time.Parse(time.RFC3339, e.At)
		if e.Kind == kind && (head == "" || e.Head == head) && now.Sub(at) < ledgerWindow && !at.After(now.Add(time.Minute)) {
			n++
		}
	}
	return n
}

// add appends an entry, forgets what is older than a day and keeps the newest ledgerMaxEntries, so the file never grows without bound.
func (l ledger) add(now time.Time, kind, head string) ledger {
	out := ledger{V: 1}
	for _, e := range l.Entries {
		if at, err := time.Parse(time.RFC3339, e.At); err == nil && now.Sub(at) < ledgerKeep {
			out.Entries = append(out.Entries, e)
		}
	}
	out.Entries = append(out.Entries, ledgerEntry{At: now.UTC().Format(time.RFC3339), Kind: kind, Head: head})
	if over := len(out.Entries) - ledgerMaxEntries; over > 0 {
		out.Entries = out.Entries[over:]
	}
	return out
}

func saveLedger(registryDir, project string, l ledger) error {
	dir := filepath.Join(registryDir, project)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ledgerFile+".tmp-")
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
	if err := os.Rename(tmp.Name(), filepath.Join(dir, ledgerFile)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}
