package overlay

// ADR-038 W1 (section 6.4): workspaces.json, the record of the workspaces a provider created. A SEPARATE strict file, version 1, beside the
// overlay's other files, under the same overlay.lock and overlayMu, with a private temporary file, fsync, rename and directory fsync, and its own
// bounds, exactly the discipline of deleted.json. It lives in workspace.state_dir (an overlay directory of its own), so an older binary that
// opens that directory sees only a file it does not know and ignores it: a rollback keeps host mode working. A file that is invalid is an
// error, never an empty state: every workspace operation that depends on it refuses (fail closed); a host root never reads it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// WorkspacesFileName is the record of provider-created workspaces.
	WorkspacesFileName = "workspaces.json"
	// MaxWorkspaceRecords and MaxWorkspacesBytes bound the file. A record is not evictable: a put past the count is a refusal.
	MaxWorkspaceRecords     = 256
	MaxWorkspacesBytes      = 256 << 10
	workspacesFormatVersion = 1
)

// WorkspaceRecord is one workspace: its ID, template, root, worker, state, timestamps and the receipt of its export (opaque, empty until archived).
type WorkspaceRecord struct {
	ID        string
	Template  string
	Root      string
	Worker    string
	State     string
	CreatedAt time.Time
	UpdatedAt time.Time
	Receipt   string
}

type workspaceEntry struct {
	ID        string `json:"id"`
	Template  string `json:"template"`
	Root      string `json:"root"`
	Worker    string `json:"worker"`
	State     string `json:"state"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Receipt   string `json:"receipt"`
}

type workspacesFile struct {
	Version    int              `json:"version"`
	Workspaces []workspaceEntry `json:"workspaces"`
}

var (
	wsIDPattern       = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)
	wsTemplatePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	wsReceiptPattern  = regexp.MustCompile(`^[A-Za-z0-9._:/+=-]{0,256}$`)
	wsStates          = map[string]bool{"creating": true, "running": true, "stopped": true, "dormant": true, "deleted": true, "failed": true}
)

func validWorkspaceRecord(r WorkspaceRecord) error {
	switch {
	case !wsIDPattern.MatchString(r.ID):
		return errors.New("bad workspace ID")
	case !wsTemplatePattern.MatchString(r.Template):
		return errors.New("bad template name")
	case !filepath.IsAbs(r.Root) || filepath.Clean(r.Root) != r.Root || len(r.Root) > 4096 || strings.ContainsAny(r.Root, "\x00\n"):
		return errors.New("bad root")
	case !validWorkspaceWorker(r.Worker):
		return errors.New("bad worker")
	case !wsStates[r.State]:
		return errors.New("bad state")
	case r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() || r.UpdatedAt.Before(r.CreatedAt):
		return errors.New("bad time")
	case !wsReceiptPattern.MatchString(r.Receipt):
		return errors.New("bad receipt")
	}
	return nil
}

func validWorkspaceWorker(w string) bool {
	if len(w) > 64 {
		return false
	}
	for _, c := range w {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// WorkspaceRecords reads workspaces.json now (no cache) under overlayMu, sorted by ID. A missing file is the empty state; anything invalid is an error.
func (s *Store) WorkspaceRecords() ([]WorkspaceRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), WriteBound)
	defer cancel()
	if err := s.lockDeleted(ctx); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	recs, err := s.readWorkspacesLocked()
	if err != nil {
		return nil, err
	}
	return sortedWorkspaces(recs), nil
}

// PutWorkspace inserts or replaces a record by ID. The process must hold the overlay write role; an invalid file or record is a refusal that changes nothing.
func (s *Store) PutWorkspace(ctx context.Context, r WorkspaceRecord) error {
	if err := validWorkspaceRecord(r); err != nil {
		return fail(KindInvalidID, "not a valid workspace record: "+err.Error(), nil)
	}
	r.CreatedAt, r.UpdatedAt = r.CreatedAt.UTC().Truncate(time.Second), r.UpdatedAt.UTC().Truncate(time.Second)
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		if _, ok := recs[r.ID]; !ok && len(recs) >= MaxWorkspaceRecords {
			return false, fail(KindLimit, "workspaces.json is at its record bound", nil)
		}
		recs[r.ID] = r
		return true, nil
	})
}

// RemoveWorkspace removes a record; an absent record is a no-op (nothing is written).
func (s *Store) RemoveWorkspace(ctx context.Context, id string) error {
	if !wsIDPattern.MatchString(id) {
		return fail(KindInvalidID, "not a workspace ID", nil)
	}
	return s.changeWorkspaces(ctx, func(recs map[string]WorkspaceRecord) (bool, error) {
		if _, ok := recs[id]; !ok {
			return false, nil
		}
		delete(recs, id)
		return true, nil
	})
}

func (s *Store) changeWorkspaces(ctx context.Context, f func(map[string]WorkspaceRecord) (bool, error)) error {
	if err := s.lockDeleted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if !s.canWrite {
		return fail(KindUnavailable, "this process does not hold the overlay write role", nil)
	}
	recs, err := s.readWorkspacesLocked()
	if err != nil {
		return err
	}
	write, err := f(recs)
	if err != nil || !write {
		return err
	}
	return s.writeWorkspacesLocked(recs)
}

func sortedWorkspaces(recs map[string]WorkspaceRecord) []WorkspaceRecord {
	out := make([]WorkspaceRecord, 0, len(recs))
	for _, r := range recs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) readWorkspacesLocked() (map[string]WorkspaceRecord, error) {
	recs := map[string]WorkspaceRecord{}
	li, err := s.root.Lstat(WorkspacesFileName)
	if errors.Is(err, os.ErrNotExist) {
		return recs, nil
	}
	if err != nil {
		return nil, fail(KindUnavailable, "workspaces.json cannot be inspected", err)
	}
	if li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() || li.Mode().Perm() != 0o600 || !ownedByUs(li) || nlink(li) != 1 {
		return nil, fail(KindUnavailable, "workspaces.json must be a private regular single-link file owned by the service user", nil)
	}
	if li.Size() > MaxWorkspacesBytes {
		return nil, fail(KindUnavailable, "workspaces.json is over its size bound", nil)
	}
	f, err := s.root.Open(WorkspacesFileName)
	if err != nil {
		return nil, fail(KindUnavailable, "workspaces.json cannot be opened", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(fi, li) {
		return nil, fail(KindUnavailable, "workspaces.json was replaced while opening", nil)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxWorkspacesBytes+1))
	if err != nil || len(data) > MaxWorkspacesBytes {
		return nil, fail(KindUnavailable, "workspaces.json cannot be read within its bound", err)
	}
	if err := decodeWorkspaces(data, recs); err != nil {
		return nil, fail(KindUnavailable, "workspaces.json is invalid", err)
	}
	return recs, nil
}

func decodeWorkspaces(data []byte, recs map[string]WorkspaceRecord) error {
	if err := noDuplicateKeys(data); err != nil {
		return err
	}
	var raw workspacesFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	if raw.Version != workspacesFormatVersion || raw.Workspaces == nil {
		return errors.New("not version 1 with workspaces")
	}
	if len(raw.Workspaces) > MaxWorkspaceRecords {
		return errors.New("over its entry bound")
	}
	for _, e := range raw.Workspaces {
		c, err1 := time.Parse(timeLayout, e.CreatedAt)
		u, err2 := time.Parse(timeLayout, e.UpdatedAt)
		r := WorkspaceRecord{ID: e.ID, Template: e.Template, Root: e.Root, Worker: e.Worker, State: e.State, CreatedAt: c, UpdatedAt: u, Receipt: e.Receipt}
		if err1 != nil || err2 != nil || validWorkspaceRecord(r) != nil {
			return errors.New("bad entry")
		}
		if _, dup := recs[r.ID]; dup {
			return errors.New("duplicate workspace ID")
		}
		recs[r.ID] = r
	}
	return nil
}

func (s *Store) writeWorkspacesLocked(recs map[string]WorkspaceRecord) error {
	out := workspacesFile{Version: workspacesFormatVersion, Workspaces: make([]workspaceEntry, 0, len(recs))}
	for _, r := range sortedWorkspaces(recs) {
		out.Workspaces = append(out.Workspaces, workspaceEntry{ID: r.ID, Template: r.Template, Root: r.Root, Worker: r.Worker, State: r.State,
			CreatedAt: r.CreatedAt.UTC().Format(timeLayout), UpdatedAt: r.UpdatedAt.UTC().Format(timeLayout), Receipt: r.Receipt})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return fail(KindUnavailable, "encode workspaces.json", err)
	}
	if buf.Len() > MaxWorkspacesBytes {
		return fail(KindLimit, "workspaces.json would exceed its size bound", nil)
	}
	name, err := s.writeTmp(buf.Bytes())
	if err != nil {
		return err
	}
	if err := s.root.Rename(name, WorkspacesFileName); err != nil {
		_ = s.root.Remove(name)
		return fail(KindUnavailable, "workspaces.json rename failed; nothing changed", err)
	}
	if err := s.syncDir(); err != nil {
		return fail(KindUncertain, "directory fsync failed after the workspaces.json rename", err)
	}
	return nil
}

// noDuplicateKeys refuses an object with a repeated key at any depth (encoding/json keeps the last one silently).
func noDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	return scanDup(dec)
}

func scanDup(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			k, _ := kt.(string)
			if seen[k] {
				return errors.New("duplicate key")
			}
			seen[k] = true
			if err := scanDup(dec); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := scanDup(dec); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}
