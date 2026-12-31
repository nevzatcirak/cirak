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
	loginTest     = loginPrefix + "test"   // LOGIN-L2: the test of the provider, opened by a ticket a shell asked for
	loginLink     = loginPrefix + "link"   // LOGIN-L2b-2 (D161): link a second subject after a fresh login, opened by a link ticket the socket made
	loginStepUp   = loginPrefix + "stepup" // LOGIN-L3: the fresh login on Approve, for a session of the gate's own login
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
	SU       string `json:"u,omitempty"` // the request id a step-up is for (LOGIN-L3): a fresh login on Approve; sealed, so the browser cannot change it
	SK       string `json:"k,omitempty"` // the hash of the session cookie that asked for the step-up: the callback must come in that browser (LOGIN-L3)
	R        string `json:"r,omitempty"` // LOGIN-PAGE: the path of this console to go to after the sign-in, of the closed shape (cleanReturn); sealed with the rest, so the browser cannot change it
}

type oidcSession struct {
	operator string
	epoch    string // the turn-on of the provider the session was made in: a session of an earlier turn-on is never one again (FIX-2280)
	sub      string // the identity the session was made for: a step-up must be the same (iss, sub) (LOGIN-L3)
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
	steps     map[stepKey]time.Time   // the approvals a step-up gave (LOGIN-L3)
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
	PromptValues          []string `json:"prompt_values_supported"` // LOGIN-PAGE: whether the provider is said to know prompt=select_account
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
	l := &oidcLogin{o: o, client: o.Client, now: o.Now, ttl: o.SessionTTL, aead: aead, slots: make(chan struct{}, maxOutbound), spent: map[string]time.Time{}, sessions: map[[32]byte]oidcSession{}, pend: map[string]*pendingLink{}, steps: map[stepKey]time.Time{}}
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
	return l.beginWith(ctx, loginPayload{Test: test, Link: link, PL: linkOp}, link) // a link is a fresh login (ADR-031 A4 section 2): the gate checks auth_time itself on return
}

// beginStepUp starts the fresh login of an Approve (LOGIN-L3): prompt=login and max_age=0, sealed with the request id and the hash of the session that asked.
func (l *oidcLogin) beginStepUp(ctx context.Context, req string, sess [32]byte) (authURL, cookie string, err error) {
	return l.beginWith(ctx, loginPayload{SU: req, SK: hex.EncodeToString(sess[:])}, true)
}

// beginSignIn starts a sign-in that returns to ret (a path of the closed shape) and, when another is set, asks the provider to let the person choose an account again (LOGIN-PAGE).
func (l *oidcLogin) beginSignIn(ctx context.Context, ret string, another bool) (authURL, cookie string, err error) {
	return l.beginPrompt(ctx, loginPayload{R: cleanReturn(ret)}, false, another)
}

func (l *oidcLogin) beginWith(ctx context.Context, p loginPayload, fresh bool) (authURL, cookie string, err error) {
	return l.beginPrompt(ctx, p, fresh, false)
}

// promptFor is the prompt value that makes a provider ask for the account again: select_account where the provider says it knows it, login where it does not say.
func promptFor(d *discoveryDoc) string {
	for _, v := range d.PromptValues {
		if v == "select_account" {
			return v
		}
	}
	return "login"
}

func (l *oidcLogin) beginPrompt(ctx context.Context, p loginPayload, fresh, another bool) (authURL, cookie string, err error) {
	d, err := l.discovery(ctx)
	if err != nil {
		return "", "", err
	}
	p.State, p.Nonce, p.Verifier, p.ID, p.Made = randomText(32), randomText(32), randomText(48), randomText(16), l.now().UnixNano()
	sum := sha256.Sum256([]byte(p.Verifier))
	cookie, err = l.seal(p)
	if err != nil {
		return "", "", err
	}
	q := url.Values{"response_type": {"code"}, "client_id": {l.o.ClientID}, "redirect_uri": {l.redirectURI()}, "scope": {"openid"}, "state": {p.State}, "nonce": {p.Nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if fresh { // the provider is asked to authenticate again, and the gate checks auth_time itself on return
		q.Set("prompt", "login")
		q.Set("max_age", "0")
	} else if another { // LOGIN-PAGE: "Use another account"; no max_age, the gate's own checks stand
		q.Set("prompt", promptFor(d))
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

	reasonStepStale    = "stepup_stale"    // a step-up whose auth_time is missing, old or in the future (LOGIN-L3)
	reasonStepIdentity = "stepup_identity" // a step-up whose (iss, sub) is not the session's, or no longer an identity of the list
	reasonStepSession  = "stepup_session"  // the step-up came back in a browser that is not the session that asked, or the session ended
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
func (l *oidcLogin) finish(ctx context.Context, p loginPayload, code string) (sid, operator, reason, who string) {
	now := l.now()
	d, err := l.discovery(ctx)
	if err != nil {
		return "", "", reasonOf(err, reasonDown), ""
	}
	idToken, reason := l.exchange(ctx, d, code, p.Verifier)
	if reason != "" {
		return "", "", reason, ""
	}
	sub, cl, reason := l.checkTokenClaims(ctx, d, idToken, p.Nonce, now)
	if reason != "" {
		return "", "", reason, ""
	}
	if p.SU != "" { // a step-up: the login had to be fresh, by the gate's own check; the callback binds it to the session and the identity (LOGIN-L3)
		if !freshLogin(cl, now) || !loginAfter(cl, time.Unix(0, p.Made)) { // fresh, and made after the step-up began: a provider that ignores prompt=login gives a login of 50 seconds ago
			return "", "", reasonStepStale, ""
		}
		return "", sub, "", ""
	}
	if p.Link { // a link: the login had to be fresh, and the subject must be nobody's yet; it is added, no session is made (LOGIN-L2b-2)
		if !freshLogin(cl, now) {
			return "", "", reasonStale, ""
		}
		return "", sub, "", "" // the subject goes back in the operator's place: the callback holds it as a pending link, it adds nothing
	}
	if p.Test { // a test: the subject must be one of the identities, and what is recorded is the passed test; no session is made
		if l.o.State == nil || l.o.State.Tested(sub) != nil {
			return "", "", reasonIdentity, ""
		}
		return "", "", "", ""
	}
	if !l.signIn() { // the provider was turned off or reset since this login began
		return "", "", reasonOff, ""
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
		return "", "", reasonIdentity, accountLabel(cl) // LOGIN-PAGE: shown on the page that says this account cannot come in, never used to decide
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
	l.sessions[key] = oidcSession{operator: op, sub: sub, epoch: l.epoch(), expires: now.Add(l.ttl)}
	l.mu.Unlock()
	return sid, op, "", ""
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
// loginAfter says the login of the token happened at or after since (less the skew): the authentication the step-up asked for, not one that was already there.
func loginAfter(cl map[string]any, since time.Time) bool {
	at, ok := claimTime(cl["auth_time"])
	return ok && !at.Before(since.Add(-clockSkew))
}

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
	_, s, ok := l.sessionEntry(r)
	return s.operator, ok
}

// sessionEntry is the session of a request: its key (the hash of the cookie), the session and whether it is good.
func (l *oidcLogin) sessionEntry(r *http.Request) ([32]byte, oidcSession, bool) {
	var val string
	n := 0
	for _, c := range r.Cookies() {
		if c.Name == sessionCookie {
			val, n = c.Value, n+1
		}
	}
	if n != 1 || len(val) < 32 || len(val) > 128 {
		return [32]byte{}, oidcSession{}, false
	}
	if !l.signIn() { // a provider that is off (or reset) ends every session at once, whatever the gate still holds in memory
		return [32]byte{}, oidcSession{}, false
	}
	key := sha256.Sum256([]byte(val))
	epoch := l.epoch()
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sessions[key]
	if !ok || !l.now().Before(s.expires) || s.epoch != epoch { // a session of an earlier turn-on of the provider is gone for good, with what it held (FIX-2280)
		l.dropSessionLocked(key)
		return [32]byte{}, oidcSession{}, false
	}
	return key, s, true
}

const (
	maxStepUps  = maxSessions * maxStepUpsPerSession // the approvals the gate holds at once: a second bound behind the per-session one (LOGIN-L3, FIX-2280)
	stepUpTTL   = 10 * time.Minute                   // an approval a step-up gave is good this long, once
	stepReqMax  = 64
	stepReqMin  = 8
	stepReqSafe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
)

// stepRequestOK is the shape of a request id in the step-up route's query: 8 to 64 of letters, digits, `_` and `-`. The route does not know whether such a request exists (the Bridge does); it only
// carries the id, sealed, into the approval it may give.
func stepRequestOK(s string) bool {
	if len(s) < stepReqMin || len(s) > stepReqMax {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune(stepReqSafe, c) {
			return false
		}
	}
	return true
}

// holdStepUp holds one approval for request req of the session r carries: it replaces an earlier one of the same pair, and the oldest goes when the gate holds the most it may.
func (l *oidcLogin) holdStepUp(r *http.Request, req string) bool {
	key, _, ok := l.sessionEntry(r)
	if !ok {
		return false
	}
	l.holdStepUpKey(key, req)
	return true
}

func (l *oidcLogin) holdStepUpKey(key [32]byte, req string) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, at := range l.steps {
		if now.Sub(at) > stepUpTTL {
			delete(l.steps, k)
		}
	}
	k := stepKey{key, req}
	if _, has := l.steps[k]; !has { // one session holds few, so it cannot push another's out (the oldest of ITS OWN goes)
		n := 0
		var oldest stepKey
		var at time.Time
		for kk, t := range l.steps {
			if kk.sess == key {
				n++
				if at.IsZero() || t.Before(at) {
					oldest, at = kk, t
				}
			}
		}
		if n >= maxStepUpsPerSession {
			delete(l.steps, oldest)
		}
	}
	if _, has := l.steps[k]; !has && len(l.steps) >= maxStepUps {
		var oldest stepKey
		var at time.Time
		for kk, t := range l.steps {
			if at.IsZero() || t.Before(at) {
				oldest, at = kk, t
			}
		}
		delete(l.steps, oldest)
	}
	l.steps[k] = now
}

// passStepUp is what the callback of a step-up checks after the ID token was (the fresh login included): the browser holds the very session that asked, and the subject is that session's and still
// one of the identities. Then the approval is held. It returns the closed reason of a refusal.
func (l *oidcLogin) passStepUp(r *http.Request, p loginPayload, sub string) string {
	key, s, ok := l.sessionEntry(r)
	if !ok || subtle.ConstantTimeCompare([]byte(p.SK), []byte(hex.EncodeToString(key[:]))) != 1 {
		return reasonStepSession
	}
	if subtle.ConstantTimeCompare([]byte(s.sub), []byte(sub)) != 1 || s.sub == "" { // the empty-sub guard is a second line: a token's sub is never empty (checkTokenClaims), so the comparison alone refuses a session made without one
		return reasonStepIdentity
	}
	listed := false
	for _, id := range l.identities() {
		if subtle.ConstantTimeCompare([]byte(id.Sub), []byte(sub)) == 1 {
			listed = true
		}
	}
	if !listed {
		return reasonStepIdentity
	}
	l.holdStepUpKey(key, p.SU)
	return ""
}

// stepUpOK spends the approval of this session for this request: once, within ten minutes.
func (l *oidcLogin) stepUpOK(r *http.Request, req string) bool {
	key, _, ok := l.sessionEntry(r)
	if !ok {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	k := stepKey{key, req}
	at, has := l.steps[k]
	delete(l.steps, k) // spent whatever the answer: an old one is gone too
	return has && l.now().Sub(at) <= stepUpTTL
}

// StepUpOK is the Approve's question (LOGIN-L3): did the session of this request pass a step-up, the fresh login of ADR-031 A4 section 2, for this request id? It says yes once. The Approve of ADR-039
// A1 section 2.3 (not built here) asks it before it makes a grant; a person on the GitHub path has no session of the gate's login, so the answer is no and the pairing code stays their second
// factor (D137, D141).
func (g *Gate) StepUpOK(r *http.Request, req string) bool {
	return g.oidc != nil && g.oidc.stepUpOK(r, req)
}

func (l *oidcLogin) end(r *http.Request) {
	for _, c := range r.Cookies() {
		if c.Name == sessionCookie {
			key := sha256.Sum256([]byte(c.Value))
			l.mu.Lock()
			l.dropSessionLocked(key) // what the session held ends with it (LOGIN-L3)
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
	if r.URL.Path != loginStart && r.URL.Path != loginCallback && r.URL.Path != loginLogout && r.URL.Path != loginTest && r.URL.Path != loginLink && r.URL.Path != loginStepUp {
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
		http.SetCookie(w, &http.Cookie{Name: outCookie, Value: "1", Path: "/", MaxAge: outTTL, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}) // LOGIN-PAGE: the next /login shows its page once
		g.journal(Access{Route: loginLogout, Outcome: "logout", Via: "oidc"})
		// D165: the console's session ends, the provider's stays open, and the page says so in one plain sentence. The provider's end-session endpoint is never called (a test pins that).
		setSecurityHeaders(w.Header())
		http.Error(w, logoutSentence, http.StatusOK)
	case loginStepUp:
		g.serveStepUp(w, r, peer, t)
	case loginStart, loginTest, loginLink:
		test, link := r.URL.Path == loginTest, r.URL.Path == loginLink
		linkOp := ""
		ret, another := "/", false // LOGIN-PAGE: where a plain sign-in goes back to, and whether the person asked to choose another account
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
			rr, fl, okq := returnOnly(r.URL.RawQuery, "another") // LOGIN-PAGE: the query is the return address and the one flag another, nothing else
			if !okq {
				g.refuse(w, peer, http.StatusNotFound, "path", false, t)
				return
			}
			ret, another = rr, fl["another"] == "1"
			if !l.signIn() { // the provider is not on: the start does not exist for anybody
				g.journal(Access{Route: loginStart, Outcome: "refused", Reason: reasonOff, Via: "oidc"})
				g.refuse(w, peer, http.StatusNotFound, "path", false, t)
				return
			}
		}
		var authURL, sealed string
		var err error
		if test || link {
			authURL, sealed, err = l.begin(r.Context(), test, link, linkOp)
		} else {
			authURL, sealed, err = l.beginSignIn(r.Context(), ret, another)
			clearCookie(w, outCookie) // the person asked to sign in: the page after a sign-out has done its work
		}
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
		http.Error(w, callbackWords(reason), status)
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
	sid, op, reason, who := l.finish(r.Context(), p, code)
	if reason == reasonBusy {
		l.release(p.ID) // nothing was exchanged: the person may reload the callback, the cookie stays
		g.journal(Access{Route: loginCallback, Outcome: "failed", Reason: reasonBusy, Via: "oidc"})
		setSecurityHeaders(w.Header())
		tryAgain(w)
		return
	}
	if reason == reasonIdentity && !p.Test && !p.Link && p.SU == "" { // LOGIN-PAGE: a plain sign-in of an account that is not in the list: the page that says so (403), not a bare sentence
		g.cannotComeIn(w, r, who)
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
	if p.SU != "" { // a fresh login passed: it is held as the approval of this session for this request, once (LOGIN-L3)
		if reason := l.passStepUp(r, p, op); reason != "" {
			fail(http.StatusForbidden, reason)
			return
		}
		g.journal(Access{Route: loginCallback, Outcome: "stepup", Via: "oidc"})
		setSecurityHeaders(w.Header())
		http.Error(w, "The fresh login passed. Go back to the Approve page and approve within ten minutes.\n", http.StatusOK)
		return
	}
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
	http.Redirect(w, r, cleanReturn(p.R), http.StatusFound) // LOGIN-PAGE: a path of this console of the closed shape, from the sealed state, "/" otherwise
}

type stepKey struct {
	sess [32]byte
	req  string
}

// serveStepUp is the route of the fresh login on Approve (LOGIN-L3): a GET of a browser that holds a session of the gate's own login, with exactly one `request`. A link from another site is
// refused (SameSite=Lax sends the session on it). It reads no proxy identity: the GitHub path has no fresh login to prove and keeps the pairing code. Nothing here counts into the failure budget.
func (g *Gate) serveStepUp(w http.ResponseWriter, r *http.Request, peer string, t target) {
	l := g.oidc
	if v := headerValues(r.Header, "Sec-Fetch-Site"); len(v) > 1 || len(v) == 1 && v[0] != "same-origin" { // `none` (the address bar, a native app) is not the Approve page: the id must come from the page, not from a link
		g.refuse(w, peer, http.StatusForbidden, "origin", false, t)
		return
	}
	q := r.URL.Query()
	if len(q) != 1 || len(q["request"]) != 1 || !stepRequestOK(q["request"][0]) {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return
	}
	key, _, ok := l.sessionEntry(r)
	if !ok {
		g.journal(Access{Route: loginStepUp, Outcome: "refused", Reason: reasonStepSession, Via: "oidc"})
		g.refuse(w, peer, http.StatusForbidden, "identity", false, t)
		return
	}
	authURL, sealed, err := l.beginStepUp(r.Context(), q["request"][0], key)
	if err != nil {
		reason := reasonOf(err, reasonDown)
		g.journal(Access{Route: loginStepUp, Outcome: "failed", Reason: reason, Via: "oidc"})
		setSecurityHeaders(w.Header())
		if reason == reasonBusy {
			tryAgain(w)
			return
		}
		http.Error(w, "login unavailable\n", http.StatusServiceUnavailable)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: sealed, Path: "/", MaxAge: int(pendingTTL / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	g.journal(Access{Route: loginStepUp, Outcome: "started", Via: "oidc"})
	http.Redirect(w, r, authURL, http.StatusFound)
}

// maxStepUpsPerSession is how many approvals one session holds at once (FIX-2280, P3-3 of #2273): one person cannot push another's out.
const maxStepUpsPerSession = 4

// epochGate is the state a provider with a state file gives: the id of the turn-on it is in.
type epochGate interface{ Epoch() string }

// epoch is the turn-on the provider is in now ("" for a provider with no state file, which is always on, and for a state with none).
func (l *oidcLogin) epoch() string {
	if e, ok := l.o.State.(epochGate); ok {
		return e.Epoch()
	}
	return ""
}

// dropSessionLocked ends a session and what it held. Caller holds mu.
func (l *oidcLogin) dropSessionLocked(key [32]byte) {
	delete(l.sessions, key)
	for k := range l.steps {
		if k.sess == key {
			delete(l.steps, k)
		}
	}
}

// putSessionForTest and sessionGood are the tests' hands on the session table.
func (l *oidcLogin) putSessionForTest(cookie string, s oidcSession) {
	l.mu.Lock()
	l.sessions[sha256.Sum256([]byte(cookie))] = s
	l.mu.Unlock()
}

func (l *oidcLogin) sessionGood(c *http.Cookie) bool {
	r, _ := http.NewRequest("GET", "/", nil)
	r.AddCookie(c)
	_, ok := l.session(r)
	return ok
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

// callbackSentences are the plain sentences of the page that answers the return from the provider, one for each closed reason of a refused login (LOGIN-KEYCLOAK, task #2302). They are fixed text: nothing of
// the token, of the person or of the provider's own answer is in them, so the page tells a stranger no more than the journal's closed word does.
var callbackSentences = map[string]string{
	reasonState:        "This sign-in cannot be completed: it took longer than ten minutes, was started in another browser, or was already used. Start it again from the Sign-in page, in the same browser.",
	reasonProvider:     "The provider refused the sign-in. Look at the provider's own page, and check that the redirect address registered there is exactly the one the Sign-in page shows.",
	reasonDown:         "The console could not reach the provider or read its settings. Check that the provider is up and that the issuer is right.",
	reasonAddress:      "The console does not call the provider's address (it is private, loopback or link-local, or written as a number). The Sign-in page says what to do.",
	reasonToken:        "The provider did not give the console a token for this sign-in. The client secret may be wrong, or the client may not be a confidential one.",
	reasonID:           "The provider's answer did not pass the console's checks (its issuer, audience, signature or time). Check the issuer you entered and that the clocks agree.",
	reasonIdentity:     "This sign-in is not one of the identities that may sign in here.",
	reasonStale:        "The sign-in was not fresh enough to be linked. Link again and sign in at the provider when it asks.",
	reasonLink:         "The sign-in could not be linked: it is already linked, the list is full, or the way in would close.",
	reasonOff:          "The sign-in with the provider is off.",
	reasonStepStale:    "The fresh login was not fresh enough. Start the approval again.",
	reasonStepIdentity: "The fresh login was made by another identity than the one signed in. Start the approval again.",
	reasonStepSession:  "The fresh login came back in another browser than the one that asked. Start the approval again there.",
}

// callbackWords is the body of a refused return from the provider: the sentence of the reason and the closed word, nothing else.
func callbackWords(reason string) string {
	s, ok := callbackSentences[reason]
	if !ok {
		s = "The sign-in did not complete."
	}
	return s + "\nReason: " + reason + "\n"
}

// logoutSentence is the page after signing out of the provider login (D165, task #2329): the console's session has ended, the provider's session stays open, and signing in again may ask for no
// password. It is fixed text; the console does not call the provider's end-session endpoint.
const logoutSentence = "You are signed out of the console, but your session at the provider stays open, so signing in again may ask for no password: sign out at the provider too if this is not your own computer."

// cannotComeIn answers a plain sign-in whose account is not in the list (LOGIN-PAGE): no session, the state cookie cleared, the journal line and the counter of the sign-in as before, and the
// page that names the account at the provider and offers another. Nothing says who may sign in.
func (g *Gate) cannotComeIn(w http.ResponseWriter, r *http.Request, who string) {
	clearCookie(w, stateCookie)
	if g.observe != nil {
		g.observe("login_" + reasonIdentity)
	}
	g.journal(Access{Route: loginCallback, Outcome: "refused", Reason: reasonIdentity, Via: "oidc"})
	g.renderNo(w, r, who)
}
