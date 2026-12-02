package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

// ADR-031 S1: the validators of the console.* keys. They live here so the file parser and the gate share one rule.

// ConsoleIdentity is one console.allowed_identities entry (D44 Q3: the GitHub login and the verified primary email).
type ConsoleIdentity struct {
	User  string `json:"user"`
	Email string `json:"email"`
}

var (
	consoleHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)
	consoleUser = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
)

// ValidConsoleHost reports whether h is an acceptable console.hosts entry: a lower-case DNS name with no port, no
// wildcard and no trailing dot.
func ValidConsoleHost(h string) bool { return len(h) <= 253 && consoleHost.MatchString(h) }

// ValidateConsoleHosts checks the whole console.hosts list.
func ValidateConsoleHosts(hosts []string) error {
	for _, h := range hosts {
		if !ValidConsoleHost(strings.ToLower(h)) {
			return errors.New("console.hosts entries must be plain DNS names (no wildcard, port, slash or trailing dot)")
		}
	}
	return nil
}

// ValidateConsoleIdentity checks one allowlist entry: a GitHub login and a printable-ASCII email with one '@'.
func ValidateConsoleIdentity(i ConsoleIdentity) error {
	if !consoleUser.MatchString(i.User) {
		return errors.New("identity user must be a GitHub login (letters, digits and hyphens, at most 39)")
	}
	e := i.Email
	if e == "" || len(e) > 254 || strings.Count(e, "@") != 1 || strings.HasPrefix(e, "@") || strings.HasSuffix(e, "@") {
		return errors.New("identity email must be local@domain")
	}
	for k := 0; k < len(e); k++ {
		if e[k] < 0x21 || e[k] > 0x7e {
			return errors.New("identity email must be printable ASCII without spaces")
		}
	}
	return nil
}

// ParseConsoleIdentities parses the JSON array of {"user", "email"} objects strictly: no unknown field, no trailing
// data. It checks the shape only; the count (exactly one in v1) and each entry are the gate's start refusal.
func ParseConsoleIdentities(raw string) ([]ConsoleIdentity, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	var out []ConsoleIdentity
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New("console.allowed_identities must be a JSON array of {\"user\": \"<github login>\", \"email\": \"<primary email>\"} objects")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("console.allowed_identities has trailing data after the JSON array")
	}
	return out, nil
}
