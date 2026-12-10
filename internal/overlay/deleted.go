package overlay

// ADR-036 S1 section 3.1: deleted.json, beside overlay.json in the same directory, under the same overlay.lock, overlayMu,
// atomic rename and fsync, with its own bounds. It holds two things:
//   - delete_enabled_at per lifecycle root: the first time this Bridge ran with the delete mode on that root (guard 5, D65 Q6 (a)).
//     It is written once and never moves forward;
//   - tombstones: the id and the deletion time of each session whose native deletion was PROVED (guard 12), so no stale copy is
//     shown. They are labels, never an authority.
//
// overlay.json is untouched and stays formatVersion 1, so a rollback to an older binary keeps the archive tools working and only
// ignores this file. Every failure here is fail-closed for the delete tools: an unreadable, corrupt, oversize or unwritable
// deleted.json is an error, never an empty state.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	// DeletedFileName is the file of tombstones and delete_enabled_at.
	DeletedFileName = "deleted.json"
	// MaxDeletedBytes bounds the file; MaxTombstones bounds the tombstone list (the oldest are dropped first: a tombstone only
	// hides a stale copy of a session whose native row is already gone).
	MaxDeletedBytes      = 256 << 10
	MaxTombstones        = 512
	maxDeleteRoots       = 64
	deletedFormatVersion = 1
)

// DeleteState is the content of deleted.json.
type DeleteState struct {
	EnabledAt  map[string]time.Time
	Tombstones map[string]time.Time
}

type deletedTomb struct {
	SessionID string `json:"session_id"`
	DeletedAt string `json:"deleted_at"`
}

type deletedFile struct {
	Version    int               `json:"version"`
	Enabled    map[string]string `json:"enabled"`
	Tombstones []deletedTomb     `json:"tombstones"`
}

// lockDeleted takes overlayMu within ctx (a hung overlay write must not hang a delete call forever).
func (s *Store) lockDeleted(ctx context.Context) error {
	for !s.mu.TryLock() {
		select {
		case <-ctx.Done():
			return fail(KindTimeout, "a previous overlay write has not returned", ctx.Err())
		case <-time.After(2 * time.Millisecond):
		}
	}
	if s.closed.Load() {
		s.mu.Unlock()
		return fail(KindUnavailable, "the overlay store is closed", nil)
	}
	return nil
}

// DeleteState reads deleted.json now (no cache) under overlayMu. A missing file is the empty state; anything invalid is an error.
func (s *Store) DeleteState() (DeleteState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), WriteBound)
	defer cancel()
	if err := s.lockDeleted(ctx); err != nil {
		return DeleteState{}, err
	}
	defer s.mu.Unlock()
	return s.readDeletedLocked()
}

func (s *Store) readDeletedLocked() (DeleteState, error) {
	st := DeleteState{EnabledAt: map[string]time.Time{}, Tombstones: map[string]time.Time{}}
	li, err := s.root.Lstat(DeletedFileName)
	if errors.Is(err, os.ErrNotExist) {
		s.publishTombs(st.Tombstones)
		return st, nil
	}
	if err != nil {
		return st, fail(KindUnavailable, "deleted.json cannot be inspected", err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() || li.Mode().Perm() != 0o600 || !ownedByUs(li) || nlink(li) != 1 {
		return st, fail(KindUnavailable, "deleted.json must be a private regular single-link file owned by the service user", nil)
	}
	if li.Size() > MaxDeletedBytes {
		return st, fail(KindUnavailable, "deleted.json is over its size bound", nil)
	}
	f, err := s.root.Open(DeletedFileName)
	if err != nil {
		return st, fail(KindUnavailable, "deleted.json cannot be opened", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(fi, li) {
		return st, fail(KindUnavailable, "deleted.json was replaced while opening", nil)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxDeletedBytes+1))
	if err != nil || len(data) > MaxDeletedBytes {
		return st, fail(KindUnavailable, "deleted.json cannot be read within its bound", err)
	}
	if err := decodeDeleted(data, &st); err != nil {
		return st, fail(KindUnavailable, "deleted.json is invalid", err)
	}
	s.publishTombs(st.Tombstones)
	return st, nil
}

func decodeDeleted(data []byte, st *DeleteState) error {
	var raw deletedFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	if raw.Version != deletedFormatVersion || raw.Enabled == nil || raw.Tombstones == nil {
		return errors.New("not version 1 with enabled and tombstones")
	}
	if len(raw.Enabled) > maxDeleteRoots || len(raw.Tombstones) > MaxTombstones {
		return errors.New("over its entry bounds")
	}
	for root, v := range raw.Enabled {
		t, err := time.Parse(timeLayout, v)
		if err != nil || !filepath.IsAbs(root) || filepath.Clean(root) != root {
			return fmt.Errorf("bad delete_enabled_at entry")
		}
		st.EnabledAt[root] = t
	}
	for _, tb := range raw.Tombstones {
		t, err := time.Parse(timeLayout, tb.DeletedAt)
		if err != nil || !ValidID(tb.SessionID) {
			return fmt.Errorf("bad tombstone")
		}
		st.Tombstones[tb.SessionID] = t
	}
	return nil
}

func (s *Store) publishTombs(m map[string]time.Time) {
	cp := make(map[string]time.Time, len(m))
	for k, v := range m {
		cp[k] = v
	}
	s.tombSet.Store(&cp)
}

// writeDeletedLocked writes st with the overlay's write discipline: a private temporary file, fsync, rename, directory fsync.
func (s *Store) writeDeletedLocked(st DeleteState) error {
	if !s.canWrite {
		return fail(KindUnavailable, "this process does not hold the overlay write role", nil)
	}
	out := deletedFile{Version: deletedFormatVersion, Enabled: map[string]string{}, Tombstones: []deletedTomb{}}
	for root, t := range st.EnabledAt {
		out.Enabled[root] = t.UTC().Format(timeLayout)
	}
	type tomb struct {
		id string
		at time.Time
	}
	list := make([]tomb, 0, len(st.Tombstones))
	for id, at := range st.Tombstones {
		list = append(list, tomb{id, at})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].at.Equal(list[j].at) {
			return list[i].at.Before(list[j].at)
		}
		return list[i].id < list[j].id
	})
	if len(list) > MaxTombstones {
		list = list[len(list)-MaxTombstones:]
	}
	kept := map[string]time.Time{}
	for _, tb := range list {
		out.Tombstones = append(out.Tombstones, deletedTomb{SessionID: tb.id, DeletedAt: tb.at.UTC().Format(timeLayout)})
		kept[tb.id] = tb.at
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return fail(KindUnavailable, "encode deleted.json", err)
	}
	if buf.Len() > MaxDeletedBytes {
		return fail(KindLimit, "deleted.json would exceed its size bound", nil)
	}
	name, err := s.writeTmp(buf.Bytes())
	if err != nil {
		return err
	}
	if err := s.root.Rename(name, DeletedFileName); err != nil {
		_ = s.root.Remove(name)
		return fail(KindUnavailable, "deleted.json rename failed; nothing changed", err)
	}
	if err := s.syncDir(); err != nil {
		return fail(KindUncertain, "directory fsync failed after the deleted.json rename", err)
	}
	s.publishTombs(kept)
	return nil
}

// EnableDelete records delete_enabled_at = now for every root that has none (ADR-036 guard 5). A stored time never moves forward.
// It is called once at startup for the roots with the delete mode; an error leaves delete refused for those roots.
func (s *Store) EnableDelete(ctx context.Context, roots []string) error {
	if err := s.lockDeleted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	st, err := s.readDeletedLocked()
	if err != nil {
		return err
	}
	if !s.canWrite {
		return fail(KindUnavailable, "this process does not hold the overlay write role", nil)
	}
	changed := false
	now := s.now().UTC().Truncate(time.Second)
	for _, r := range roots {
		if !filepath.IsAbs(r) || filepath.Clean(r) != r {
			return fail(KindInvalidID, "a lifecycle root must be absolute and clean", nil)
		}
		if _, ok := st.EnabledAt[r]; !ok {
			st.EnabledAt[r], changed = now, true
		}
	}
	if len(st.EnabledAt) > maxDeleteRoots {
		return fail(KindLimit, "too many delete roots", nil)
	}
	if !changed {
		return nil
	}
	return s.writeDeletedLocked(st)
}

// Tombstone records the proved deletion of ids at now.
func (s *Store) Tombstone(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if !ValidID(id) {
			return fail(KindInvalidID, "not a session ID", nil)
		}
	}
	if err := s.lockDeleted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	st, err := s.readDeletedLocked()
	if err != nil {
		return err
	}
	now := s.now().UTC().Truncate(time.Second)
	for _, id := range ids {
		st.Tombstones[id] = now
	}
	return s.writeDeletedLocked(st)
}

// Tombstoned reports whether id has a tombstone in the last state read or written by this process. No I/O; an unread file reads as
// no tombstone (the native row is the authority: a tombstone only hides a stale copy).
func (s *Store) Tombstoned(id string) bool {
	m := s.tombSet.Load()
	if m == nil {
		_, _ = s.DeleteState()
		if m = s.tombSet.Load(); m == nil {
			return false
		}
	}
	_, ok := (*m)[id]
	return ok
}
