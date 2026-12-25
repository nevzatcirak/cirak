// Package wshost is the shape of a workspace host name (ADR-038 A5 section 1, task #1751, slice PT1): `code--<label>`, `<port>--<label>` and `pub--<token>` as ONE DNS label under the
// workspace domain (`console.ws_domain`). It is pure: no I/O, no clock, no configuration key and no route; the gate that will use it is a later slice. Its one job is to say, for a
// string, "this is exactly a workspace host of that domain, and it means this", or "no", with nothing in between: every name that does not match the shape is refused, never repaired.
//
// The label is the 26 base32 characters of a workspace id after `ws_` (the underscore is not a DNS character). The label and the token are keys into the Bridge's own record and
// nothing else (ADR-031 invariant 5); a name that parses here is still `404` until the record says the workspace and the port exist.
package wshost

import (
	"encoding/base32"
	"io"
	"strconv"
	"strings"
)

// Kind is what a host asks for.
type Kind int

const (
	// KindEditor is `code--<label>`: the workspace's VS Code.
	KindEditor Kind = iota + 1
	// KindPort is `<port>--<label>`: an opened (private) port of the workspace.
	KindPort
	// KindPublic is `pub--<token>`: a public port, named by a random token of that publication, never by the workspace's label.
	KindPublic
)

// The bounds of a port a host may name: the unprivileged range (ADR-038 A5 3.2). Cirak's own ports (4096, 8080) are refused by the rule of the record and the wrapper, not here: a
// name is a shape, and whether that port may be opened is the record's question.
const (
	MinPort = 1024
	MaxPort = 65535
)

const (
	labelLen  = 26
	idPrefix  = "ws_"
	alphabet  = "abcdefghijklmnopqrstuvwxyz234567"
	maxHost   = 253
	maxDomain = 200 // leaves room for the longest label (`65535--` + 26 = 32) and the dot
)

// Host is a parsed workspace host. Label is set for KindEditor and KindPort, Token for KindPublic, Port for KindPort only.
type Host struct {
	Kind  Kind
	Port  int
	Label string
	Token string
}

func b32(c byte) bool { return c >= 'a' && c <= 'z' || c >= '2' && c <= '7' }

// ValidLabel is a workspace id's body: exactly 26 characters of `a-z` and `2-7`.
func ValidLabel(s string) bool {
	if len(s) != labelLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !b32(s[i]) {
			return false
		}
	}
	return true
}

// ValidToken is the name of one publication of a public port: the same 26 characters as a label, but made at random for that publication and never derived from an id.
func ValidToken(s string) bool { return ValidLabel(s) }

// ValidPort is a port a host may name: 1024 to 65535.
func ValidPort(p int) bool { return p >= MinPort && p <= MaxPort }

// LabelFromID returns the label of a workspace id (`ws_` and 26 characters of `a-z`, `2-7`), or false for anything else.
func LabelFromID(id string) (string, bool) {
	if !strings.HasPrefix(id, idPrefix) {
		return "", false
	}
	l := id[len(idPrefix):]
	if !ValidLabel(l) {
		return "", false
	}
	return l, true
}

// IDFromLabel is the reverse: the workspace id a label stands for.
func IDFromLabel(label string) (string, bool) {
	if !ValidLabel(label) {
		return "", false
	}
	return idPrefix + label, true
}

// ValidDomain is a lower-case DNS name that can be the workspace domain: at least two labels, each 1 to 63 characters of `a-z`, `0-9` and `-`, not starting or ending with `-`, no
// trailing dot, no upper case, no port, not an address, and short enough that every host under it fits in 253 bytes.
func ValidDomain(d string) bool {
	if len(d) < 3 || len(d) > maxDomain || d[0] == '.' || d[len(d)-1] == '.' {
		return false
	}
	parts := strings.Split(d, ".")
	if len(parts) < 2 {
		return false
	}
	allDigits := true
	for _, p := range parts {
		if len(p) < 1 || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' {
			return false
		}
		d := true
		for i := 0; i < len(p); i++ {
			c := p[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
			if c < '0' || c > '9' {
				d = false
			}
		}
		allDigits = allDigits && d
	}
	return !allDigits // `127.0.0.1` is an address, not a domain
}

// Parse reads a request's Host (already without a port, as the gate compares it) under the workspace domain. It accepts exactly:
//
//	code--<label>.<domain>      <port>--<label>.<domain>      pub--<token>.<domain>
//
// and nothing else: one label under the domain, lower case only, a port of four or five digits with no leading zero in 1024 to 65535, a label or token of exactly 26 characters of
// `a-z` and `2-7`. A host with a port, a trailing dot, a space, an upper-case letter, a second dot before the domain or any other character is refused.
func Parse(host, domain string) (Host, bool) {
	if !ValidDomain(domain) || len(host) > maxHost || len(host) <= len(domain)+1 || !strings.HasSuffix(host, "."+domain) {
		return Host{}, false
	}
	l := host[:len(host)-len(domain)-1]
	i := strings.Index(l, "--")
	if i < 0 || strings.Contains(l[i+2:], "-") {
		return Host{}, false
	}
	head, tail := l[:i], l[i+2:]
	if !ValidLabel(tail) {
		return Host{}, false
	}
	switch {
	case head == "code":
		return Host{Kind: KindEditor, Label: tail}, true
	case head == "pub":
		return Host{Kind: KindPublic, Token: tail}, true
	case len(head) == 4 || len(head) == 5:
		if head[0] < '1' || head[0] > '9' {
			return Host{}, false
		}
		for j := 1; j < len(head); j++ {
			if head[j] < '0' || head[j] > '9' {
				return Host{}, false
			}
		}
		p, err := strconv.Atoi(head)
		if err != nil || !ValidPort(p) {
			return Host{}, false
		}
		return Host{Kind: KindPort, Port: p, Label: tail}, true
	}
	return Host{}, false
}

// Build is the host of a parsed shape under a domain: the inverse of Parse. It refuses a Host that Parse would refuse.
func Build(h Host, domain string) (string, bool) {
	if !ValidDomain(domain) {
		return "", false
	}
	var l string
	switch h.Kind {
	case KindEditor:
		if !ValidLabel(h.Label) || h.Port != 0 || h.Token != "" {
			return "", false
		}
		l = "code--" + h.Label
	case KindPort:
		if !ValidLabel(h.Label) || !ValidPort(h.Port) || h.Token != "" {
			return "", false
		}
		l = strconv.Itoa(h.Port) + "--" + h.Label
	case KindPublic:
		if !ValidToken(h.Token) || h.Port != 0 || h.Label != "" {
			return "", false
		}
		l = "pub--" + h.Token
	default:
		return "", false
	}
	return l + "." + domain, true
}

var tokenEnc = base32.NewEncoding(alphabet).WithPadding(base32.NoPadding)

// NewToken makes the token of one publication of a public port: 130 random bits from r (crypto/rand's Reader in production, a fixed reader in a test), as 26 characters of the
// label alphabet. A short or failing reader is an error and no token.
func NewToken(r io.Reader) (string, error) {
	var b [17]byte // 136 bits; the first 26 characters carry 130 of them
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", err
	}
	t := tokenEnc.EncodeToString(b[:])[:labelLen]
	if !ValidToken(t) {
		return "", io.ErrUnexpectedEOF // unreachable: the encoding only writes the alphabet
	}
	return t, nil
}
