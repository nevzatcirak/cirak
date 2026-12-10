package overlay

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ADR-036 S1 section 3.1: deleted.json beside the overlay (tombstones and delete_enabled_at), with the
// overlay's lock, atomic rename and fsync; overlay.json stays version 1.

func clockAt(t time.Time) Options { return Options{Writer: true, Now: func() time.Time { return t }} }

func TestDeleteEnabledAtIsWrittenOnceAndNeverMovesForward(t *testing.T) {
	dir := newDir(t)
	t0 := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	s, err := Open(dir, clockAt(t0))
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.DeleteState()
	if err != nil || len(st.EnabledAt) != 0 || len(st.Tombstones) != 0 {
		t.Fatalf("missing file: %+v %v", st, err)
	}
	if err := s.EnableDelete(context.Background(), []string{"/srv/a"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(t0.Add(72*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.EnableDelete(context.Background(), []string{"/srv/a", "/srv/b"}); err != nil {
		t.Fatal(err)
	}
	st, err = s2.DeleteState()
	if err != nil {
		t.Fatal(err)
	}
	if !st.EnabledAt["/srv/a"].Equal(t0) || !st.EnabledAt["/srv/b"].Equal(t0.Add(72*time.Hour)) {
		t.Fatalf("enabled_at: %v", st.EnabledAt)
	}
	fi, err := os.Lstat(filepath.Join(dir, DeletedFileName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("deleted.json: %v %v", fi, err)
	}
}

func TestTombstonesPersistAndLeaveOverlayJSONAtVersion1(t *testing.T) {
	dir := newDir(t)
	s := open(t, dir, true)
	if _, _, err := s.Archive(context.Background(), sid(1), "op"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Tombstone(context.Background(), []string{sid(1), sid(2)}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil || !bytes.Equal(before, after) || !bytes.Contains(after, []byte(`"version":1`)) {
		t.Fatalf("overlay.json changed by a tombstone: %s -> %s (%v)", before, after, err)
	}
	if !s.Tombstoned(sid(1)) || !s.Tombstoned(sid(2)) || s.Tombstoned(sid(3)) {
		t.Fatal("tombstone lookup")
	}
	s.Close()
	// A rollback (an older binary) only reads overlay.json; the new binary reads both again.
	r := open(t, dir, true)
	if ok, err := r.Archived(context.Background(), sid(1)); err != nil || !ok {
		t.Fatalf("overlay after restart: %v %v", ok, err)
	}
	if !r.Tombstoned(sid(2)) {
		t.Fatal("tombstone lost across a restart")
	}
}

func TestDeletedJSONFailuresAreErrorsNeverAnEmptyFile(t *testing.T) {
	for name, data := range map[string]string{
		"not json":      `{`,
		"unknown field": `{"version":1,"enabled":{},"tombstones":[],"extra":1}`,
		"wrong version": `{"version":2,"enabled":{},"tombstones":[]}`,
		"bad time":      `{"version":1,"enabled":{"/a":"yesterday"},"tombstones":[]}`,
		"bad id":        `{"version":1,"enabled":{},"tombstones":[{"session_id":"x","deleted_at":"2026-12-10T08:00:00Z"}]}`,
		"relative root": `{"version":1,"enabled":{"a":"2026-12-10T08:00:00Z"},"tombstones":[]}`,
		"trailing":      `{"version":1,"enabled":{},"tombstones":[]} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := newDir(t)
			if err := os.WriteFile(filepath.Join(dir, DeletedFileName), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			s := open(t, dir, true)
			if _, err := s.DeleteState(); err == nil {
				t.Fatal("a corrupt deleted.json read as a state")
			}
			if err := s.EnableDelete(context.Background(), []string{"/srv/a"}); err == nil {
				t.Fatal("EnableDelete over a corrupt file")
			}
			if err := s.Tombstone(context.Background(), []string{sid(1)}); err == nil {
				t.Fatal("Tombstone over a corrupt file")
			}
			if got, _ := os.ReadFile(filepath.Join(dir, DeletedFileName)); string(got) != data {
				t.Fatal("a corrupt file was overwritten")
			}
		})
	}
	t.Run("mode", func(t *testing.T) {
		dir := newDir(t)
		if err := os.WriteFile(filepath.Join(dir, DeletedFileName), []byte(`{"version":1,"enabled":{},"tombstones":[]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t, dir, true).DeleteState(); err == nil {
			t.Fatal("a 0644 deleted.json was accepted")
		}
	})
	t.Run("oversize", func(t *testing.T) {
		dir := newDir(t)
		big := append([]byte(`{"version":1,"enabled":{},"tombstones":[]}`), bytes.Repeat([]byte(" "), MaxDeletedBytes)...)
		if err := os.WriteFile(filepath.Join(dir, DeletedFileName), big, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t, dir, true).DeleteState(); err == nil {
			t.Fatal("an oversize deleted.json was accepted")
		}
	})
	t.Run("reader cannot write", func(t *testing.T) {
		dir := newDir(t)
		w := open(t, dir, true)
		r := open(t, dir, false)
		if err := r.EnableDelete(context.Background(), []string{"/srv/a"}); err == nil {
			t.Fatal("a reader wrote deleted.json")
		}
		if err := r.Tombstone(context.Background(), []string{sid(1)}); err == nil {
			t.Fatal("a reader wrote a tombstone")
		}
		_ = w
	})
}

func TestTombstonesAreBoundedOldestFirst(t *testing.T) {
	dir := newDir(t)
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	s, err := Open(dir, Options{Writer: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < MaxTombstones+5; i++ {
		now = now.Add(time.Second)
		if err := s.Tombstone(context.Background(), []string{sid(i)}); err != nil {
			t.Fatalf("tombstone %d: %v", i, err)
		}
	}
	st, err := s.DeleteState()
	if err != nil || len(st.Tombstones) != MaxTombstones {
		t.Fatalf("bound: %d %v", len(st.Tombstones), err)
	}
	if s.Tombstoned(sid(0)) || !s.Tombstoned(sid(MaxTombstones+4)) {
		t.Fatal("not the oldest dropped")
	}
}
