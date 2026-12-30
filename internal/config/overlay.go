package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The console's own settings file (SETTINGS-S1 3/3, D202 way A): config.overlay.json, 0600, in settings.dir (0700). The operator's file is never rewritten. A change keeps the previous overlay
// as overlay.prev and a record pending.json until it is kept; a start that is refused puts the previous overlay back (PutBack, run by ExecStartPre before the Bridge).
const (
	OverlayName = "config.overlay.json"
	OverlayPrev = "overlay.prev"
	OverlayNext = "overlay.next"
	PendingName = "pending.json"
)

// Pending is the record of a change not yet kept. It carries no value: only whether there was an overlay before, when, by whom, and the deadline of the keep.
type Pending struct {
	HadPrev  bool   `json:"had_prev"`
	At       string `json:"at"`
	Deadline string `json:"deadline"`
	Who      string `json:"who"`
}

// ErrChangePending is returned when a change is asked while another is not yet kept or put back.
var ErrChangePending = errors.New("a settings change is pending: keep it or let it be put back first")

// ReadOverlay reads the overlay in dir under the file rules (owner, 0600, a directory nobody else writes). No dir, or no file: nil and no error.
func ReadOverlay(dir string, uid uint32) (*File, error) {
	if dir == "" {
		return nil, nil
	}
	p := filepath.Join(dir, OverlayName)
	if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return Load(p, uid)
}

// ReadPending returns the pending record, or nil when there is none.
func ReadPending(dir string) (*Pending, error) {
	b, err := os.ReadFile(filepath.Join(dir, PendingName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Pending
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s is not readable", PendingName)
	}
	return &p, nil
}

func ensureSettingsDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errors.New("settings.dir must be an absolute canonical path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("settings.dir must be a directory of mode 0700")
	}
	return nil
}

// writeAtomic writes a new 0600 file beside path and renames it over path.
func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ApplyOverlay is the write path: the body must parse and carry only keys of the closed list and none the operator locked; the previous overlay goes to overlay.prev, the new one is written as
// overlay.next, the record as pending.json, and only then does overlay.next become the overlay. window is the time to keep it. A second change while one is pending is refused.
func ApplyOverlay(dir string, body []byte, locked []string, who string, now time.Time, window time.Duration) error {
	f, err := Parse(body)
	if err != nil {
		return err
	}
	if err := CheckOverlay(f); err != nil {
		return err
	}
	if err := CheckLocked(f, locked); err != nil {
		return err
	}
	if err := ensureSettingsDir(dir); err != nil {
		return err
	}
	if p, err := ReadPending(dir); err != nil || p != nil {
		if err != nil {
			return err
		}
		return ErrChangePending
	}
	cur := filepath.Join(dir, OverlayName)
	old, rerr := os.ReadFile(cur)
	had := rerr == nil
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return rerr
	}
	if had {
		if err := writeAtomic(filepath.Join(dir, OverlayPrev), old); err != nil {
			return err
		}
	} else {
		os.Remove(filepath.Join(dir, OverlayPrev))
	}
	if err := writeAtomic(filepath.Join(dir, OverlayNext), body); err != nil {
		return err
	}
	rec, _ := json.Marshal(Pending{HadPrev: had, At: now.UTC().Format(time.RFC3339), Deadline: now.Add(window).UTC().Format(time.RFC3339), Who: who})
	if err := writeAtomic(filepath.Join(dir, PendingName), rec); err != nil {
		return err
	}
	return os.Rename(filepath.Join(dir, OverlayNext), cur)
}

// KeepOverlay is the owner's keep: the record goes, the previous overlay stays as the last known one.
func KeepOverlay(dir string) error {
	err := os.Remove(filepath.Join(dir, PendingName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// PutBack restores the previous overlay (or none) and drops the record. It reports whether there was a change to put back. It is what runs before a start that would be refused.
func PutBack(dir string) (bool, error) {
	p, err := ReadPending(dir)
	if err != nil {
		return false, err
	}
	if p == nil {
		return false, nil
	}
	cur, prev := filepath.Join(dir, OverlayName), filepath.Join(dir, OverlayPrev)
	if p.HadPrev {
		if err := os.Rename(prev, cur); err != nil {
			return false, err
		}
	} else if err := os.Remove(cur); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	os.Remove(filepath.Join(dir, OverlayNext))
	return true, os.Remove(filepath.Join(dir, PendingName))
}

// CheckLocked refuses an overlay that carries a key the operator locked (console.locked_keys in his file or environment). It names keys, never values.
func CheckLocked(o *File, locked []string) error {
	if o == nil || len(locked) == 0 {
		return nil
	}
	set := map[string]bool{}
	for _, l := range locked {
		set[strings.TrimSpace(l)] = true
	}
	var bad []string
	for p := range o.Values {
		if set[p] {
			bad = append(bad, p)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return fmt.Errorf("the overlay carries a key the operator locked (console.locked_keys): %s", strings.Join(bad, ", "))
}
