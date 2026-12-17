package overlay

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-038 W1 (section 6.4): workspaces.json, a separate strict file, version 1, beside the overlay's files, under the overlay's lock, with an atomic rename,
// fsync and bounds. An older binary never reads it (the overlay of the earlier code ignores a file it does not know).

const wsA = "ws_abcdefghijklmnopqrstuvwxyz"
const wsB = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"

func wsRec(id string) WorkspaceRecord {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	return WorkspaceRecord{ID: id, Template: "go-worker", Root: "/srv/work/proj", Worker: "w1", State: "running", CreatedAt: t0, UpdatedAt: t0.Add(time.Minute), Receipt: ""}
}

func TestWorkspaceRecordsRoundTrip(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.WorkspaceRecords()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing file: %v %v", got, err)
	}
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, wsRec(wsB)); err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(ctx, wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	// replace by ID
	r := wsRec(wsA)
	r.State = "stopped"
	r.Receipt = "rcpt-0123456789abcdef"
	if err := s.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err = s2.WorkspaceRecords()
	if err != nil || len(got) != 2 || got[0].ID != wsA || got[1].ID != wsB || got[0].State != "stopped" || got[0].Receipt != "rcpt-0123456789abcdef" || !got[0].CreatedAt.Equal(r.CreatedAt) {
		t.Fatalf("read back %+v %v", got, err)
	}
	fi, err := os.Lstat(filepath.Join(dir, WorkspacesFileName))
	if err != nil || fi.Mode().Perm() != 0o600 || WorkspacesFileName != "workspaces.json" {
		t.Fatalf("file: %v %v", fi, err)
	}
	if err := s2.RemoveWorkspace(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.WorkspaceRecords(); len(got) != 1 || got[0].ID != wsB {
		t.Fatalf("after remove %+v", got)
	}
	if err := s2.RemoveWorkspace(ctx, wsA); err != nil {
		t.Fatalf("removing an absent record is a no-op: %v", err)
	}
	// the overlay itself is untouched
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		t.Fatal("a workspace record wrote overlay.json")
	}
}

// Anything invalid in the file is an error, never an empty state: the workspace operations that depend on it refuse (fail closed).
func TestWorkspaceRecordsRefuseAnInvalidFile(t *testing.T) {
	ok := `{"id":"` + wsA + `","template":"go-worker","root":"/srv/work/proj","worker":"","state":"running","created_at":"2026-12-12T09:00:00Z","updated_at":"2026-12-12T09:00:00Z","receipt":""}`
	for name, body := range map[string]string{
		"version":        `{"version":2,"workspaces":[]}`,
		"no version":     `{"workspaces":[]}`,
		"unknown":        `{"version":1,"workspaces":[],"x":1}`,
		"unknown field":  `{"version":1,"workspaces":[` + strings.Replace(ok, `"receipt":""`, `"receipt":"","x":1`, 1) + `]}`,
		"duplicate key":  `{"version":1,"version":1,"workspaces":[]}`,
		"duplicate id":   `{"version":1,"workspaces":[` + ok + `,` + ok + `]}`,
		"null list":      `{"version":1,"workspaces":null}`,
		"trailing":       `{"version":1,"workspaces":[]} {}`,
		"empty":          ``,
		"not json":       `nope`,
		"bad id":         `{"version":1,"workspaces":[` + strings.Replace(ok, wsA, "ws_x", 1) + `]}`,
		"bad template":   `{"version":1,"workspaces":[` + strings.Replace(ok, "go-worker", "Go Worker", 1) + `]}`,
		"no template":    `{"version":1,"workspaces":[` + strings.Replace(ok, `"go-worker"`, `""`, 1) + `]}`,
		"relative root":  `{"version":1,"workspaces":[` + strings.Replace(ok, "/srv/work/proj", "srv/work", 1) + `]}`,
		"unclean root":   `{"version":1,"workspaces":[` + strings.Replace(ok, "/srv/work/proj", "/srv/../proj", 1) + `]}`,
		"bad state":      `{"version":1,"workspaces":[` + strings.Replace(ok, `"running"`, `"flying"`, 1) + `]}`,
		"bad time":       `{"version":1,"workspaces":[` + strings.Replace(ok, "2026-12-12T09:00:00Z", "yesterday", 1) + `]}`,
		"bad worker":     `{"version":1,"workspaces":[` + strings.Replace(ok, `"worker":""`, `"worker":"a\nb"`, 1) + `]}`,
		"long receipt":   `{"version":1,"workspaces":[` + strings.Replace(ok, `"receipt":""`, `"receipt":"`+strings.Repeat("r", 257)+`"`, 1) + `]}`,
		"receipt bytes":  `{"version":1,"workspaces":[` + strings.Replace(ok, `"receipt":""`, `"receipt":"a b"`, 1) + `]}`,
		"too many":       manyRecords(MaxWorkspaceRecords + 1),
		"updated before": `{"version":1,"workspaces":[` + strings.Replace(ok, `"updated_at":"2026-12-12T09:00:00Z"`, `"updated_at":"2026-12-12T08:00:00Z"`, 1) + `]}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := newDir(t)
			s, err := Open(dir, clockAt(time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := s.WorkspaceRecords(); err == nil {
				t.Fatalf("an invalid workspaces.json read as a state: %+v", got)
			}
			if err := s.PutWorkspace(context.Background(), wsRec(wsB)); err == nil {
				t.Fatal("a put went through an invalid file")
			}
			if err := s.RemoveWorkspace(context.Background(), wsB); err == nil {
				t.Fatal("a remove went through an invalid file")
			}
			b, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
			if string(b) != body {
				t.Fatal("an invalid file was rewritten")
			}
		})
	}
}

func manyRecords(n int) string {
	var b strings.Builder
	b.WriteString(`{"version":1,"workspaces":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		d := []byte("aaaa")
		for k, v := 3, i; k >= 0; k, v = k-1, v/6 {
			d[k] = byte('a' + v%6)
		}
		id := "ws_" + strings.Repeat("c", 22) + string(d)
		b.WriteString(`{"id":"` + id + `","template":"go-worker","root":"/srv/work/proj","worker":"","state":"running","created_at":"2026-12-12T09:00:00Z","updated_at":"2026-12-12T09:00:00Z","receipt":""}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

func TestWorkspaceRecordsRefuseABadFileModeOwnerLinkAndSize(t *testing.T) {
	body := `{"version":1,"workspaces":[]}`
	t.Run("mode", func(t *testing.T) {
		dir := newDir(t)
		s, _ := Open(dir, clockAt(time.Now()))
		defer s.Close()
		if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(filepath.Join(dir, WorkspacesFileName), 0o644)
		if _, err := s.WorkspaceRecords(); err == nil {
			t.Fatal("a 0644 file was read")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir := newDir(t)
		s, _ := Open(dir, clockAt(time.Now()))
		defer s.Close()
		target := filepath.Join(t.TempDir(), "elsewhere.json")
		if err := os.WriteFile(target, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, WorkspacesFileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.WorkspaceRecords(); err == nil {
			t.Fatal("a symbolic link was read")
		}
	})
	t.Run("hard link", func(t *testing.T) {
		dir := newDir(t)
		s, _ := Open(dir, clockAt(time.Now()))
		defer s.Close()
		p := filepath.Join(dir, WorkspacesFileName)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(p, filepath.Join(dir, "other")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.WorkspaceRecords(); err == nil {
			t.Fatal("a file with two links was read")
		}
	})
	t.Run("size", func(t *testing.T) {
		dir := newDir(t)
		s, _ := Open(dir, clockAt(time.Now()))
		defer s.Close()
		big := `{"version":1,"workspaces":[],"pad":"` + strings.Repeat("x", MaxWorkspacesBytes) + `"}`
		if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.WorkspaceRecords(); err == nil {
			t.Fatal("an oversize file was read")
		}
	})
}

// The bound on the number of records is a refusal, never a silent drop: a workspace record is not evictable.
func TestWorkspaceRecordsBoundIsARefusal(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte(manyRecords(MaxWorkspaceRecords)), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.WorkspaceRecords()
	if err != nil || len(got) != MaxWorkspaceRecords {
		t.Fatalf("a file at the bound: %d %v", len(got), err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if err := s.PutWorkspace(context.Background(), wsRec(wsA)); KindOf(err) != KindLimit {
		t.Fatalf("a put past the bound: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if !bytes.Equal(before, after) {
		t.Fatal("the file changed on a refused put")
	}
	// replacing an existing record at the bound is allowed
	if err := s.PutWorkspace(context.Background(), got[0]); err != nil {
		t.Fatalf("a replace at the bound: %v", err)
	}
}

func TestPutWorkspaceRefusesABadRecordAndAProcessWithoutTheWriteRole(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for name, mod := range map[string]func(*WorkspaceRecord){
		"id":       func(r *WorkspaceRecord) { r.ID = "ws_short" },
		"template": func(r *WorkspaceRecord) { r.Template = "" },
		"root":     func(r *WorkspaceRecord) { r.Root = "rel" },
		"state":    func(r *WorkspaceRecord) { r.State = "x" },
		"worker":   func(r *WorkspaceRecord) { r.Worker = "a b" },
		"time":     func(r *WorkspaceRecord) { r.CreatedAt = time.Time{} },
		"order":    func(r *WorkspaceRecord) { r.UpdatedAt = r.CreatedAt.Add(-time.Second) },
		"receipt":  func(r *WorkspaceRecord) { r.Receipt = "a b" },
	} {
		r := wsRec(wsA)
		mod(&r)
		if err := s.PutWorkspace(context.Background(), r); err == nil {
			t.Errorf("%s: a bad record was stored", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, WorkspacesFileName)); err == nil {
		t.Fatal("a refused put wrote the file")
	}
	// a process that did not take the overlay lock cannot write
	ro, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.PutWorkspace(context.Background(), wsRec(wsA)); err == nil {
		t.Fatal("a reader wrote")
	}
}

// An older binary ignores the file: the overlay of the earlier code never reads workspaces.json, an archive works with the file present
// and leaves it as it was (a leftover cleanup only removes the overlay's own temporary names).
func TestAnOlderOverlayIgnoresWorkspacesJSON(t *testing.T) {
	dir := newDir(t)
	body := `{"version":1,"workspaces":[]}`
	if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// even a corrupt file does not stop the overlay from opening or archiving
	if err := os.WriteFile(filepath.Join(dir, WorkspacesFileName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatalf("the overlay refused to open beside a corrupt workspaces.json: %v", err)
	}
	defer s.Close()
	if _, _, err := s.Archive(context.Background(), "opencode:ses_a", "me"); err != nil {
		t.Fatalf("archive beside workspaces.json: %v", err)
	}
	if !s.ArchivedKnown("opencode:ses_a") {
		t.Fatal("not archived")
	}
	b, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if string(b) != "garbage" {
		t.Fatal("the overlay touched workspaces.json")
	}
	if _, err := s.WorkspaceRecords(); err == nil {
		t.Fatal("the new code read the corrupt file as a state")
	}
}
