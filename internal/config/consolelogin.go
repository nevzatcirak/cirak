package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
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
	// SecretID is set only for a provider whose settings the console wrote (LOGIN-L2b-3): a random id of the secret written, never derived from it. A new secret is a new id, so it is a change
	// of the settings (draft); it is not in the JSON of console.login_providers.
	SecretID string `json:"-"`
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
	parts := []string{"console-login-v1", p.Issuer, p.ClientID, p.ClientSecretFile}
	if p.SecretID != "" { // a provider of the key console.login_providers has none: its digest is what it was
		parts = append(parts, "secret-id", p.SecretID)
	}
	for _, s := range append(parts, subs...) {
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
		if err := ValidateConsoleLoginProvider(p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ValidateConsoleLoginProvider is the check of one provider's values, the same whether they come from console.login_providers or from the settings file the console wrote (LOGIN-L2b-3).
func ValidateConsoleLoginProvider(p ConsoleLoginProvider) error {
	if !ValidConsoleLoginIssuer(p.Issuer) {
		return errors.New("console.login_providers: the issuer must be an https URL without a query, fragment, user or trailing slash")
	}
	if !loginClientID.MatchString(p.ClientID) {
		return errors.New("console.login_providers: client_id must be 1 to 128 plain characters")
	}
	if p.ClientSecretFile == "" || !filepath.IsAbs(p.ClientSecretFile) || filepath.Clean(p.ClientSecretFile) != p.ClientSecretFile {
		return errors.New("console.login_providers: client_secret_file must be an absolute, clean path")
	}
	if len(p.Identities) < 1 || len(p.Identities) > MaxLoginIdentities {
		return errors.New("console.login_providers: identities must hold 1 to 4 entries")
	}
	seen := map[string]bool{}
	for _, id := range p.Identities {
		if !ValidConsoleLoginSub(id.Sub) || seen[id.Sub] || (id.Name != "" && !loginName.MatchString(id.Name)) {
			return errors.New("console.login_providers: an identity needs a distinct printable sub (at most 255 bytes) and an optional plain name")
		}
		seen[id.Sub] = true
	}

	return nil
}

// HasDuplicateJSONKey is true when any JSON object of raw names a key twice.
func HasDuplicateJSONKey(raw []byte) bool { return hasDuplicateKey(raw) }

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

// ReasonProviderAddress is the closed word for a provider whose address the console will not call: the journal, the page, `config check` and `doctor` say it.
const ReasonProviderAddress = "provider_address"

// ErrIssuerAddress is the closed refusal of an issuer whose host is an address the console must not call (LOGIN-L2b-3, D161 item 5).
var ErrIssuerAddress = errors.New("the issuer's host is a private, loopback, link-local or otherwise non-public address, or a name that means one")

// PublicIP says whether ip is an address the console may call as a provider. It is an ALLOW-list: an IPv4 address that is global unicast and in none of the special ranges (this network 0/8,
// private 10/8 172.16/12 192.168/16, carrier-grade NAT 100.64/10, loopback, link-local, IETF protocol 192.0.0/24, the three documentation ranges, 6to4 relay 192.88.99/24, benchmark 198.18/15,
// multicast and reserved 224/3), or an IPv6 address inside 2000::/3 that is in none of 2001::/23 (Teredo and the IETF assignments), 2001:db8::/32 and 3fff::/20 (documentation), 5f00::/16
// (segment routing); every other IPv6 range is refused, so a range nobody listed is never public by omission. The address embedded in an IPv4-mapped, NAT64 (64:ff9b::/96) or 6to4
// (2002::/16) address is judged as the IPv4 address it stands for.
func PublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return publicV4(v4)
	}
	if len(ip) != net.IPv6len {
		return false
	}
	switch {
	case bytes.HasPrefix(ip, []byte{0x00, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0}): // NAT64: only what the embedded IPv4 address allows
		return publicV4(net.IP(ip[12:16]))
	case ip[0] == 0x20 && ip[1] == 0x02: // 6to4
		return publicV4(net.IP(ip[2:6]))
	}
	if ip[0]&0xe0 != 0x20 { // not 2000::/3
		return false
	}
	switch {
	case ip[0] == 0x20 && ip[1] == 0x01 && ip[2] <= 0x01, // 2001::/23
		ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8, // 2001:db8::/32
		ip[0] == 0x3f && ip[1] == 0xff && ip[2]&0xf0 == 0x00,             // 3fff::/20
		ip[0] == 0x5f && ip[1] == 0x00:                                   // 5f00::/16
		return false
	}
	return true
}

func publicV4(v4 net.IP) bool {
	v4 = v4.To4()
	if v4 == nil || !v4.IsGlobalUnicast() || v4.IsPrivate() || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
		return false
	}
	switch {
	case v4[0] == 0, v4[0] >= 224,
		v4[0] == 100 && v4[1]&0xc0 == 64,
		v4[0] == 198 && v4[1]&0xfe == 18,
		v4[0] == 192 && v4[1] == 0 && v4[2] == 0,
		v4[0] == 192 && v4[1] == 0 && v4[2] == 2,
		v4[0] == 198 && v4[1] == 51 && v4[2] == 100,
		v4[0] == 203 && v4[1] == 0 && v4[2] == 113,
		v4[0] == 192 && v4[1] == 88 && v4[2] == 99:
		return false
	}
	return true
}

// AllowedDial says whether a connection to ip may be made: a public address always; with allowPrivate (the operator's own configuration named the provider) a loopback, private or unique-local
// address too, but never link-local (the cloud metadata address is there), multicast, unspecified or reserved.
func AllowedDial(ip net.IP, allowPrivate bool) bool {
	if PublicIP(ip) {
		return true
	}
	if !allowPrivate || ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsPrivate() || (len(ip) == net.IPv4len && ip[0] == 100 && ip[1]&0xc0 == 64)
}

var numericHost = regexp.MustCompile(`^(0[xX][0-9a-fA-F]+|[0-9]+)(\.(0[xX][0-9a-fA-F]+|[0-9]+))*$`)

// CheckIssuerAddress is the write-time check of an issuer's host: an address literal must be public, and `localhost` (and any name under it) is refused. A name is checked again when it is
// dialed (the console's own client refuses to connect to a non-public address, whatever the name resolved to), so a name that points at one later is refused there too.
func CheckIssuerAddress(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Hostname() == "" {
		return ErrIssuerAddress
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return ErrIssuerAddress
	}
	if ip := net.ParseIP(h); ip != nil && !PublicIP(ip) {
		return ErrIssuerAddress
	}
	if net.ParseIP(h) == nil && numericHost.MatchString(h) { // 127.1, 0x7f000001, 2130706433: a number is not a name, and some resolvers read it as an address
		return ErrIssuerAddress
	}
	return nil
}
