package profiles

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-042 M0 (task #2192): a profile belongs to the fixed owner. Absent is that owner and is never written, so profiles.json keeps the bytes rc.24 writes (and rc.24's strict
// decoder reads it); a profile that names the fixed owner loads; a file with a profile of a second owner is refused whole, as every bad profile is (fail closed).
func TestAProfileIsTheFixedOwnersAndASecondOwnersProfileRefusesTheStore(t *testing.T) {
	s := newStore(t)
	if _, err := s.SetFields("work", 0, Fields{Description: "w"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(s.path(FileName))
	if err != nil || strings.Contains(string(raw), `"owner"`) {
		t.Fatalf("the fixed owner was written: %s %v", raw, err)
	}
	// what rc.24 does with this file: its strict decoder reads it
	var old struct {
		Format   int                       `json:"format"`
		Salt     string                    `json:"salt"`
		Profiles map[string]rc24ProfileRec `json:"profiles"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&old); err != nil || len(old.Profiles) == 0 {
		t.Fatalf("rc.24 cannot read the profiles: %v", err)
	}
	if p, err := s.Get("work"); err != nil || p.Owner != owner.Fixed {
		t.Fatalf("%+v %v", p, err)
	}
	explicit := strings.Replace(string(raw), `"description": "w"`, `"description": "w", "owner": "default"`, 1)
	if explicit == string(raw) {
		t.Fatal("no edit")
	}
	_ = os.WriteFile(s.path(FileName), []byte(explicit), 0o600)
	if p, err := s.Get("work"); err != nil || p.Owner != owner.Fixed {
		t.Fatalf("the fixed owner named: %+v %v", p, err)
	}
	// the next write drops it again: the file is rc.24's shape once more
	if _, err := s.SetFields("work", 1, Fields{Description: "w"}); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(s.path(FileName)); strings.Contains(string(again), `"owner"`) {
		t.Fatalf("an explicit fixed owner was written back: %s", again)
	}
	_ = os.WriteFile(s.path(FileName), raw, 0o600)
	_ = os.WriteFile(s.path(FileName), []byte(strings.Replace(string(raw), `"description": "w"`, `"description": "w", "owner": "alice"`, 1)), 0o600)
	if _, err := s.Get("work"); !errors.Is(err, ErrStore) {
		t.Fatalf("a second owner's profile: %v", err)
	}
}

// rc24ProfileRec and rc24SecretRec are the records of rc.24 (profiles/store.go at 31e9e50a), kept as that release decodes them.
type rc24ProfileRec struct {
	Description string                   `json:"description"`
	Version     int                      `json:"version"`
	Model       string                   `json:"model"`
	GitName     string                   `json:"git_name"`
	GitEmail    string                   `json:"git_email"`
	OpenCode    string                   `json:"opencode,omitempty"`
	Secrets     map[string]rc24SecretRec `json:"secrets"`
}

type rc24SecretRec struct {
	Fingerprint string `json:"fingerprint"`
	SetAt       string `json:"set_at"`
	Expires     string `json:"expires,omitempty"`
}
