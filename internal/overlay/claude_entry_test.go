package overlay

import (
	"strings"
	"testing"
	"time"
)

// ADR-025 A1 (D77): the canonical claudecode:<uuid> session ID is an overlay entry; it is written, read back from the file after a reopen, and
// removed like an opencode: one. Every non-canonical form of it is still a shape violation (an invalid ID in a call, an invalid file on read).
const claudeID = "claudecode:4e59c1bd-4333-4a71-875d-cba9301bd4a9"

func TestACanonicalClaudeIDIsAnEntry(t *testing.T) {
	dir := newDir(t)
	s := open(t, dir, true)
	if _, archived, err := s.Archive(bg, claudeID, "op"); err != nil || !archived {
		t.Fatalf("archive a claudecode: id: %v %v", archived, err)
	}
	if _, _, err := s.Archive(bg, sid(1), "op"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	r := open(t, dir, true)
	if ok, err := r.Archived(bg, claudeID); !ok || err != nil {
		t.Fatalf("after a reopen: %v %v", ok, err)
	}
	if removed, err := r.Unarchive(bg, claudeID); !removed || err != nil {
		t.Fatalf("unarchive: %v %v", removed, err)
	}
	if ok, _ := r.Archived(bg, claudeID); ok || !r.ArchivedKnown(sid(1)) {
		t.Fatal("the wrong entry was removed")
	}
}

func TestANonCanonicalClaudeIDIsNeverAnEntry(t *testing.T) {
	s := open(t, newDir(t), true)
	uuid := strings.TrimPrefix(claudeID, "claudecode:")
	for _, id := range []string{
		"claudecode:" + strings.ToUpper(uuid), "claudecode: " + uuid, "claudecode:" + uuid + "\n", "claudecode:" + uuid[:35], "Claudecode:" + uuid,
		"claudecode:" + uuid + "x", "claudecode:", uuid, "opencode:" + uuid,
	} {
		if ValidID(id) {
			t.Errorf("%q is a valid ID", id)
		}
		if _, _, err := s.Archive(bg, id, "op"); KindOf(err) != KindInvalidID {
			t.Errorf("%q: %v, want an invalid ID", id, err)
		}
	}
	// a file that holds a non-canonical claudecode: entry is invalid: the writer refuses to start and a reader is in the unknown state
	upper := "claudecode:" + strings.ToUpper(uuid)
	dir := newDir(t)
	putFile(t, dir, fileBytes(&snapshot{generation: 1, entries: map[string]Entry{upper: {SessionID: upper, ArchivedAt: time.Date(2026, 11, 16, 1, 2, 3, 0, time.UTC), Principal: "op"}}}), 0o600)
	if _, err := Open(dir, Options{Writer: true}); err == nil {
		t.Fatal("the writer started on a file with a non-canonical claudecode: entry")
	}
	if r := open(t, dir, false); r.Err() == nil {
		t.Fatal("a file with a non-canonical claudecode: entry is not the unknown state")
	}
}
