package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-042 M0 (task #2192): the session record (the archive entry of overlay.json) belongs to the fixed owner. Absent is that owner and is never written, so the file and its sum keep
// the bytes rc.24 writes; an entry that names the fixed owner is read with its own sum; an entry of a second owner makes the file unreadable (fail closed, like every bad entry).
func TestASessionRecordIsTheFixedOwnersAndASecondOwnerIsRefused(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	e, _, err := s.Archive(bg, sid(1), "op")
	if err != nil || owner.Read(e.Owner) != owner.Fixed {
		t.Fatalf("%+v %v", e, err)
	}
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(raw), `"owner"`) {
		t.Fatalf("the fixed owner was written: %s", raw)
	}
	var old struct {
		V          int              `json:"v"`
		Generation uint64           `json:"generation"`
		Entries    []rc24CanonEntry `json:"entries"`
		Sum        string           `json:"sum"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&old); err != nil || len(old.Entries) != 1 {
		t.Fatalf("rc.24 cannot read the overlay: %v", err)
	}
	for who, want := range map[string]bool{owner.Fixed: true, "alice": false} {
		b := canonBody{V: formatVersion, Generation: 7, Entries: []canonEntry{{SessionID: sid(2), ArchivedAt: "2026-12-27T10:00:00Z", Principal: "op", Owner: who}}}
		out, _ := json.Marshal(fileOut{canonBody: b, Sum: checksum(b)})
		_, err := decode(out)
		if (err == nil) != want {
			t.Errorf("owner %q: %v", who, err)
		}
	}
}

// rc24CanonEntry is the archive entry of rc.24 (overlay/overlay.go at 31e9e50a), kept as that release decodes it.
type rc24CanonEntry struct {
	SessionID  string `json:"session_id"`
	ArchivedAt string `json:"archived_at"`
	Principal  string `json:"principal"`
}
