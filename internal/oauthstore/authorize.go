package oauthstore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ADR-039 section 4 (B), S2: the authorization request, the consent and the pairing. Everything here is in memory and in the Bridge process; only the grant store is on disk. There is no
// network code in this file: the HTTP side is internal/mcp, the operator's side is the admin socket.

const (
	// MaxPending is the number of authorization requests waiting at once; a fourth is refused.
	MaxPending = 3
	// RequestLife is how long a pending request that the operator has paired, and so its pairing code, lives, counted from the request's start.
	RequestLife = 10 * time.Minute
	// UnpairedLife is how long a request that nobody has paired lives (D143, review #2028 P2-2): short, so an anonymous caller who fills the waiting list holds it for two minutes, not ten.
	// Pairing it gives it the RequestLife.
	UnpairedLife = 2 * time.Minute
	// CodeLifeAuth is the life of the authorization code the consent yields (the code exchange of S3 spends it once).
	CodeLifeAuth = 60 * time.Second
)

// Errors of the authorization side. Each is a closed word that tells nothing about which part of a secret was wrong.
var (
	ErrBadRequest     = errors.New("oauth: the authorization request is not valid")
	ErrLocked         = errors.New("oauth: /authorize is locked until the operator unlocks it")
	ErrTooManyPending = errors.New("oauth: too many authorization requests are waiting")
	ErrRefused        = errors.New("oauth: refused")
	ErrNoRequest      = errors.New("oauth: no such pending request")
)

// AuthRequest is a parsed GET /authorize. State is the value exactly as it came on the wire (still percent-encoded): it is returned byte for byte.
type AuthRequest struct {
	ResponseType, ClientID, Redirect, Challenge, Method, Resource, Scope string
	RawState                                                             string
}

// PendingInfo is what the consent page and `cirak oauth pair` may show: no challenge, no state, no token.
type PendingInfo struct {
	ID, ClientID, Redirect, Resource, Fingerprint string
	Expires                                       time.Time
}

type pending struct {
	PendingInfo
	challenge, rawState, scope string
	started                    time.Time
}

// AuthCode is what one approved consent yields; S3 spends it once at /token.
type AuthCode struct {
	ClientID, Redirect, Resource, Challenge, Owner, Scope string
	Expires                                               time.Time
}

// AuthorizerConfig is what the Bridge knows: its public origin (the issuer), the one resource it serves, and the owner every approved grant belongs to (the configured principal).
type AuthorizerConfig struct {
	Origin, Resource, Owner string
	Now                     func() time.Time
	Random                  io.Reader
}

// Authorizer keeps the pending requests and the authorization codes in memory.
type Authorizer struct {
	st   *Store
	pair *Pairing
	cfg  AuthorizerConfig
	key  [32]byte // the form token's HMAC key, per process, never written

	mu      sync.Mutex
	pending map[string]*pending
	codes   map[string]AuthCode // by the hash of the code
}

// NewAuthorizer makes the authorizer of one store. A nil clock or random source means the real ones.
func NewAuthorizer(st *Store, cfg AuthorizerConfig) *Authorizer {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Random == nil {
		cfg.Random = rand.Reader
	}
	a := &Authorizer{st: st, cfg: cfg, pair: NewPairing(cfg.Now), pending: map[string]*pending{}, codes: map[string]AuthCode{}}
	_, _ = io.ReadFull(cfg.Random, a.key[:])
	return a
}

var challengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// Issuer is the origin that goes into `iss` (RFC 9207).
func (a *Authorizer) Issuer() string { return a.cfg.Origin }

func (a *Authorizer) sweep(now time.Time) {
	for id, p := range a.pending {
		if !now.Before(p.Expires) {
			delete(a.pending, id)
		}
	}
	for h, c := range a.codes {
		if !now.Before(c.Expires) {
			delete(a.codes, h)
		}
	}
}

// fingerprint is the first 8 characters, in the alphabet of the pairing code, of the SHA-256 of the PKCE challenge: the operator compares it between the browser and `cirak oauth pair`.
func fingerprint(challenge string) string {
	h := sha256.Sum256([]byte(challenge))
	var out [8]byte
	var acc uint64
	for _, b := range h[:5] { // 40 bits, 8 symbols of 5 bits
		acc = acc<<8 | uint64(b)
	}
	for i := 7; i >= 0; i-- {
		out[i] = crockford[acc&31]
		acc >>= 5
	}
	return string(out[:])
}

// rawStateOK keeps the state as the client sent it, but only when it can sit in a redirect as it is: printable ASCII that a query value may hold, with no separator of its own.
func rawStateOK(s string) bool {
	if len(s) > 2048 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("-._~%+!*'(),/:@", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// Begin turns a valid GET /authorize into a pending request. It refuses, with one closed error each: a locked /authorize, a request that is not valid (unknown client, a redirect that is
// not one of the client's byte for byte, no or `plain` PKCE, a resource that is not this server, an unknown scope), and a fourth waiting request.
func (a *Authorizer) Begin(r AuthRequest) (PendingInfo, string, error) {
	if locked, err := a.st.Locked(); err != nil || locked {
		if err != nil {
			return PendingInfo{}, "", err
		}
		return PendingInfo{}, "", ErrLocked
	}
	if r.ResponseType != "code" || r.Method != "S256" || !challengeRe.MatchString(r.Challenge) || r.Resource != a.cfg.Resource || !rawStateOK(r.RawState) || !scopeOK(r.Scope) || !a.st.RedirectOK(r.ClientID, r.Redirect) {
		return PendingInfo{}, "", ErrBadRequest
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	a.sweep(now)
	if len(a.pending) >= MaxPending {
		return PendingInfo{}, "", ErrTooManyPending
	}
	id, err := randomText(a.cfg.Random, 10) // 16 characters
	if err != nil {
		return PendingInfo{}, "", err
	}
	p := &pending{PendingInfo: PendingInfo{ID: id, ClientID: r.ClientID, Redirect: r.Redirect, Resource: r.Resource, Fingerprint: fingerprint(r.Challenge), Expires: now.Add(UnpairedLife)},
		challenge: r.Challenge, rawState: r.RawState, scope: r.Scope, started: now}
	a.pending[id] = p
	return p.PendingInfo, a.formToken(id, r.Challenge), nil
}

func scopeOK(s string) bool {
	if s == "" {
		return true
	}
	for _, t := range strings.Split(s, " ") {
		if t != "offline_access" {
			return false
		}
	}
	return true
}

// formToken is the consent form's token: an HMAC over the request id and its PKCE challenge under this process's key. It cannot be made for another request, and it dies with its request.
func (a *Authorizer) formToken(id, challenge string) string {
	m := hmac.New(sha256.New, a.key[:])
	m.Write([]byte("form\x00" + id + "\x00" + challenge))
	return hex.EncodeToString(m.Sum(nil))
}

// Pending lists the waiting requests, oldest first (the operator's `cirak oauth pair`).
func (a *Authorizer) Pending() []PendingInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(a.cfg.Now())
	out := make([]PendingInfo, 0, len(a.pending))
	for _, p := range a.pending {
		out = append(out, p.PendingInfo)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Expires.Before(out[j].Expires) || out[i].Expires.Equal(out[j].Expires) && out[i].ID < out[j].ID
	})
	return out
}

// Show returns the pending request of a consent page again (a wrong code shows the page once more), and only to a caller that holds the request's own form token: the request id is not a
// secret (it is in the journal and in the operator's listing), so the id alone gets nothing, and the token is never handed to a caller that did not present it (review #2028 P2-1).
func (a *Authorizer) Show(id, formToken string) (PendingInfo, string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(a.cfg.Now())
	p := a.pending[id]
	if p == nil {
		return PendingInfo{}, "", false
	}
	want := a.formToken(id, p.challenge)
	if subtle.ConstantTimeCompare([]byte(formToken), []byte(want)) != 1 {
		return PendingInfo{}, "", false
	}
	return p.PendingInfo, want, true
}

// Drop ends one waiting request and its pairing code at once (D143, `cirak oauth pair --drop`): the operator's act, through the admin socket only. It is not a wrong try and counts toward
// no lockout. An unknown or ended request is ErrNoRequest.
func (a *Authorizer) Drop(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(a.cfg.Now())
	if a.pending[id] == nil {
		return ErrNoRequest
	}
	delete(a.pending, id)
	a.pair.Forget(id)
	return nil
}

// Pair issues the pairing code of one pending request and returns it: the operator's act, made only through the admin socket (Pairing.Issue resets the try count, so no request of the
// connector may reach it). A second Pair for the same request replaces the first code.
func (a *Authorizer) Pair(id string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sweep(a.cfg.Now())
	if a.pending[id] == nil {
		return "", ErrNoRequest
	}
	code, err := NewPairingCode(a.cfg.Random)
	if err != nil {
		return "", err
	}
	a.pair.Issue(id, code)
	p := a.pending[id]
	p.Expires = p.started.Add(RequestLife) // a paired request keeps the ten minutes it always had, from its start
	return code, nil
}

// Approval is the outcome of a consent that was accepted.
type Approval struct {
	// Location is the redirect URI with code, state (byte for byte) and iss.
	Location string
	ClientID string
	Request  string
}

// Approve spends the pairing code typed on the consent page of request id. Every refusal is ErrRefused, whatever was wrong (the request, the token or the code), so nothing tells which part was.
// The third wrong try for a code, from whatever source, kills the code and its request and counts toward the lockout. One request yields at most one authorization code.
func (a *Authorizer) Approve(id, formToken, code string) (Approval, error) {
	if locked, err := a.st.Locked(); err != nil || locked {
		return Approval{}, ErrRefused // a locked /authorize approves nothing, whatever was typed
	}
	a.mu.Lock()
	now := a.cfg.Now()
	a.sweep(now)
	p := a.pending[id]
	if p == nil || subtle.ConstantTimeCompare([]byte(formToken), []byte(a.formToken(id, p.challenge))) != 1 {
		a.mu.Unlock()
		return Approval{}, ErrRefused
	}
	switch a.pair.Spend(id, code) {
	case Wrong:
		a.mu.Unlock()
		return Approval{}, ErrRefused
	case Invalidated:
		delete(a.pending, id)
		a.mu.Unlock()
		_, _ = a.st.RecordInvalidated()
		return Approval{}, ErrRefused
	}
	delete(a.pending, id) // one request, one code
	raw, err := newSecret(a.cfg.Random, "cac_")
	if err != nil {
		a.mu.Unlock()
		return Approval{}, err
	}
	a.codes[hashOf(raw)] = AuthCode{ClientID: p.ClientID, Redirect: p.Redirect, Resource: p.Resource, Challenge: p.challenge, Owner: a.cfg.Owner, Scope: p.scope, Expires: now.Add(CodeLifeAuth)}
	state := ""
	if p.rawState != "" {
		state = "&state=" + p.rawState
	}
	sep := "?"
	if strings.Contains(p.Redirect, "?") {
		sep = "&"
	}
	loc := p.Redirect + sep + "code=" + url.QueryEscape(raw) + state + "&iss=" + url.QueryEscape(a.cfg.Origin)
	a.mu.Unlock()
	return Approval{Location: loc, ClientID: p.ClientID, Request: id}, nil
}

// TakeCode spends an authorization code: once, within CodeLifeAuth. The code exchange of S3 calls it; an unknown, spent or expired code is false.
func (a *Authorizer) TakeCode(code string) (AuthCode, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := hashOf(code)
	c, ok := a.codes[h]
	if !ok {
		return AuthCode{}, false
	}
	delete(a.codes, h)
	if !a.cfg.Now().Before(c.Expires) {
		return AuthCode{}, false
	}
	return c, true
}

// Locked says /authorize must answer 429 (three killed codes in an hour, until `cirak oauth unlock`).
func (a *Authorizer) Locked() (bool, error) { return a.st.Locked() }

// ShortID is a request id as the logs name it: its first six characters, and only when the value has the shape of an id (16 characters of a-z and 2-7); anything else is "". A request id
// is not a secret, but the logs hold the short form only (review #2028 P3-2), so a journal reader has no whole id to work with.
func ShortID(id string) string {
	if len(id) != 16 {
		return ""
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return ""
		}
	}
	return id[:6]
}
