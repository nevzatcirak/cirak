// Package wsauth is the login of a workspace host (ADR-038 A5 section 2.2, task #1751, slice PT2): the signed, typed TICKET that a console host mints for one workspace host and the
// signed, typed COOKIE that host sets when the ticket is redeemed. It is pure but for the key file: no route, no clock of its own (the caller gives the time), no configuration key,
// no network. The two share one key file and nothing else: a ticket is signed with a key DERIVED for tickets and a cookie with another, each carries its type inside the signed bytes,
// and the decode is closed (the bytes must be exactly what this package would have written), so one cannot stand for the other.
//
// Every error is one of a few closed values that name no input: a host, an operator, a path, a token or a key never reaches an error text.
package wsauth

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

// CookieName is the login cookie of a workspace host: the `__Host-` prefix makes a browser accept it only with `Secure`, `Path=/` and no `Domain`, so a sibling host cannot set or shadow it.
const CookieName = "__Host-cirak-ws"

const (
	// TicketTTL is how long a ticket lives: one redirect.
	TicketTTL = 30 * time.Second
	// CookieTTL is the absolute life of a login cookie (not sliding).
	CookieTTL = 8 * time.Hour
	// MaxNext bounds the return path.
	MaxNext = 512
	// MinKey is the shortest key the signer accepts.
	MinKey = 32

	maxToken   = 1024 // a whole ticket or cookie value
	maxHostLen = 253
	maxOpLen   = 39 // a GitHub login
	jtiBytes   = 16
	macLen     = sha256.Size
	skew       = 5 * time.Second // a ticket cannot be dated further ahead than its life plus this
)

// The closed errors. None of them carries an input.
var (
	ErrKey       = errors.New("wsauth: the key is missing or too short")
	ErrFormat    = errors.New("wsauth: the value is not a ticket or a cookie")
	ErrSignature = errors.New("wsauth: the signature does not match")
	ErrType      = errors.New("wsauth: wrong kind of value")
	ErrExpired   = errors.New("wsauth: the value has expired or is dated wrongly")
	ErrHost      = errors.New("wsauth: the value is for another host")
	ErrReplay    = errors.New("wsauth: the ticket was already used")
	ErrFull      = errors.New("wsauth: too many tickets are waiting")
	ErrInput     = errors.New("wsauth: a host or an operator is not acceptable")
	ErrRandom    = errors.New("wsauth: no randomness")
)

// Signer holds the two keys derived from the one key file. Its zero value signs nothing.
type Signer struct {
	ticketKey, cookieKey []byte
}

func derive(key []byte, label string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(label))
	return m.Sum(nil)
}

// NewSigner derives the ticket key and the cookie key from the key file's bytes (at least MinKey of them, and not one byte repeated). The bytes are not kept.
func NewSigner(key []byte) (*Signer, error) {
	if len(key) < MinKey {
		return nil, ErrKey
	}
	same := true
	for _, b := range key[1:] {
		if b != key[0] {
			same = false
			break
		}
	}
	if same {
		return nil, ErrKey
	}
	return &Signer{ticketKey: derive(key, "cirak-ws ticket v1"), cookieKey: derive(key, "cirak-ws cookie v1")}, nil
}

var b64 = base64.RawURLEncoding.Strict()

func sign(key, payload []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(payload)
	return b64.EncodeToString(payload) + "." + b64.EncodeToString(m.Sum(nil))
}

// open verifies the signature (constant time) before it looks at a single field, and returns the signed bytes.
func open(key []byte, v string) ([]byte, error) {
	if len(v) < 3 || len(v) > maxToken || strings.Count(v, ".") != 1 {
		return nil, ErrFormat
	}
	// only the alphabet this package writes: the base64 decoder would skip a CR or LF and so accept a value that is not the one that was signed
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return nil, ErrFormat
		}
	}
	i := strings.IndexByte(v, '.')
	payload, err := b64.DecodeString(v[:i])
	if err != nil || len(payload) == 0 {
		return nil, ErrFormat
	}
	mac, err := b64.DecodeString(v[i+1:])
	if err != nil || len(mac) != macLen {
		return nil, ErrFormat
	}
	m := hmac.New(sha256.New, key)
	m.Write(payload)
	if !hmac.Equal(m.Sum(nil), mac) {
		return nil, ErrSignature
	}
	return payload, nil
}

// ValidHost is a host name as the gate sees it: lower-case DNS characters only, at most 253 bytes. Whether it is a workspace host is wshost's question.
func ValidHost(h string) bool {
	if h == "" || len(h) > maxHostLen {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
			return false
		}
	}
	return h[0] != '.' && h[len(h)-1] != '.'
}

// ValidOperator is a GitHub login: 1 to 39 characters of letters, digits and `-`.
func ValidOperator(o string) bool {
	if o == "" || len(o) > maxOpLen {
		return false
	}
	for i := 0; i < len(o); i++ {
		c := o[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// CleanNext is the path rule (ADR-038 A5 2.2), the one rule that runs when a ticket is minted and again when it is redeemed. A return path is accepted only if it is a whole path: it
// starts with exactly one `/`, its second character is not `/` or `\`, it holds no byte under 0x20, no 0x7f, no `\`, no `%0d`, `%0a` or `%00` in any case, and it is at most 512
// bytes. This package is stricter than the record in one place: a byte of 0x80 or more is refused too (a raw non-ASCII byte in a `Location` header is not a path to hand to a browser).
// Anything that fails the rule becomes "/": the rule never returns an error and never echoes what it refused.
func CleanNext(n string) string {
	if len(n) < 1 || len(n) > MaxNext || n[0] != '/' {
		return "/"
	}
	if len(n) > 1 && (n[1] == '/' || n[1] == '\\') {
		return "/"
	}
	for i := 0; i < len(n); i++ {
		c := n[i]
		if c < 0x20 || c >= 0x7f || c == '\\' {
			return "/"
		}
	}
	low := strings.ToLower(n)
	for _, bad := range []string{"%0d", "%0a", "%00"} {
		if strings.Contains(low, bad) {
			return "/"
		}
	}
	return n
}

// ---- the ticket -------------------------------------------------------------------------------------------------------------------------------------------------------

// Ticket is what a verified ticket says.
type Ticket struct {
	Host     string
	Operator string
	Next     string // always passes the path rule
	JTI      string
	Expires  time.Time
}

// ticketPayload is the signed body. The field order is the order written; a redeemed ticket must re-encode to exactly the same bytes.
type ticketPayload struct {
	V   int    `json:"v"`
	T   string `json:"t"`
	H   string `json:"h"`
	Op  string `json:"op"`
	N   string `json:"n"`
	Exp int64  `json:"exp"`
	J   string `json:"j"`
}

// MintTicket makes a ticket for one host and one operator, carrying the return path `next` (cleaned by the path rule) inside the signed bytes, valid for TicketTTL from now. r is the
// source of the 16 random bytes of the single-use id (crypto/rand's Reader in production).
func (s *Signer) MintTicket(host, operator, next string, now time.Time, r io.Reader) (string, error) {
	if s == nil || s.ticketKey == nil {
		return "", ErrKey
	}
	if !ValidHost(host) || !ValidOperator(operator) {
		return "", ErrInput
	}
	var j [jtiBytes]byte
	if r == nil {
		r = rand.Reader
	}
	if _, err := io.ReadFull(r, j[:]); err != nil {
		return "", ErrRandom
	}
	p, err := json.Marshal(ticketPayload{V: 1, T: "ticket", H: host, Op: operator, N: CleanNext(next), Exp: now.Add(TicketTTL).Unix(), J: b64.EncodeToString(j[:])})
	if err != nil {
		return "", ErrFormat
	}
	return sign(s.ticketKey, p), nil
}

// RedeemTicket checks a ticket presented at `host` and uses its single-use id in `set`. In this order: the signature (before any field is read), the closed decode (the bytes must be
// exactly what MintTicket writes: no other field, none missing, no duplicate, no other order or spacing), the type, the lifetime, the host (byte-equal), the operator, the path rule
// again, and last the single use. A ticket that fails any step is not used up.
func (s *Signer) RedeemTicket(token, host string, now time.Time, set *JTISet) (Ticket, error) {
	if s == nil || s.ticketKey == nil {
		return Ticket{}, ErrKey
	}
	raw, err := open(s.ticketKey, token)
	if err != nil {
		return Ticket{}, err
	}
	var p ticketPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Ticket{}, ErrFormat
	}
	again, err := json.Marshal(p)
	if err != nil || !bytes.Equal(again, raw) || p.V != 1 {
		return Ticket{}, ErrFormat
	}
	if p.T != "ticket" {
		return Ticket{}, ErrType
	}
	exp := time.Unix(p.Exp, 0)
	if !now.Before(exp) || exp.After(now.Add(TicketTTL+skew)) {
		return Ticket{}, ErrExpired
	}
	if !ValidHost(host) || p.H != host {
		return Ticket{}, ErrHost
	}
	if !ValidOperator(p.Op) {
		return Ticket{}, ErrInput
	}
	if jb, err := b64.DecodeString(p.J); err != nil || len(jb) != jtiBytes {
		return Ticket{}, ErrFormat
	}
	if set == nil {
		return Ticket{}, ErrReplay
	}
	if err := set.Use(p.J, exp, now); err != nil {
		return Ticket{}, err
	}
	return Ticket{Host: p.H, Operator: p.Op, Next: CleanNext(p.N), JTI: p.J, Expires: exp}, nil
}

// ---- the cookie -------------------------------------------------------------------------------------------------------------------------------------------------------

// Cookie is what a verified login cookie says.
type Cookie struct {
	Host     string
	Operator string
	Expires  time.Time
}

type cookiePayload struct {
	V   int    `json:"v"`
	T   string `json:"t"`
	H   string `json:"h"`
	Op  string `json:"op"`
	Exp int64  `json:"exp"`
}

// MintCookie makes the login cookie's value for one host and one operator, valid for CookieTTL from now (absolute, not sliding).
func (s *Signer) MintCookie(host, operator string, now time.Time) (string, error) {
	if s == nil || s.cookieKey == nil {
		return "", ErrKey
	}
	if !ValidHost(host) || !ValidOperator(operator) {
		return "", ErrInput
	}
	p, err := json.Marshal(cookiePayload{V: 1, T: "cookie", H: host, Op: operator, Exp: now.Add(CookieTTL).Unix()})
	if err != nil {
		return "", ErrFormat
	}
	return sign(s.cookieKey, p), nil
}

// VerifyCookie checks a login cookie's value presented at `host`, in the same order as a ticket (signature, closed decode, type, lifetime, host, operator).
func (s *Signer) VerifyCookie(value, host string, now time.Time) (Cookie, error) {
	if s == nil || s.cookieKey == nil {
		return Cookie{}, ErrKey
	}
	raw, err := open(s.cookieKey, value)
	if err != nil {
		return Cookie{}, err
	}
	var p cookiePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Cookie{}, ErrFormat
	}
	again, err := json.Marshal(p)
	if err != nil || !bytes.Equal(again, raw) || p.V != 1 {
		return Cookie{}, ErrFormat
	}
	if p.T != "cookie" {
		return Cookie{}, ErrType
	}
	exp := time.Unix(p.Exp, 0)
	if !now.Before(exp) || exp.After(now.Add(CookieTTL+skew)) {
		return Cookie{}, ErrExpired
	}
	if !ValidHost(host) || p.H != host {
		return Cookie{}, ErrHost
	}
	if !ValidOperator(p.Op) {
		return Cookie{}, ErrInput
	}
	return Cookie{Host: p.H, Operator: p.Op, Expires: exp}, nil
}
