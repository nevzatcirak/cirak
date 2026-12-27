package console

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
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
	stateCookie   = "__Host-cirak_oidc"
	sessionCookie = "__Host-cirak_session"

	oidcTimeout     = 5 * time.Second  // every call to the provider
	pendingTTL      = 10 * time.Minute // a login must come back within this
	maxPending      = 64
	maxPerPeer      = 4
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
	// AllowHTTP lets a test use an http issuer; the configuration refuses one.
	AllowHTTP bool
	// SessionTTL is how long a session lives; zero means eight hours.
	SessionTTL time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

type pendingLogin struct {
	verifier, nonce string
	made            time.Time
	peer            string // who started it: the bound is per peer, so one address cannot fill the table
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

	mu        sync.Mutex
	pending   map[string]pendingLogin // state -> the login in flight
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
	l := &oidcLogin{o: o, client: o.Client, now: o.Now, ttl: o.SessionTTL, pending: map[string]pendingLogin{}, sessions: map[[32]byte]oidcSession{}}
	if l.now == nil {
		l.now = time.Now
	}
	if l.ttl <= 0 {
		l.ttl = defaultSession
	}
	if l.client == nil {
		l.client = &http.Client{Timeout: oidcTimeout}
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

// getBounded does one GET or POST to the provider and reads at most maxProviderBody bytes; the status must be 200.
func (l *oidcLogin) do(ctx context.Context, req *http.Request) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, oidcTimeout)
	defer cancel()
	resp, err := l.client.Do(req.WithContext(ctx))
	if err != nil {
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

// begin makes one login in flight and returns the authorization URL and the state to bind to the browser.
//
// /login/oidc/start needs no proof, so the logins in flight are bounded without ever refusing the person's own start (review #2086, P2-1): at most maxPerPeer for one peer (the oldest of
// that peer goes first) and maxPending in all (the oldest of all goes first). A flood from one address only replaces its own logins; many addresses can still push others out, which costs
// a person one more click, never a refusal that lasts.
func (l *oidcLogin) begin(ctx context.Context, peer string) (authURL, state string, err error) {
	d, err := l.discovery(ctx)
	if err != nil {
		return "", "", err
	}
	state, nonce, verifier := randomText(32), randomText(32), randomText(48)
	sum := sha256.Sum256([]byte(verifier))
	now := l.now()
	l.mu.Lock()
	for s, p := range l.pending {
		if now.Sub(p.made) > pendingTTL {
			delete(l.pending, s)
		}
	}
	l.dropOldest(func(p pendingLogin) bool { return p.peer == peer }, maxPerPeer)
	l.dropOldest(func(pendingLogin) bool { return true }, maxPending)
	l.pending[state] = pendingLogin{verifier: verifier, nonce: nonce, made: now, peer: peer}
	l.mu.Unlock()
	q := url.Values{"response_type": {"code"}, "client_id": {l.o.ClientID}, "redirect_uri": {l.redirectURI()}, "scope": {"openid"}, "state": {state}, "nonce": {nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	u, _ := url.Parse(d.AuthorizationEndpoint)
	if u.RawQuery != "" {
		u.RawQuery += "&" + q.Encode()
	} else {
		u.RawQuery = q.Encode()
	}
	return u.String(), state, nil
}

// dropOldest makes room for one more login among those that match: while limit or more are held, the oldest goes. The caller holds l.mu.
func (l *oidcLogin) dropOldest(match func(pendingLogin) bool, limit int) {
	for {
		n, oldest := 0, ""
		for s, p := range l.pending {
			if !match(p) {
				continue
			}
			n++
			if oldest == "" || p.made.Before(l.pending[oldest].made) {
				oldest = s
			}
		}
		if n < limit {
			return
		}
		delete(l.pending, oldest)
	}
}

// the closed reasons a login is refused or fails with (the journal and the page say these and nothing the provider sent)
const (
	reasonState    = "state"
	reasonProvider = "provider_error"
	reasonDown     = "provider_down"
	reasonToken    = "token_exchange"
	reasonID       = "id_token"
	reasonIdentity = "identity"
)

// finish completes a login: the state is used once, the code is exchanged, the ID token is checked and the identity is looked up. It returns the session id and the operator label, or the reason.
func (l *oidcLogin) finish(ctx context.Context, state, code string) (sid, operator, reason string) {
	now := l.now()
	l.mu.Lock()
	p, ok := l.pending[state]
	delete(l.pending, state) // a state is used once, whatever follows
	l.mu.Unlock()
	if !ok || now.Sub(p.made) > pendingTTL {
		return "", "", reasonState
	}
	d, err := l.discovery(ctx)
	if err != nil {
		return "", "", reasonDown
	}
	idToken, reason := l.exchange(ctx, d, code, p.verifier)
	if reason != "" {
		return "", "", reason
	}
	sub, reason := l.checkToken(ctx, d, idToken, p.nonce, now)
	if reason != "" {
		return "", "", reason
	}
	op := ""
	for _, id := range l.o.Identities {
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
		return "", reasonToken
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
	keys, err := l.keySet(ctx, d, oidccheck.KeyIDOf(token))
	if err != nil {
		return "", reasonDown
	}
	cl, err := oidccheck.VerifyIDToken(token, keys)
	if err != nil {
		return "", reasonID
	}
	if !l.claimsOK(cl, nonce, now) {
		return "", reasonID
	}
	sub, _ := cl["sub"].(string)
	return sub, ""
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
	for _, k := range []string{"iat", "nbf"} {
		if v, has := cl[k]; has {
			if t, ok := claimTime(v); !ok || t.After(now.Add(clockSkew)) {
				return false
			}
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

// serveLogin is the three routes of the flow. They are GET only, on the login host only, behind the gate's host and Origin checks and its failure budget; a failure of the flow counts as one.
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
	if r.URL.Path != loginStart && r.URL.Path != loginCallback && r.URL.Path != loginLogout {
		g.refuse(w, peer, http.StatusNotFound, "path", false, t)
		return
	}
	host, ok := g.checkHost(r)
	if !ok || host != l.o.LoginHost {
		g.refuse(w, peer, http.StatusForbidden, "host", true, t)
		return
	}
	if !originOK(r, host) {
		g.refuse(w, peer, http.StatusForbidden, "origin", true, t)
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
			g.refuse(w, peer, http.StatusForbidden, "origin", false, t) // not counted: the victim's own address must not be locked out by a link on another site
			return
		}
		l.end(r)
		clearCookie(w, sessionCookie)
		g.journal(Access{Route: loginLogout, Outcome: "logout", Via: "oidc"})
		http.Redirect(w, r, "/", http.StatusFound)
	case loginStart:
		if r.URL.RawQuery != "" {
			g.refuse(w, peer, http.StatusNotFound, "path", false, t)
			return
		}
		authURL, state, err := l.begin(r.Context(), peer)
		if err != nil {
			g.journal(Access{Route: loginStart, Outcome: "failed", Reason: reasonDown, Via: "oidc"})
			setSecurityHeaders(w.Header())
			http.Error(w, "login unavailable\n", http.StatusServiceUnavailable)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/", MaxAge: int(pendingTTL / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		g.journal(Access{Route: loginStart, Outcome: "started", Via: "oidc"})
		http.Redirect(w, r, authURL, http.StatusFound)
	case loginCallback:
		g.serveCallback(w, r, peer)
	}
}

func (g *Gate) serveCallback(w http.ResponseWriter, r *http.Request, peer string) {
	l := g.oidc
	fail := func(status int, reason string) {
		clearCookie(w, stateCookie)
		g.budget.fail(peer)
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
	if !ok || n != 1 || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		fail(http.StatusForbidden, reasonState) // not the browser that started it, or no state: the pending login (if any) is left to expire
		return
	}
	if _, has := q["error"]; has {
		l.mu.Lock()
		delete(l.pending, state)
		l.mu.Unlock()
		fail(http.StatusForbidden, reasonProvider)
		return
	}
	if iss, has := q["iss"]; has && (len(iss) != 1 || iss[0] != l.o.Issuer) { // RFC 9207: a response from another issuer is a mix-up
		l.mu.Lock()
		delete(l.pending, state)
		l.mu.Unlock()
		fail(http.StatusForbidden, reasonProvider)
		return
	}
	code, ok := one("code")
	if !ok || code == "" {
		fail(http.StatusForbidden, reasonProvider)
		return
	}
	sid, op, reason := l.finish(r.Context(), state, code)
	if reason != "" {
		st := http.StatusForbidden
		if reason == reasonDown {
			st = http.StatusBadGateway
		}
		fail(st, reason)
		return
	}
	clearCookie(w, stateCookie)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sid, Path: "/", MaxAge: int(l.ttl / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	g.journal(Access{Operator: op, Route: loginCallback, Outcome: "login", Via: "oidc"})
	http.Redirect(w, r, "/", http.StatusFound)
}
