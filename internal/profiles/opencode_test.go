package profiles

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

const ocBody = `{"model":"acme/big-1","provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"},"baseURL":"https://api.acme.example/v1"},"models":{"big-1":{}}}}}`

func withKey(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	if _, _, err := s.PutSecret("default", "acme_key", canary, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	return s
}

// HP4: the body is kept in its canonical form (references, never a value) and changes the version like every other change.
func TestAnOpenCodeBodyIsKeptCanonicalWithReferencesOnly(t *testing.T) {
	s := withKey(t)
	cur, _ := s.Get("default")
	p, err := s.SetOpenCode("default", cur.Version, []byte(ocBody))
	if err != nil || p.Version != cur.Version+1 || !strings.Contains(p.OpenCode, `"secret": "acme_key"`) {
		t.Fatalf("%+v %v", p, err)
	}
	got, _ := s.Get("default")
	if got.OpenCode != p.OpenCode {
		t.Errorf("not kept: %q", got.OpenCode)
	}
	raw, _ := os.ReadFile(s.path(FileName))
	if strings.Contains(string(raw), canary) || !strings.Contains(string(raw), "acme_key") {
		t.Errorf("profiles.json: %s", raw)
	}
	if fi, _ := os.Stat(s.path(FileName)); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	// a stale version is refused; so is a change that raced
	if _, err := s.SetOpenCode("default", cur.Version, []byte(ocBody)); !errors.Is(err, ErrStale) {
		t.Errorf("stale: %v", err)
	}
	// the fields and the secrets of the profile are untouched by a body change, and a field change keeps the body
	if _, err := s.SetFields("default", got.Version, Fields{Description: "d", Model: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Get("default")
	if after.OpenCode != p.OpenCode || len(after.Secrets) != 1 || after.Description != "d" {
		t.Errorf("%+v", after)
	}
	// an empty body clears it
	if c, err := s.SetOpenCode("default", after.Version, nil); err != nil || c.OpenCode != "" || c.Version != after.Version+1 {
		t.Errorf("%+v %v", c, err)
	}
}

func TestAReferenceToASecretTheProfileDoesNotHoldIsRefused(t *testing.T) {
	s := newStore(t)
	cur, _ := s.Get("default")
	if _, err := s.SetOpenCode("default", cur.Version, []byte(ocBody)); !errors.Is(err, ErrNoSuchSec) {
		t.Fatalf("%v", err)
	}
	if got, _ := s.Get("default"); got.Version != cur.Version || got.OpenCode != "" {
		t.Errorf("changed: %+v", got)
	}
	// the secret of ANOTHER profile does not count
	if _, _, err := s.PutSecret("other-profile", "acme_key", canary, false, time.Time{}); err == nil {
		// the profile may not exist yet: create it
		t.Log("secret put in another profile")
	}
	if _, err := s.SetOpenCode("default", cur.Version, []byte(ocBody)); !errors.Is(err, ErrNoSuchSec) {
		t.Errorf("another profile's secret counted: %v", err)
	}
}

func TestABodyOutsideTheClosedSchemaIsRefusedAndNothingOfItIsKept(t *testing.T) {
	s := withKey(t)
	cur, _ := s.Get("default")
	for name, body := range map[string]string{
		"permission":  `{"permission":{"bash":"allow"}}`,
		"agent tools": `{"agent":{"a":{"description":"d","tools":{"bash":true}}}}`,
		"mcp":         `{"mcp":{"x":{"type":"remote","url":"https://x.example"}}}`,
		"literal key": `{"provider":{"acme":{"options":{"apiKey":"` + canary + `"},"models":{"m":{}}}}}`,
		"junk":        `nope`,
	} {
		_, err := s.SetOpenCode("default", cur.Version, []byte(body))
		if !errors.Is(err, ErrOpenCode) || Reason(err) != "opencode_invalid" {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), canary) {
			t.Errorf("%s: the error holds the value", name)
		}
	}
	if got, _ := s.Get("default"); got.Version != cur.Version || got.OpenCode != "" {
		t.Errorf("changed: %+v", got)
	}
	raw, _ := os.ReadFile(s.path(FileName))
	if strings.Contains(string(raw), "permission") || strings.Contains(string(raw), canary) {
		t.Errorf("profiles.json holds a refused body: %s", raw)
	}
	if _, err := s.SetOpenCode("Bad Name", 0, []byte(ocBody)); !errors.Is(err, ErrName) {
		t.Errorf("name: %v", err)
	}
	if _, err := s.SetOpenCode("nothere", 3, []byte(ocBody)); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing profile: %v", err)
	}
}

// A hand-edited record is as strict as a console body: the file is the Bridge's, but a stale edit or a restore must not bring a widening key back.
func TestARecordWithAnOpenCodeBodyOutsideTheSchemaOrNotCanonicalIsRefusedAtLoad(t *testing.T) {
	for name, edit := range map[string]string{
		"widening key":  `{"permission":{"bash":"allow"}}`,
		"not canonical": ocBody,
		"literal":       `{"provider":{"a":{"options":{"apiKey":"x"}}}}`,
	} {
		s := withKey(t)
		cur, _ := s.Get("default")
		if _, err := s.SetOpenCode("default", cur.Version, []byte(ocBody)); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(s.path(FileName))
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["profiles"].(map[string]any)["default"].(map[string]any)["opencode"] = edit
		out, _ := json.MarshalIndent(doc, "", " ")
		if err := os.WriteFile(s.path(FileName), out, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get("default"); !errors.Is(err, ErrStore) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheBodiesOfAllProfilesStayWithinTheFileBound(t *testing.T) {
	s := withKey(t)
	cur, _ := s.Get("default")
	big := `{"agent":{"a":{"description":"d","prompt":"` + strings.Repeat("x", 4000) + `"}}}`
	if _, err := s.SetOpenCode("default", cur.Version, []byte(big)); err != nil {
		t.Fatal(err)
	}
	n := 0
	for i := 0; i < MaxProfiles; i++ {
		name := "p" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		if _, err := s.SetFields(name, 0, Fields{}); err != nil {
			continue
		}
		p, _ := s.Get(name)
		if _, err := s.SetOpenCode(name, p.Version, []byte(`{"agent":{"a":{"description":"d","prompt":"`+strings.Repeat("y", 4000)+`"},"b":{"description":"d","prompt":"`+strings.Repeat("z", 4000)+`"}}}`)); err != nil {
			if !errors.Is(err, ErrTooMany) {
				t.Fatalf("%v", err)
			}
			n++
		}
	}
	if raw, _ := os.ReadFile(s.path(FileName)); len(raw) > maxFileBytes {
		t.Errorf("the record is %d bytes", len(raw))
	}
	if _, err := s.Get("default"); err != nil {
		t.Errorf("the store became unusable: %v", err)
	}
	if n == 0 {
		t.Log("the bound was not reached")
	}
}

// Review #1520 P2-4 (task #1525): the profile may hold a secret under a reserved name (the login of HP3), but no body may refer to it as a key; nothing changes.
func TestABodyNeverReferstoAReservedSecret(t *testing.T) {
	for _, n := range []string{"claude_oauth_token", "claude_credentials"} {
		s := newStore(t)
		if _, _, err := s.PutSecret("default", n, canary, false, time.Time{}); err != nil {
			t.Fatal(err)
		}
		cur, _ := s.Get("default")
		body := `{"provider":{"acme":{"options":{"apiKey":{"secret":"` + n + `"}}}}}`
		if _, err := s.SetOpenCode("default", cur.Version, []byte(body)); !errors.Is(err, ErrOpenCode) {
			t.Errorf("%s: %v", n, err)
		}
		if got, _ := s.Get("default"); got.Version != cur.Version || got.OpenCode != "" {
			t.Errorf("%s changed: %+v", n, got)
		}
	}
}
