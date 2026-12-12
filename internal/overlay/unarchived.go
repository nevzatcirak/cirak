package overlay

// ADR-036 S3, review #1136 P2 (planner decision of task #1137): unarchived.json, beside overlay.json in the same directory,
// under the same overlay.lock, overlayMu, private temporary file, fsync, rename and directory fsync, with its own bounds.
// It records each operator's unarchive_session: the session id, the session's native time.updated at that moment (millisecond
// precision, as the native reports it) and when it was recorded. The idle auto-archive pass skips a session until its native
// time.updated moves past the recorded value, so an operator's decision is not undone by the next hourly pass.
//
// It is a label, never an authority: nothing reads it to grant anything; the pass only uses it to archive LESS. overlay.json is
// untouched and stays formatVersion 1. An unreadable, corrupt, oversize or wrongly owned file is an error, never an empty state:
// the pass then archives nothing, and an unarchive is refused before the overlay changes.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"time"
)

const (
	// UnarchivedFileName is the record of operators' unarchives.
	UnarchivedFileName = "unarchived.json"
	// MaxUnarchiveRecords bounds the record (the oldest recorded are dropped first); MaxUnarchivedBytes bounds the file.
	MaxUnarchiveRecords     = 1024
	MaxUnarchivedBytes      = 256 << 10
	unarchivedFormatVersion = 1
	maxNativeUpdatedMilli   = 1e15 // the same plausibility bound as the native reader (opencode.Session.UpdatedAt)
)

type unarchivedEntry struct {
	SessionID       string `json:"session_id"`
	NativeUpdatedMs int64  `json:"native_updated_ms"`
	UnarchivedAt    string `json:"unarchived_at"`
}

type unarchivedFile struct {
	Version  int               `json:"version"`
	Sessions []unarchivedEntry `json:"sessions"`
}

type unarchiveRecord struct {
	native time.Time
	at     time.Time
}

// UnarchiveRecords reads unarchived.json now (no cache) under overlayMu: session id -> the native time.updated recorded at its
// unarchive. A missing file is the empty record; anything invalid is an error.
func (s *Store) UnarchiveRecords() (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(context.Background(), WriteBound)
	defer cancel()
	if err := s.lockDeleted(ctx); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	recs, err := s.readUnarchivedLocked()
	if err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(recs))
	for id, r := range recs {
		out[id] = r.native
	}
	return out, nil
}

// RecordUnarchive records that id was unarchived while its native time.updated was nativeUpdated. The caller writes it BEFORE
// the overlay's unarchive, so a record that cannot be written leaves the session archived.
func (s *Store) RecordUnarchive(ctx context.Context, id string, nativeUpdated time.Time) error {
	if !ValidID(id) {
		return fail(KindInvalidID, "not a session ID", nil)
	}
	ms := nativeUpdated.UnixMilli()
	if ms <= 0 || ms > maxNativeUpdatedMilli {
		return fail(KindInvalidID, "not a plausible native time", nil)
	}
	if err := s.lockDeleted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if !s.canWrite {
		return fail(KindUnavailable, "this process does not hold the overlay write role", nil)
	}
	recs, err := s.readUnarchivedLocked()
	if err != nil {
		return err
	}
	recs[id] = unarchiveRecord{native: time.UnixMilli(ms).UTC(), at: s.now().UTC().Truncate(time.Second)}
	return s.writeUnarchivedLocked(recs)
}

func (s *Store) readUnarchivedLocked() (map[string]unarchiveRecord, error) {
	recs := map[string]unarchiveRecord{}
	li, err := s.root.Lstat(UnarchivedFileName)
	if errors.Is(err, os.ErrNotExist) {
		return recs, nil
	}
	if err != nil {
		return nil, fail(KindUnavailable, "unarchived.json cannot be inspected", err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() || li.Mode().Perm() != 0o600 || !ownedByUs(li) || nlink(li) != 1 {
		return nil, fail(KindUnavailable, "unarchived.json must be a private regular single-link file owned by the service user", nil)
	}
	if li.Size() > MaxUnarchivedBytes {
		return nil, fail(KindUnavailable, "unarchived.json is over its size bound", nil)
	}
	f, err := s.root.Open(UnarchivedFileName)
	if err != nil {
		return nil, fail(KindUnavailable, "unarchived.json cannot be opened", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(fi, li) {
		return nil, fail(KindUnavailable, "unarchived.json was replaced while opening", nil)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxUnarchivedBytes+1))
	if err != nil || len(data) > MaxUnarchivedBytes {
		return nil, fail(KindUnavailable, "unarchived.json cannot be read within its bound", err)
	}
	if err := decodeUnarchived(data, recs); err != nil {
		return nil, fail(KindUnavailable, "unarchived.json is invalid", err)
	}
	return recs, nil
}

func decodeUnarchived(data []byte, recs map[string]unarchiveRecord) error {
	var raw unarchivedFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	if raw.Version != unarchivedFormatVersion || raw.Sessions == nil {
		return errors.New("not version 1 with sessions")
	}
	if len(raw.Sessions) > MaxUnarchiveRecords {
		return errors.New("over its entry bound")
	}
	for _, e := range raw.Sessions {
		at, err := time.Parse(timeLayout, e.UnarchivedAt)
		if err != nil || !ValidID(e.SessionID) || e.NativeUpdatedMs <= 0 || e.NativeUpdatedMs > maxNativeUpdatedMilli {
			return errors.New("bad entry")
		}
		recs[e.SessionID] = unarchiveRecord{native: time.UnixMilli(e.NativeUpdatedMs).UTC(), at: at}
	}
	return nil
}

func (s *Store) writeUnarchivedLocked(recs map[string]unarchiveRecord) error {
	type item struct {
		id string
		r  unarchiveRecord
	}
	list := make([]item, 0, len(recs))
	for id, r := range recs {
		list = append(list, item{id, r})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].r.at.Equal(list[j].r.at) {
			return list[i].r.at.Before(list[j].r.at)
		}
		return list[i].id < list[j].id
	})
	if len(list) > MaxUnarchiveRecords {
		list = list[len(list)-MaxUnarchiveRecords:]
	}
	out := unarchivedFile{Version: unarchivedFormatVersion, Sessions: make([]unarchivedEntry, 0, len(list))}
	for _, it := range list {
		out.Sessions = append(out.Sessions, unarchivedEntry{SessionID: it.id, NativeUpdatedMs: it.r.native.UnixMilli(), UnarchivedAt: it.r.at.Format(timeLayout)})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return fail(KindUnavailable, "encode unarchived.json", err)
	}
	if buf.Len() > MaxUnarchivedBytes {
		return fail(KindLimit, "unarchived.json would exceed its size bound", nil)
	}
	name, err := s.writeTmp(buf.Bytes())
	if err != nil {
		return err
	}
	if err := s.root.Rename(name, UnarchivedFileName); err != nil {
		_ = s.root.Remove(name)
		return fail(KindUnavailable, "unarchived.json rename failed; nothing changed", err)
	}
	if err := s.syncDir(); err != nil {
		return fail(KindUncertain, "directory fsync failed after the unarchived.json rename", err)
	}
	return nil
}
