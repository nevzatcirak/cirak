package loginstate

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// FIX-2197 (task #2206): the reviews #2201 and #2199 of PR #2197.

// A gate's write that began before a reset must not land after it (R2199 P2-1: undone in 377 of 400 trials, R2201 P3-1).
func TestAResetIsNotUndoneByAWriteOfAnotherProcessThatBeganBeforeIt(t *testing.T) {
	gate, now := newStore(t)
	shell := &Store{Path: gate.Path, Now: func() time.Time { return *now }}
	st := set(dig1, "alice")
	if err := gate.Test(st, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := gate.On(st); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	done := make(chan error, 1)
	gate.afterRead = func() { // the gate has read the record (on) and is about to write it back
		gate.afterRead = nil
		wg.Add(1)
		go func() { defer wg.Done(); done <- shell.Reset() }()
		time.Sleep(150 * time.Millisecond) // the shell's reset runs now, in the middle of the gate's read-change-write
	}
	if err := gate.Test(st, "alice"); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := <-done; err != nil {
		t.Fatalf("reset: %v", err)
	}
	r, err := shell.Read()
	if err != nil || !r.Forced || r.State != Draft || SignIn(r, st) {
		t.Fatalf("the reset was undone: %+v %v", r, err)
	}
}

// Even where the lock cannot be taken, the reset reads the file back and writes itself again when a late write took its mark away.
func TestAResetReadsBackAndWritesAgainWhenALateWriteTookItsMark(t *testing.T) {
	s, _ := newStore(t)
	st := set(dig1, "alice")
	_ = s.Test(st, "alice")
	_ = s.On(st)
	_ = os.Remove(s.Path + ".lock")
	if err := os.Mkdir(s.Path+".lock", 0o700); err != nil { // the lock file cannot be opened: the reset goes on without it
		t.Fatal(err)
	}
	late := &Store{Path: s.Path, Now: s.Now}
	old, _ := s.Read()
	n := 0
	syncDir = func(string) error { // after the reset's first rename, a late writer puts the old record back
		n++
		if n == 1 {
			_ = late.write(old)
		}
		return nil
	}
	t.Cleanup(func() { syncDir = realSyncDir })
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Read(); !r.Forced || SignIn(r, st) {
		t.Fatalf("the late write won: %+v", r)
	}
	if n < 2 {
		t.Fatalf("the reset did not write again (%d writes)", n)
	}
}

func TestEveryWriteMakesItsRenameDurable(t *testing.T) {
	s, _ := newStore(t)
	var dirs []string
	syncDir = func(d string) error { dirs = append(dirs, d); return nil }
	t.Cleanup(func() { syncDir = realSyncDir })
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || dirs[0] != strings.TrimSuffix(s.Path, "/login-state.json") {
		t.Fatalf("directory syncs: %v", dirs)
	}
	syncDir = func(string) error { return os.ErrPermission }
	if err := s.Reset(); err == nil {
		t.Fatal("a rename that could not be made durable was reported as done")
	}
}

func TestTheLockFileIsPrivateAndALockedFileMakesAWriterWaitAndThenGiveUp(t *testing.T) {
	s, _ := newStore(t)
	st := set(dig1, "alice")
	un, err := s.flock()
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(s.Path + ".lock")
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file: %v %v", fi, err)
	}
	other := &Store{Path: s.Path, Now: s.Now}
	t0 := time.Now()
	if err := other.Test(st, "alice"); err != ErrBusy {
		t.Fatalf("a writer behind a held lock: %v", err)
	}
	if time.Since(t0) < lockWait-100*time.Millisecond {
		t.Fatalf("gave up after %v", time.Since(t0))
	}
	if _, err := other.NewTicket(); err != ErrBusy {
		t.Fatalf("ticket behind a held lock: %v", err)
	}
	if err := other.TakeTicket(strings.Repeat("a", 32)); err != ErrNoTicket {
		t.Fatalf("a spent ticket behind a held lock must fail closed: %v", err)
	}
	un()
	if err := other.Test(st, "alice"); err != nil {
		t.Fatalf("after the release: %v", err)
	}
}

func TestAnAuditLineHasClosedFieldsAndNeverTheTicketOrAnOpenWord(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Audit(ActionReset, OutcomeDone, nil, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.Audit(ActionOn, OutcomeRefused, ErrNotTested, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.Audit(ActionOff, OutcomeRefused, os.ErrPermission, 7); err != nil { // an error of another package: no text of it
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path + ".audit")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines: %q", b)
	}
	want := []map[string]any{
		{"t": "2026-12-28T10:00:00Z", "event": "console_login", "action": "reset", "outcome": "done", "uid": float64(1000)},
		{"t": "2026-12-28T10:00:00Z", "event": "console_login", "action": "on", "outcome": "refused", "reason": "login_not_tested", "uid": float64(1000)},
		{"t": "2026-12-28T10:00:00Z", "event": "console_login", "action": "off", "outcome": "refused", "reason": "error", "uid": float64(7)},
	}
	for i, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil || len(m) != len(want[i]) {
			t.Fatalf("line %d: %q", i, l)
		}
		for k, v := range want[i] {
			if m[k] != v {
				t.Errorf("line %d field %s = %v, want %v", i, k, m[k], v)
			}
		}
	}
	if fi, _ := os.Stat(s.Path + ".audit"); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if err := s.Audit("anything", OutcomeDone, nil, 1); err == nil {
		t.Error("an open action was written")
	}
	if err := s.Audit(ActionOn, "maybe", nil, 1); err == nil {
		t.Error("an open outcome was written")
	}
}

func TestTheAuditFileIsKeptSmallAndRefusesALinkOrAWorldReadableFile(t *testing.T) {
	s, _ := newStore(t)
	big := strings.Repeat("x", maxAudit+1)
	if err := os.WriteFile(s.Path+".audit", []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Audit(ActionReset, OutcomeDone, nil, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Path + ".audit.1"); err != nil {
		t.Fatalf("the full file was not moved aside: %v", err)
	}
	if fi, _ := os.Stat(s.Path + ".audit"); fi.Size() > 200 {
		t.Fatalf("the new file holds %d bytes", fi.Size())
	}
	os.Remove(s.Path + ".audit")
	if err := os.Symlink(s.Path+".elsewhere", s.Path+".audit"); err != nil {
		t.Fatal(err)
	}
	if err := s.Audit(ActionReset, OutcomeDone, nil, 1); err == nil {
		t.Fatal("an audit line followed a link")
	}
	os.Remove(s.Path + ".audit")
	if err := os.WriteFile(s.Path+".audit", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Audit(ActionReset, OutcomeDone, nil, 1); err == nil {
		t.Fatal("an audit line went into a world-readable file")
	}
}
