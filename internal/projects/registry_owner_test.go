package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-042 M0 (task #2192): a project belongs to the fixed owner. Absent is that owner and is never written, so the registry file keeps the bytes rc.24 writes (and rc.24's strict
// decoder reads it); an entry that names the fixed owner loads; an entry that names a second owner never loads (ignored with a warning, like every entry the registry refuses).
func TestAProjectIsTheFixedOwnersAndASecondOwnersEntryNeverLoads(t *testing.T) {
	cfg, dir := testConfig(t)
	cfg.MaxProjects = 10
	r := open(t, cfg, true)
	if _, err := r.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(raw), `"owner"`) {
		t.Fatalf("the fixed owner was written: %s", raw)
	}
	var old struct {
		V       int         `json:"v"`
		Entries []rc24Entry `json:"entries"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&old); err != nil || len(old.Entries) != 1 {
		t.Fatalf("rc.24 cannot read the registry: %v", err)
	}
	if e, ok := r.Get("shyntr"); !ok || owner.Read(e.Owner) != owner.Fixed {
		t.Fatalf("%+v %v", e, ok)
	}

	cfg2, dir2 := testConfig(t)
	cfg2.MaxProjects = 10
	writeFile(t, dir2, `{"v":1,"entries":[`+strings.Join([]string{
		`{"name":"mine","remote":"shyntr/mine","harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z","owner":"default"}`,
		`{"name":"theirs","remote":"shyntr/theirs","harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z","owner":"alice"}`,
	}, ",")+`]}`, 0o600)
	r2 := open(t, cfg2, false)
	if got := r2.List(); len(got) != 1 || got[0].Name != "mine" {
		t.Fatalf("listed: %+v", got)
	}
	if _, ok := r2.Get("theirs"); ok {
		t.Fatal("a second owner's project was found")
	}
	if w := r2.Warnings(); len(w) != 1 || !strings.Contains(w[0], owner.Reason) {
		t.Fatalf("warnings: %v", w)
	}
}

// rc24Entry is the registry entry of rc.24 (projects/registry.go at 31e9e50a), kept as that release decodes it.
type rc24Entry struct {
	Name              string   `json:"name"`
	Remote            string   `json:"remote"`
	Harnesses         []string `json:"harnesses"`
	TrustInstructions bool     `json:"trust_instructions"`
	State             string   `json:"state"`
	CreatedAt         string   `json:"created_at"`
	// Steps is the state of each harness after the clone (ADR-033 section 6): closed words only.
	Steps map[string]string `json:"steps,omitempty"`
	// Limits are the project's own limits for every workspace of it (LIMITS-1, ADR-022 A2 section 5.1); nil: none set, the template's values apply. Written only by SetLimits.
	Limits *Limits `json:"limits,omitempty"`
}
