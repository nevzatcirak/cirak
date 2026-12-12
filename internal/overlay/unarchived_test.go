package overlay

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ADR-036 S3, review #1136 P2: unarchived.json beside the overlay records an operator's unarchive with the session's native
// time.updated at that moment, so the idle auto-archive pass leaves the session alone until its native time moves.

func TestUnarchiveRecordRoundTrip(t *testing.T) {
	dir := newDir(t)
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	s, err := Open(dir, clockAt(t0))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.UnarchiveRecords()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing file: %v %v", got, err)
	}
	native := t0.Add(-20*24*time.Hour + 123*time.Millisecond)
	if err := s.RecordUnarchive(context.Background(), "opencode:ses_a", native); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err = s2.UnarchiveRecords()
	if err != nil || !got["opencode:ses_a"].Equal(native) {
		t.Fatalf("read back: %v %v (millisecond precision kept)", got, err)
	}
	// the overlay itself is untouched and stays version 1
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		t.Fatal("recording an unarchive wrote overlay.json")
	}
	fi, err := os.Lstat(filepath.Join(dir, UnarchivedFileName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", fi, err)
	}
}

func TestUnarchiveRecordRefusesAnInvalidFileAndBadInput(t *testing.T) {
	for name, body := range map[string]string{
		"version":  `{"version":2,"sessions":[]}`,
		"unknown":  `{"version":1,"sessions":[],"x":1}`,
		"bad id":   `{"version":1,"sessions":[{"session_id":"x","native_updated_ms":1,"unarchived_at":"2026-12-12T09:00:00Z"}]}`,
		"bad time": `{"version":1,"sessions":[{"session_id":"opencode:ses_a","native_updated_ms":-1,"unarchived_at":"2026-12-12T09:00:00Z"}]}`,
		"trailing": `{"version":1,"sessions":[]} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := newDir(t)
			s, err := Open(dir, clockAt(time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := os.WriteFile(filepath.Join(dir, UnarchivedFileName), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.UnarchiveRecords(); err == nil {
				t.Fatal("an invalid unarchived.json read as a state")
			}
			if err := s.RecordUnarchive(context.Background(), "opencode:ses_b", time.Now()); err == nil {
				t.Fatal("a record was written over an invalid file")
			}
		})
	}
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RecordUnarchive(context.Background(), "not-an-id", time.Now()); err == nil {
		t.Fatal("an invalid id was recorded")
	}
	if err := os.WriteFile(filepath.Join(dir, UnarchivedFileName), []byte(`{"version":1,"sessions":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UnarchiveRecords(); err == nil {
		t.Fatal("a world-readable unarchived.json was accepted")
	}
}

func TestUnarchiveRecordIsBoundedOldestFirst(t *testing.T) {
	dir := newDir(t)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	s, err := Open(dir, Options{Writer: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < MaxUnarchiveRecords+2; i++ {
		now = now.Add(time.Second)
		if err := s.RecordUnarchive(context.Background(), fmt.Sprintf("opencode:ses_%026d", i), now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.UnarchiveRecords()
	if err != nil || len(got) != MaxUnarchiveRecords {
		t.Fatalf("%d records, %v", len(got), err)
	}
	if _, ok := got[fmt.Sprintf("opencode:ses_%026d", 0)]; ok {
		t.Fatal("the oldest record was kept over the bound")
	}
	if _, ok := got[fmt.Sprintf("opencode:ses_%026d", MaxUnarchiveRecords+1)]; !ok {
		t.Fatal("the newest record was dropped")
	}
}

func TestUnarchiveRecordNeedsTheWriteRole(t *testing.T) {
	dir := newDir(t)
	w, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	r, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.RecordUnarchive(context.Background(), "opencode:ses_a", time.Now()); err == nil {
		t.Fatal("a reader wrote unarchived.json")
	}
}
