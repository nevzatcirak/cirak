package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// LOGIN-L1 (ADR-031 Amendment A4, D141 and D144): the console gate can sign a person in through one generic OIDC provider beside the forward-auth path. console.login says which ways are
// open (`proxy`, today's behaviour byte for byte, the default; `both`, the proxy path and the provider); console.login_providers is the provider and who may enter through it. The mode
// `oidc` alone is refused until the way back in exists (slice L2): the console never closes the last way in (D144, DQ-OIDC-4). Settings from the console with a write-only secret are L2's;
// until then they are these two keys.

// ConsoleLoginIdentity is who may enter through the provider: the provider's immutable `sub` for the configured issuer (never an e-mail), and an optional display name.
type ConsoleLoginIdentity struct {
	Sub  string `json:"sub"`
	Name string `json:"name,omitempty"`
}

// ConsoleLoginProvider is the one generic OIDC provider: its issuer, the client registered for the console and the file that holds the client secret (never the secret itself).
type ConsoleLoginProvider struct {
	Issuer           string                 `json:"issuer"`
	ClientID         string                 `json:"client_id"`
	ClientSecretFile string                 `json:"client_secret_file"`
	Identities       []ConsoleLoginIdentity `json:"identities"`
}

// MaxLoginIdentities is the number of identities one person may have (D144, DQ-OIDC-5; one person in this slice).
const MaxLoginIdentities = 4

var (
	loginClientID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`)
	loginName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`) // the shape the Bridge accepts for an operator (a GitHub login)
)

// ValidateConsoleLoginMode accepts "" (the default, proxy), "proxy", "both" and "oidc". `oidc` alone closes the forward-auth path: it is accepted only with a provider that is on and has a
// tested identity (the gate's start and `cirak config check` look at that, LOGIN-L2), and `cirak console login reset` is the way back.
func ValidateConsoleLoginMode(m string) error {
	switch m {
	case "", "proxy", "both", "oidc":
		return nil
	}
	return errors.New("console.login must be proxy, both or oidc")
}

// Digest identifies the settings of a provider: the issuer, the client, the secret file's path and the subjects of the identities (sorted; a name is a label and not part of it). The state of
// a provider (draft, tested, on) belongs to one digest: any other digest is draft (LOGIN-L2).
func (p ConsoleLoginProvider) Digest() string {
	subs := p.Subs()
	h := sha256.New()
	for _, s := range append([]string{"console-login-v1", p.Issuer, p.ClientID, p.ClientSecretFile}, subs...) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Subs are the subjects of the identities, sorted.
func (p ConsoleLoginProvider) Subs() []string {
	out := make([]string, 0, len(p.Identities))
	for _, id := range p.Identities {
		out = append(out, id.Sub)
	}
	sort.Strings(out)
	return out
}

// ValidConsoleLoginIssuer is the one shape of an issuer the gate accepts: an https URL with a host, no userinfo, query, fragment or trailing slash, printable ASCII without spaces. It is
// compared byte for byte with the issuer of the provider's discovery document and of its ID tokens.
func ValidConsoleLoginIssuer(s string) bool {
	if len(s) < 10 || len(s) > 256 || strings.HasSuffix(s, "/") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !strings.Contains(s, "?") && !strings.Contains(s, "#") && u.Opaque == ""
}

// ValidConsoleLoginSub is a provider's subject: 1 to 255 bytes of printable ASCII (the standard bounds `sub` at 255 ASCII characters).
func ValidConsoleLoginSub(s string) bool {
	if len(s) < 1 || len(s) > 255 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// ParseConsoleLoginProviders parses console.login_providers strictly: a JSON array of at most one provider, no unknown or duplicate field, no trailing data; every value is checked. An
// empty array is no provider.
func ParseConsoleLoginProviders(raw string) ([]ConsoleLoginProvider, error) {
	bad := errors.New("console.login_providers must be a JSON array of one {\"issuer\", \"client_id\", \"client_secret_file\", \"identities\": [{\"sub\": ..., \"name\": ...}]} object")
	if hasDuplicateKey([]byte(raw)) {
		return nil, bad
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	var out []ConsoleLoginProvider
	if err := dec.Decode(&out); err != nil {
		return nil, bad
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("console.login_providers has trailing data after the JSON array")
	}
	if len(out) > 1 {
		return nil, errors.New("console.login_providers: one provider in this version")
	}
	for _, p := range out {
		if !ValidConsoleLoginIssuer(p.Issuer) {
			return nil, errors.New("console.login_providers: the issuer must be an https URL without a query, fragment, user or trailing slash")
		}
		if !loginClientID.MatchString(p.ClientID) {
			return nil, errors.New("console.login_providers: client_id must be 1 to 128 plain characters")
		}
		if p.ClientSecretFile == "" || !filepath.IsAbs(p.ClientSecretFile) || filepath.Clean(p.ClientSecretFile) != p.ClientSecretFile {
			return nil, errors.New("console.login_providers: client_secret_file must be an absolute, clean path")
		}
		if len(p.Identities) < 1 || len(p.Identities) > MaxLoginIdentities {
			return nil, errors.New("console.login_providers: identities must hold 1 to 4 entries")
		}
		seen := map[string]bool{}
		for _, id := range p.Identities {
			if !ValidConsoleLoginSub(id.Sub) || seen[id.Sub] || (id.Name != "" && !loginName.MatchString(id.Name)) {
				return nil, errors.New("console.login_providers: an identity needs a distinct printable sub (at most 255 bytes) and an optional plain name")
			}
			seen[id.Sub] = true
		}
	}
	return out, nil
}

// hasDuplicateKey is true when any JSON object of raw names a key twice (encoding/json keeps the last one, which would let a second value hide the first).
func hasDuplicateKey(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func() bool
	walk = func() bool {
		t, err := dec.Token()
		if err != nil {
			return false
		}
		d, ok := t.(json.Delim)
		if !ok {
			return false
		}
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return false
				}
				k, _ := kt.(string)
				if seen[k] {
					return true
				}
				seen[k] = true
				if walk() {
					return true
				}
			}
			_, _ = dec.Token()
		case '[':
			for dec.More() {
				if walk() {
					return true
				}
			}
			_, _ = dec.Token()
		}
		return false
	}
	return walk()
}
