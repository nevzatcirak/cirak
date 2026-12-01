package config

import (
	"strings"
	"testing"
)

// ADR-029 A1 (D39): acl.sessions is OPTIONAL. Absent means admission by root; present and non-empty means the
// operator's list (today's conjunction); present and EMPTY is refused, because an emptied list must never widen
// access by accident.

func TestACLSessionsAbsentIsAccepted(t *testing.T) {
	f, err := Parse([]byte(`{"acl":{"roots":["/opt/ws"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.Has("acl.sessions") {
		t.Error("an absent acl.sessions must stay absent: it is the root-admission signal")
	}
	if f.EnvForm("acl.sessions") != "" {
		t.Error("an absent acl.sessions has no environment form")
	}
}

func TestACLSessionsPresentAndNonEmptyIsTheList(t *testing.T) {
	f, err := Parse([]byte(`{"acl":{"roots":["/opt/ws"],"sessions":["ses_one","ses_two"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !f.Has("acl.sessions") || f.EnvForm("acl.sessions") != "ses_one,ses_two" {
		t.Errorf("the explicit list changed: %v %q", f.Has("acl.sessions"), f.EnvForm("acl.sessions"))
	}
}

func TestACLSessionsPresentAndEmptyIsRefused(t *testing.T) {
	for name, in := range map[string]string{
		"empty array":         `{"acl":{"roots":["/opt/ws"],"sessions":[]}}`,
		"empty array spaced":  `{"acl":{"roots":["/opt/ws"],"sessions":[ ]}}`,
		"empty with other":    `{"acl":{"sessions":[],"roots":["/opt/ws"]}}`,
		"empty entry in list": `{"acl":{"roots":["/opt/ws"],"sessions":[""]}}`,
	} {
		_, err := Parse([]byte(in))
		if err == nil {
			t.Errorf("%s was accepted: an emptied list must be refused, never read as root admission", name)
			continue
		}
		if name != "empty entry in list" && !strings.Contains(err.Error(), "acl.sessions") {
			t.Errorf("%s: the error does not name the key: %v", name, err)
		}
	}
	// the refusal is specific to this key: other lists may still be empty
	if _, err := Parse([]byte(`{"dashboard":{"redact_extra":[]}}`)); err != nil {
		t.Errorf("an empty dashboard.redact_extra must stay valid: %v", err)
	}
}
