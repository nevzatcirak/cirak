package console

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/oidccheck"
)

// LOGIN-L1 (ADR-031 Amendment A4, D141 and D144): the gate signs a person in through one generic OIDC provider itself: an authorization-code flow with PKCE S256, an exact redirect URI, `state`
// bound to the browser, `nonce`, a checked ID token and an identity of `(iss, sub)` that must be in the person's list. It is a second way in beside the forward-auth path (console.login=both);
// with the default (proxy) none of this exists and the gate is byte for byte what it was. A signed-in browser holds an opaque session id; the gate holds the session in memory (a restart signs
// everyone out, a logout ends it at once). Signing in gives no rights beyond the allowlist: a provider that authenticates a stranger lets nobody in.

const (
	loginPrefix   = "/login/oidc/"
	loginStart    = loginPrefix + "start"
	loginCallback = loginPrefix + "callback"
	loginLogout   = loginPrefix + "logout"
	loginTest     = loginPrefix + "test" // LOGIN-L2: the test of the provider, opened by a ticket a shell asked for
	loginLink     = loginPrefix + "link" // LOGIN-L2b-2 (D161): link a second subject after a fresh login, opened by a link ticket the socket made
	stateCookie   = "__Host-cirak_oidc"
	sessionCookie = "__Host-cirak_session"

	oidcTimeout     = 5 * time.Second  // every call to the provider
	pendingTTL      = 10 * time.Minute // a login must come back within this (the life of the sealed cookie)
	maxOutbound     = 4                // calls to the provider in flight at once; past it a new login is told to try again (D147)
	maxSpentLogins  = 4096             // the cookies already used for an exchange that are remembered until they expire
	maxSessions     = 16
	defaultSession  = 8 * time.Hour
	maxProviderBody = 256 << 10
	discoveryTTL    = 10 * time.Minute
	keyRefetchEvery = time.Minute
	clockSkew       = 30 * time.Second
)

// OIDCOptions are the settings of the one provider (console.login_providers) and the way the gate speaks to it.
type OIDCOptions struct {
	Issuer       string
	ClientID     string
	ClientSecret []byte
	Identities   []config.ConsoleLoginIdentity
	// LoginHost is the one console host the flow runs on (the first of console.hosts): the redirect URI is https://<LoginHost>/login/oidc/callback, exactly.
	LoginHost string
	// Client is the provider's HTTP client (a test seam); nil makes one with a bounded timeout that follows no redirect.
	Client *http.Client
	// AllowPrivate lets the default client call a loopback, private or unique-local address (not link-local, never multicast): the operator's own configuration named the provider (FIX-2269).
	AllowPrivate bool
	// AllowHTTP lets a test use an http issuer; the configuration refuses one.
	AllowHTTP bool
	// SessionTTL is how long a session lives; zero means eight hours.
	SessionTTL time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// State is the state of the provider (LOGIN-L2): people sign in only while it is on, and a test of it is made through the test route. nil is a provider that is always on and cannot be
	// tested (the L1 tests).
	State LoginStateGate
}

// loginPayload is what a login in flight is: it lives in the browser's own cookie, sealed (D147), never in a table of the gate, so no number of starts can push a person's login out.
type loginPayload struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	ID       string `json:"i"`           // good for one exchange: remembered in l.spent until it expires
	Made     int64  `json:"t"`           // unix nanoseconds
	Test     bool   `json:"x,omitempty"` // a test of the provider (LOGIN-L2): it records a passed test and makes no session; sealed with the rest, so the browser cannot change it
	Link     bool   `json:"l,omitempty"` // a link (LOGIN-L2b-2): a fresh login whose subject is held as a pending link; no session; sealed like Test
	PL       string `json:"o,omitempty"` // the operator whose pending link this login is for (FIX-2234)
}

type oidcSession struct {
	operator string
	expires  time.Time
}

type oidcLogin struct {
	o      OIDCOptions
	client *http.Client
	now    func() time.Time
	ttl    time.Duration

	// aead seals the logins in flight; its key is made at start and held in memory only, so a restart ends the logins in flight (D147).
	aead  cipher.AEAD
	slots chan struct{} // the calls to the provider that may be in flight at once

	mu        sync.Mutex
	pend      map[string]*pendingLink // the pending links, by operator (FIX-2234)
	spent     map[string]time.Time    // id of a sealed login that was used for an exchange -> when its cookie expires
	sessions  map[[32]byte]oidcSession
	disc      *discoveryDoc
	discAt    time.Time
	keys      []byte
	keysAt    time.Time
	lastFetch time.Time // the last refetch of the key set made for an unknown kid
}

type discoveryDoc struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	Methods               []string `json:"code_challenge_methods_supported"`
	AuthMethods           []string `json:"token_endpoint_auth_methods_supported"`
}

func newOIDCLogin(o OIDCOptions) (*oidcLogin, error) {
	if !o.AllowHTTP && !config.ValidConsoleLoginIssuer(o.Issuer) {
		return nil, errors.New("the OIDC issuer must be an https URL without a query, fragment, user or trailing slash")
	}
	if o.ClientID == "" || len(o.ClientSecret) == 0 || len(o.Identities) == 0 || len(o.Identities) > config.MaxLoginIdentities {
		return nil, errors.New("the OIDC login needs a client id, a client secret and one to four identities")
	}
	if !ValidHost(o.LoginHost) {
		return nil, errors.New("the OIDC login host is not a console host")
	}
	for _, id := range o.Identities {
		if !config.ValidConsoleLoginSub(id.Sub) {
			return nil, errors.New("an OIDC identity has no valid sub")
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, errors.New("no randomness for the login key")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	l := &oidcLogin{o: o, client: o.Client, now: o.Now, ttl: o.SessionTTL, aead: aead, slots: make(chan struct{}, maxOutbound), spent: map[string]time.Time{}, sessions: map[[32]byte]oidcSession{}, pend: map[string]*pendingLink{}}
	if l.now == nil {
		l.now = time.Now
	}
	if l.ttl <= 0 {
		l.ttl = defaultSession
	}
	if l.client == nil {
		l.client = &http.Client{Timeout: oidcTimeout}
		if !o.AllowHTTP { // AllowHTTP is the tests' knob (an http issuer on loopback); a configuration never has it
			l.client.Transport = publicOnlyTransport(o.AllowPrivate)
		}
	}
	// the provider may never send the gate somewhere else with a redirect: a redirect is an answer, not a path to follow
	hc := *l.client
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	l.client = &hc
	return l, nil
}

func (l *oidcLogin) redirectURI() string { return "https://" + l.o.LoginHost + loginCallback }

func randomText(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("console: no randomness") // a gate that cannot make a state must not make a weak one
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// errProviderAddress is the dial refusal of an address the console does not call (FIX-2269): it reaches the journal and the page as `provider_address`, not as "unreachable".
var errProviderAddress = errors.New("provider address is not one the console calls")

// errBusy is the answer of a call that finds every outbound slot taken.
var errBusy = errors.New("login busy")

// getBounded does one GET or POST to the provider and reads at most maxProviderBody bytes; the status must be 200.
func (l *oidcLogin) do(ctx context.Context, req *http.Request) ([]byte, error) {
	select { // a small number of calls at once (D147): past it a new login is told to try again; the forward-auth path and a valid session never come here
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	default:
		return nil, errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, oidcTimeout)
	defer cancel()
	resp, err := l.client.Do(req.WithContext(ctx))
	if err != nil {
		if errors.Is(err, errProviderAddress) {
			return nil, errProviderAddress
		}
		return nil, errors.New("provider unreachable")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBody+1))
	if err != nil || len(b) > maxProviderBody || resp.StatusCode != http.StatusOK {
		return nil, errors.New("provider answered badly")
	}
	return b, nil
}

func (l *oidcLogin) httpsOK(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || p.User != nil || p.Fragment != "" {
		return false
	}
	return p.Scheme == "https" || (l.o.AllowHTTP && p.Scheme == "http")
}

// discovery reads the provider's document (cached ten minutes). Its issuer must be the configured one byte for byte and S256 must be offered: a provider that does not is not used.
func (l *oidcLogin) discovery(ctx context.Context) (*discoveryDoc, error) {
	l.mu.Lock()
	if l.disc != nil && l.now().Sub(l.discAt) < discoveryTTL {
		d := l.disc
		l.mu.Unlock()
		return d, nil
	}
	l.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, l.o.Issuer+"/.well-known/openid-configuration", nil)
	b, err := l.do(ctx, req)
	if err != nil {
		return nil, err
	}
	var d discoveryDoc
	if json.Unmarshal(b, &d) != nil || d.Issuer != l.o.Issuer || !l.httpsOK(d.AuthorizationEndpoint) || !l.httpsOK(d.TokenEndpoint) || !l.httpsOK(d.JWKSURI) {
		return nil, errors.New("provider discovery is not acceptable")
	}
	s256 := false
	for _, m := range d.Methods {
		if m == "S256" {
			s256 = true
		}
	}
	if !s256 {
		return nil, errors.New("provider does not offer S256")
	}
	l.mu.Lock()
	l.disc, l.discAt = &d, l.now()
	l.mu.Unlock()
	return &d, nil
}

// keySet returns the provider's keys (cached ten minutes). For a token whose kid is not in the cache it fetches once more, at most once a minute.
func (l *oidcLogin) keySet(ctx context.Context, d *discoveryDoc, kid string) ([]byte, error) {
	l.mu.Lock()
	fresh := l.keys != nil && l.now().Sub(l.keysAt) < discoveryTTL
	known := fresh && (kid == "" || oidccheck.HasKey(l.keys, kid))
	canRefetch := l.now().Sub(l.lastFetch) >= keyRefetchEvery
	if known || (fresh && !canRefetch) {
		k := l.keys
		l.mu.Unlock()
		return k, nil
	}
	if fresh {
		l.lastFetch = l.now()
	}
	l.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, d.JWKSURI, nil)
	b, err := l.do(ctx, req)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.keys, l.keysAt = b, l.now()
	l.mu.Unlock()
	return b, nil
}

// begin makes one login in flight: the authorization URL and the value of the browser's cookie that holds the whole login, sealed (D147). Nothing is kept per start, so a flood of starts
// cannot push a person's login out, and the starts need no cap of their own.
// signIn says whether people may sign in now: the provider is on (a nil State is an always-on provider).
func (l *oidcLogin) signIn() bool { return l.o.State == nil || l.o.State.SignIn() }

// identities are the provider's identities now: the configured ones and the ones the console linked (LOGIN-L2b-2). A State that cannot say keeps the configured ones.
func (l *oidcLogin) identities() []config.ConsoleLoginIdentity {
	if il, ok := l.o.State.(identityLister); ok {
		return il.Identities()
	}
	return l.o.Identities
}

func (l *oidcLogin) begin(ctx context.Context, test, link bool, linkOp string) (authURL, cookie string, err error) {
	d, err := l.discovery(ctx)
	if err != nil {
		return "", "", err
	}
	p := loginPayload{State: randomText(32), Nonce: randomText(32), Verifier: randomText(48), ID: randomText(16), Made: l.now().UnixNano(), Test: test, Link: link, PL: linkOp}
	sum := sha256.Sum256([]byte(p.Verifier))
	cookie, err = l.seal(p)
	if err != nil {
		return "", "", err
	}
	q := url.Values{"response_type": {"code"}, "client_id": {l.o.ClientID}, "redirect_uri": {l.redirectURI()}, "scope": {"openid"}, "state": {p.State}, "nonce": {p.Nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if link { // a fresh login (ADR-031 A4 section 2): the provider is asked to authenticate again, and the gate checks auth_time itself on return
		q.Set("prompt", "login")
		q.Set("max_age", "0")
	}
	u, _ := url.Parse(d.AuthorizationEndpoint)
	if u.RawQuery != "" {
		u.RawQuery += "&" + q.Encode()
	} else {
		u.RawQuery = q.Encode()
	}
	return u.String(), cookie, nil
}

const sealAAD = "cirak console login v1"

func (l *oidcLogin) seal(p loginPayload) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, l.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(l.aead.Seal(nonce, nonce, b, []byte(sealAAD))), nil
}

// open reads a sealed login back; a value that was not sealed by this gate since it started (another key, a cut or changed byte, a restart) does not open.
func (l *oidcLogin) open(v string) (loginPayload, bool) {
	var p loginPayload
	if len(v) < 20 || len(v) > 1024 {
		return p, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(v)
	ns := l.aead.NonceSize()
	if err != nil || len(raw) <= ns {
		return p, false
	}
	pt, err := l.aead.Open(nil, raw[:ns], raw[ns:], []byte(sealAAD))
	if err != nil || json.Unmarshal(pt, &p) != nil || p.State == "" || p.Nonce == "" || p.Verifier == "" || p.ID == "" {
		return p, false
	}
	return p, true
}

// release gives a login back that was taken but whose exchange never ran because every outbound slot was busy: the same callback may be tried again.
func (l *oidcLogin) release(id string) {
	l.mu.Lock()
	delete(l.spent, id)
	l.mu.Unlock()
}

// take opens the login of a callback and uses it up: it must open, be for this `state`, be younger than ten minutes and not have been used for an exchange before (a cookie is good for one
// exchange). The used ones are remembered until they expire, in a bounded set that is looked at only after a cookie opened; when it is full the oldest mark goes (such a cookie's code is
// single-use at the provider as well), so the set never turns a person away.
func (l *oidcLogin) take(cookie, state string) (loginPayload, bool) {
	p, ok := l.open(cookie)
	if !ok || subtle.ConstantTimeCompare([]byte(p.State), []byte(state)) != 1 {
		return p, false
	}
	now := l.now()
	made := time.Unix(0, p.Made)
	if now.Sub(made) > pendingTTL || made.After(now.Add(clockSkew)) {
		return p, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, used := l.spent[p.ID]; used {
		return p, false
	}
	for id, exp := range l.spent {
		if !now.Before(exp) {
			delete(l.spent, id)
		}
	}
	if len(l.spent) >= maxSpentLogins {
		oldest, at := "", time.Time{}
		for id, exp := range l.spent {
			if oldest == "" || exp.Before(at) {
				oldest, at = id, exp
			}
		}
		delete(l.spent, oldest)
	}
	l.spent[p.ID] = made.Add(pendingTTL)
	return p, true
}

// the closed reasons a login is refused or fails with (the journal and the page say these and nothing the provider sent)
const (
	reasonState    = "state"
	reasonProvider = "provider_error"
	reasonDown     = "provider_down"
	reasonAddress  = config.ReasonProviderAddress // the provider's address is one the console does not call (FIX-2269)
	reasonToken    = "token_exchange"
	reasonID       = "id_token"
	reasonIdentity = "identity"
	reasonBusy     = "busy"         // every outbound slot is taken: the person is told to try again, nothing is counted against anybody
	reasonStale    = "stale_login"  // a link whose login was not fresh (LOGIN-L2b-2)
	reasonLink     = "link"         // the subject could not be linked: it is known, the list is full, or the way in would close
	reasonOff      = "provider_off" // the provider is not on (LOGIN-L2): nobody signs in through it
	reasonTicket   = "ticket"       // the test route was opened without a good ticket
)

// reasonOf is the closed reason of a failed call to the provider: busy when no slot was free, else def.
func reasonOf(err error, def string) string {
	if errors.Is(err, errBusy) {
		return reasonBusy
	}
	if errors.Is(err, errProviderAddress) {
		return reasonAddress
	}
	return def
}

// finish completes a login: the state is used once, the code is exchanged, the ID token is checked and the identity is looked up. It returns the session id and the operator label, or the reason.
func (l *oidcLogin) finish(ctx context.Context, p loginPayload, code string) (sid, operator, reason string) {
	now := l.now()
	d, err := l.discovery(ctx)
	if err != nil {
		return "", "", reasonOf(err, reasonDown)
	}
	idToken, reason := l.exchange(ctx, d, code, p.Verifier)
	if reason != "" {
		return "", "", reason
	}
	sub, cl, reason := l.checkTokenClaims(ctx, d, idToken, p.Nonce, now)
	if reason != "" {
		return "", "", reason
	}
	if p.Link { // a link: the login had to be fresh, and the subject must be nobody's yet; it is added, no session is made (LOGIN-L2b-2)
		if !freshLogin(cl, now) {
			return "", "", reasonStale
		}
		return "", sub, "" // the subject goes back in the operator's place: the callback holds it as a pending link, it adds nothing
	}
	if p.Test { // a test: the subject must be one of the identities, and what is recorded is the passed test; no session is made
		if l.o.State == nil || l.o.State.Tested(sub) != nil {
			return "", "", reasonIdentity
		}
		return "", "", ""
	}
	if !l.signIn() { // the provider was turned off or reset since this login began
		return "", "", reasonOff
	}
	op := ""
	for _, id := range l.identities() {
		if subtle.ConstantTimeCompare([]byte(id.Sub), []byte(sub)) == 1 {
			op = id.Name
			if op == "" {
				h := sha256.Sum256([]byte(l.o.Issuer + "\x00" + sub))
				op = "oidc-" + hex.EncodeToString(h[:4])
			}
		}
	}
	if op == "" {
		return "", "", reasonIdentity
	}
	sid = randomText(32)
	key := sha256.Sum256([]byte(sid))
	l.mu.Lock()
	for k, s := range l.sessions {
		if !now.Before(s.expires) {
			delete(l.sessions, k)
		}
	}
	if len(l.sessions) >= maxSessions { // the oldest goes: a person has a few browsers, not a few hundred
		var oldest [32]byte
		var at time.Time
		for k, s := range l.sessions {
			if at.IsZero() || s.expires.Before(at) {
				oldest, at = k, s.expires
			}
		}
		delete(l.sessions, oldest)
	}
	l.sessions[key] = oidcSession{operator: op, expires: now.Add(l.ttl)}
	l.mu.Unlock()
	return sid, op, ""
}

func (l *oidcLogin) exchange(ctx context.Context, d *discoveryDoc, code, verifier string) (string, string) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {l.redirectURI()}, "client_id": {l.o.ClientID}, "code_verifier": {verifier}}
	post := false
	for _, m := range d.AuthMethods {
		if m == "client_secret_post" {
			post = true
		}
	}
	if post {
		form.Set("client_secret", string(l.o.ClientSecret))
	}
	req, _ := http.NewRequest(http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if !post {
		req.SetBasicAuth(url.QueryEscape(l.o.ClientID), url.QueryEscape(string(l.o.ClientSecret)))
	}
	b, err := l.do(ctx, req)
	if err != nil {
		return "", reasonOf(err, reasonToken)
	}
	var tr struct {
		TokenType string `json:"token_type"`
		IDToken   string `json:"id_token"`
	}
	if json.Unmarshal(b, &tr) != nil || tr.IDToken == "" || !strings.EqualFold(tr.TokenType, "Bearer") {
		return "", reasonToken
	}
	return tr.IDToken, ""
}

// checkToken verifies the signature and the claims of the ID token and returns its `sub`.
func (l *oidcLogin) checkToken(ctx context.Context, d *discoveryDoc, token, nonce string, now time.Time) (string, string) {
	sub, _, reason := l.checkTokenClaims(ctx, d, token, nonce, now)
	return sub, reason
}

// checkTokenClaims is checkToken that also gives the verified claims (the link needs auth_time).
func (l *oidcLogin) checkTokenClaims(ctx context.Context, d *discoveryDoc, token, nonce string, now time.Time) (string, map[string]any, string) {
	keys, err := l.keySet(ctx, d, oidccheck.KeyIDOf(token))
	if err != nil {
		return "", nil, reasonOf(err, reasonDown)
	}
	cl, err := oidccheck.VerifyIDToken(token, keys)
	if err != nil {
		return "", nil, reasonID
	}
	if !l.claimsOK(cl, nonce, now) {
		return "", nil, reasonID
	}
	sub, _ := cl["sub"].(string)
	return sub, cl, ""
}

// freshLogin is the check of a login that had to be fresh (ADR-031 A4 section 2): auth_time must be present, not older than a minute and a skew, and not ahead of now by more than the skew. A
// missing, stale or future auth_time is never a pass.
func freshLogin(cl map[string]any, now time.Time) bool {
	at, ok := claimTime(cl["auth_time"])
	return ok && !at.After(now.Add(clockSkew)) && now.Sub(at) <= time.Minute+clockSkew
}

// claimsOK is the check of the ID token's claims (OIDC Core 3.1.3.7): issuer, audience, nonce, expiry and the two not-before times, and a valid `sub`.
func (l *oidcLogin) claimsOK(cl map[string]any, nonce string, now time.Time) bool {
	if iss, _ := cl["iss"].(string); iss != l.o.Issuer {
		return false
	}
	if !l.audOK(cl) {
		return false
	}
	if n, ok := cl["nonce"].(string); !ok || nonce == "" || subtle.ConstantTimeCompare([]byte(n), []byte(nonce)) != 1 {
		return false
	}
	exp, ok := claimTime(cl["exp"])
	if !ok || !now.Before(exp.Add(clockSkew)) {
		return false
	}
	// iat is REQUIRED in an ID token (OIDC Core 2) and must not be in the future beyond the skew (FIX-2035, P2-1 of review #2127); nbf is judged only when present.
	iat, ok := claimTime(cl["iat"])
	if !ok || iat.After(now.Add(clockSkew)) {
		return false
	}
	if v, has := cl["nbf"]; has {
		if t, ok := claimTime(v); !ok || t.After(now.Add(clockSkew)) {
			return false
		}
	}
	sub, _ := cl["sub"].(string)
	return config.ValidConsoleLoginSub(sub)
}

// audOK: `aud` is the client id, or a list that holds it; with several audiences `azp` must be the client id too (OIDC Core 3.1.3.7), and a present `azp` is always the client id.
func (l *oidcLogin) audOK(cl map[string]any) bool {
	has, n := false, 0
	switch a := cl["aud"].(type) {
	case string:
		has, n = a == l.o.ClientID, 1
	case []any:
		n = len(a)
		for _, v := range a {
			if s, _ := v.(string); s == l.o.ClientID {
				has = true
			}
		}
	}
	if !has {
		return false
	}
	azp, present := cl["azp"]
	if present {
		s, _ := azp.(string)
		return s == l.o.ClientID
	}
	return n == 1
}

func claimTime(v any) (time.Time, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f > 1<<40 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

// session says who a request's session cookie is (exactly one cookie of the name, one that the gate holds and that has not expired).
func (l *oidcLogin) session(r *http.Request) (string, bool) {
	var val string
	n := 0
	for _, c := range r.Cookies() {
		if c.Name == sessionCookie {
			val, n = c.Value, n+1
		}
	}
	if n != 1 || len(val) < 32 || len(val) > 128 {
		return "", false
	}
	if !l.signIn() { // a provider that is off (or reset) ends every session at once, whatever the gate still holds in memory
		return "", false
	}
	key := sha256.Sum256([]byte(val))
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sessions[key]
	if !ok || !l.now().Before(s.expires) {
		delete(l.sessions, key)
		return "", false
	}
	return s.operator, true
}

func (l *oidcLogin) end(r *http.Request) {
	for _, c := range r.Cookies() {
		if c.Name == sessionCookie {
			key := sha256.Sum256([]byte(c.Value))
			l.mu.Lock()
			delete(l.sessions, key)
			l.mu.Unlock()
		}
	}
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// serveLogin is the three routes of the flow. They are GET only, on the login host only, behind the gate's host and Origin checks. Nothing in them counts into the failure budget of the forward-auth path and no budget is looked at before them (D147).
func (g *Gate) serveLogin(w http.ResponseWriter, r *http.Request, peer string) {
	l := g.oidc
	t := target{template: r.URL.Path}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		g.refuse(w, peer, http.StatusMethodNotAllowed, "method", false, t)
		return
	}
	if bodyPresent(r) {
		g.refuse(w, peer, http.StatusBadRequest, "body", false, t)
		return
	}
	if r.URL.Path != loginStart && r.URL.Path != loginCallback && r.URL.Path != loginLogout && r.URL.Path != loginTest && r.URL.Path != loginLink {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return
	}
	host, ok := g.checkHost(r)
	if !ok || host != l.o.LoginHost {
		g.refuse(w, peer, http.StatusForbidden, "host", false, t) // D147: a refusal of a login route never counts into the budget of the forward-auth path
		return
	}
	if !originOK(r, host) {
		g.refuse(w, peer, http.StatusForbidden, "origin", false, t)
		return
	}
	switch r.URL.Path {
	case loginLogout:
		if r.URL.RawQuery != "" {
			g.refuse(w, peer, http.StatusNotFound, "path", false, t)
			return
		}
		// SameSite=Lax sends the session on a cross-site navigation, so a page of another site could end the session with a link (review #2086, P3-1): when the browser says where the
		// request comes from, it must be this site or the address bar. A client that sends no header (a script) is as free as before.
		if v := headerValues(r.Header, "Sec-Fetch-Site"); len(v) > 1 || len(v) == 1 && v[0] != "same-origin" && v[0] != "none" {
			g.refuse(w, peer, http.StatusForbidden, "origin", false, t) // a login route never counts (D147)
			return
		}
		l.end(r)
		clearCookie(w, sessionCookie)
		g.journal(Access{Route: loginLogout, Outcome: "logout", Via: "oidc"})
		http.Redirect(w, r, "/", http.StatusFound)
	case loginStart, loginTest, loginLink:
		test, link := r.URL.Path == loginTest, r.URL.Path == loginLink
		linkOp := ""
		if test || link {
			// the test is opened by one ticket a shell asked for (`cirak console login test`), in the query, exactly once; the route reads no proxy identity (it is outside forward-auth)
			q := r.URL.Query()
			ok := len(q) == 1 && len(q["ticket"]) == 1
			if ok && link {
				linkOp, ok = l.startLink(r, q["ticket"][0]) // the browser must hold the cookie of the operator's pending link: a URL alone is nothing
			} else if ok {
				ok = l.ticketOK(false, q["ticket"][0])
			}
			if !ok {
				g.journal(Access{Route: r.URL.Path, Outcome: "refused", Reason: reasonTicket, Via: "oidc"})
				g.refuse(w, peer, http.StatusForbidden, "identity", false, t) // a login route never counts (D147)
				return
			}
		} else {
			if r.URL.RawQuery != "" {
				g.refuse(w, peer, http.StatusNotFound, "path", false, t)
				return
			}
			if !l.signIn() { // the provider is not on: the start does not exist for anybody
				g.journal(Access{Route: loginStart, Outcome: "refused", Reason: reasonOff, Via: "oidc"})
				g.refuse(w, peer, http.StatusNotFound, "path", false, t)
				return
			}
		}
		authURL, sealed, err := l.begin(r.Context(), test, link, linkOp)
		if err != nil {
			reason := reasonOf(err, reasonDown)
			g.journal(Access{Route: loginStart, Outcome: "failed", Reason: reason, Via: "oidc"})
			setSecurityHeaders(w.Header())
			if reason == reasonBusy {
				tryAgain(w)
				return
			}
			http.Error(w, "login unavailable\n", http.StatusServiceUnavailable)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: sealed, Path: "/", MaxAge: int(pendingTTL / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		g.journal(Access{Route: r.URL.Path, Outcome: "started", Via: "oidc"})
		http.Redirect(w, r, authURL, http.StatusFound)
	case loginCallback:
		g.serveCallback(w, r, peer)
	}
}

// tryAgain is the answer to a new login while every outbound slot is taken: for the login only, never for the forward-auth path or a valid session (D147).
// ticketOK spends the ticket of a shell (test) or of the socket (link). A State that cannot spend one refuses.
func (l *oidcLogin) ticketOK(link bool, ticket string) bool {
	if l.o.State == nil {
		return false
	}
	return !link && l.o.State.Ticket(ticket) == nil
}

func tryAgain(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	http.Error(w, "try again\n", http.StatusTooManyRequests)
}

func (g *Gate) serveCallback(w http.ResponseWriter, r *http.Request, peer string) {
	l := g.oidc
	fail := func(status int, reason string) {
		clearCookie(w, stateCookie)
		// D147: nothing here counts into the failure budget of the forward-auth path, and nothing of the login routes is looked at before a forward-auth request or a valid session
		if g.observe != nil {
			g.observe("login_" + reason)
		}
		g.journal(Access{Route: loginCallback, Outcome: "refused", Reason: reason, Via: "oidc"})
		setSecurityHeaders(w.Header())
		http.Error(w, refusalText[status], status)
	}
	q := r.URL.Query()
	one := func(k string) (string, bool) {
		v := q[k]
		if len(v) != 1 || len(v[0]) > 2048 {
			return "", false
		}
		return v[0], true
	}
	state, ok := one("state")
	var c *http.Cookie
	n := 0
	for _, ck := range r.Cookies() {
		if ck.Name == stateCookie {
			c, n = ck, n+1
		}
	}
	if !ok || n != 1 {
		fail(http.StatusForbidden, reasonState) // no state, or not exactly one cookie: refused before anything outbound
		return
	}
	p, taken := l.take(c.Value, state) // the cookie must open, match `state`, be fresh and unused: otherwise refused before any call to the provider
	if !taken {
		fail(http.StatusForbidden, reasonState)
		return
	}
	if _, has := q["error"]; has {
		fail(http.StatusForbidden, reasonProvider)
		return
	}
	if iss, has := q["iss"]; has && (len(iss) != 1 || iss[0] != l.o.Issuer) { // RFC 9207: a response from another issuer is a mix-up
		fail(http.StatusForbidden, reasonProvider)
		return
	}
	code, ok := one("code")
	if !ok || code == "" {
		fail(http.StatusForbidden, reasonProvider)
		return
	}
	sid, op, reason := l.finish(r.Context(), p, code)
	if reason == reasonBusy {
		l.release(p.ID) // nothing was exchanged: the person may reload the callback, the cookie stays
		g.journal(Access{Route: loginCallback, Outcome: "failed", Reason: reasonBusy, Via: "oidc"})
		setSecurityHeaders(w.Header())
		tryAgain(w)
		return
	}
	if reason != "" {
		st := http.StatusForbidden
		if reason == reasonDown || reason == reasonAddress {
			st = http.StatusBadGateway
		}
		fail(st, reason)
		return
	}
	clearCookie(w, stateCookie)
	if p.Link { // a fresh login passed: the subject is only PENDING; the person confirms it on the console, in this browser (FIX-2234)
		if !l.holdSub(r, p.PL, op) {
			fail(http.StatusForbidden, reasonLink)
			return
		}
		g.journal(Access{Route: loginCallback, Outcome: "link_pending", Via: "oidc"})
		setSecurityHeaders(w.Header())
		http.Error(w, "The login passed. Nothing is linked yet: confirm it on the console's login page, in this browser, within ten minutes.\n", http.StatusOK)
		return
	}
	if p.Test { // a passed test: recorded, no session
		g.journal(Access{Route: loginCallback, Outcome: "tested", Via: "oidc"})
		setSecurityHeaders(w.Header())
		http.Error(w, "The login test passed. Go back to the console's Sign-in page and turn the sign-in on there (it asks for a code from `cirak console login code`), or run `cirak console login on` in a shell.\n", http.StatusOK)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sid, Path: "/", MaxAge: int(l.ttl / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	g.journal(Access{Operator: op, Route: loginCallback, Outcome: "login", Via: "oidc"})
	http.Redirect(w, r, "/", http.StatusFound)
}

// publicOnlyTransport is the default transport of the provider's client (LOGIN-L2b-3, D161 item 5). The issuer is an address the console calls, so the console calls a PUBLIC address only:
// the check is made on the address the connection is really made to, after the name was resolved (Dialer.Control), so a name that resolves to a loopback, private, link-local or otherwise
// non-public address is refused, and so is one that changes its answer between two lookups. No proxy of the environment is used and no redirect is followed (see newOIDCLogin).
func publicOnlyTransport(allowPrivate bool) *http.Transport {
	d := &net.Dialer{Timeout: oidcTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil || !config.AllowedDial(net.ParseIP(host), allowPrivate) {
			return errProviderAddress
		}
		return nil
	}}
	return &http.Transport{Proxy: nil, DialContext: d.DialContext, TLSHandshakeTimeout: oidcTimeout, ResponseHeaderTimeout: oidcTimeout, MaxResponseHeaderBytes: 32 << 10, ForceAttemptHTTP2: true}
}
