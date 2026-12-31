// Package oidctest is the stand-in OpenID Connect provider of ADR-031 Amendment A4 section 5 (slice L0): an in-process provider (an httptest server) that is honest by default and that, with
// one knob, makes exactly one defect the gate must refuse. It has a login form, a single sign-on session cookie, an authorization-code flow with PKCE S256, an ES256 or RS256 key set and
// the ID token a real provider gives. It is test code: nothing in a running Bridge imports it, and it holds only the fake user and password below.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// The fake client and user of the stand-in.
const (
	ClientID    = "cirak-check"
	RedirectURI = "http://127.0.0.1:18999/cb"
	User        = "tester"
	Password    = "stand-in-only"
)

// Knobs are the defects. The zero value is an honest provider.
type Knobs struct {
	Alg string // "ES256" (default) or "RS256"

	WrongIss       bool // the token's iss is not the issuer
	WrongAud       bool // the token's aud is not the client
	Expired        bool // the token's exp is in the past
	WrongNonce     bool // the token's nonce is not the one asked
	AlgNone        bool // the token is unsigned, alg "none"
	HMACWithPublic bool // the token is HS256, keyed with the public key (algorithm confusion)
	UnknownKid     bool // the token's kid is in no key set
	NoAuthTime     bool // no auth_time claim, even when max_age is asked
	StaleAuthTime  bool // auth_time is an hour old although the login was just now
	IgnorePrompt   bool // prompt=login is not honoured (the session is reused)
	IgnoreMaxAge   bool // max_age is not honoured (the session is reused)
	NoS256         bool // discovery does not advertise S256 (the provider still checks it)
	IssuerMismatch bool // the discovery document names another issuer than its URL
	Down           bool // every call answers 503
	Slow           bool // every call waits (until the caller gives up)
	SubChanges     bool // a new sub at every login of the same user (pairwise-like)
	NoEndSession   bool // discovery has no end_session_endpoint (reported, never a failure)
	WrongTokenType bool // the token response says token_type "MAC", not Bearer (FIX-2084-2, review #2095 P3-1)
	PromptSelect   bool // discovery says prompt_values_supported: login and select_account (LOGIN-PAGE, task #2740)

	// FIX-2117 (P2-1 of review #2116): an auth_time a day ahead of now, only in the token of one request, so that the first walks look honest.
	FutureAuthTimeAtFirstMaxAge bool // the token of the first max_age request (max_age=3600), where auth_time is first required
	FutureAuthTimeAtPrompt      bool // the token of a prompt=login request
	FutureAuthTimeAtMaxAge      bool // the token of a max_age=1 request (the one that must be fresh)
}

// Provider is one running stand-in.
type Provider struct {
	Server *httptest.Server
	Issuer string
	k      Knobs

	mu       sync.Mutex
	ec       *ecdsa.PrivateKey
	rsaKey   *rsa.PrivateKey
	sessions map[string]time.Time // sid -> time of the login
	codes    map[string]issued
	logins   int
	Now      func() time.Time

	// LOGIN-L1: a client of its own (the gate's), with a secret and its exact redirect URIs; none until a test asks. The authorization requests seen are kept for the test to read.
	redirects []string
	secret    string
	subFixed  string
	extra     map[string]any // SetClaim: claims added to every ID token (LOGIN-PAGE, task #2740)
	asked     []url.Values
	tokens    int
}

type issued struct {
	clientID, redirect, challenge, nonce string
	authTime                             time.Time
	sub                                  string
	prompt, maxAge                       string
}

// New starts a stand-in. Close it with Provider.Server.Close.
func New(k Knobs) *Provider {
	p := &Provider{k: k, sessions: map[string]time.Time{}, codes: map[string]issued{}, Now: time.Now}
	if k.Alg == "RS256" {
		p.rsaKey, _ = rsa.GenerateKey(rand.Reader, 2048)
	} else {
		p.ec, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("/jwks", p.jwks)
	mux.HandleFunc("/authorize", p.authorize)
	mux.HandleFunc("/login", p.login)
	mux.HandleFunc("/token", p.token)
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if k.Down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if k.Slow {
			select {
			case <-time.After(10 * time.Second):
			case <-r.Context().Done():
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	p.Issuer = p.Server.URL
	return p
}

func (p *Provider) kid() string { return "stand-in-key-1" }

// AllowRedirect adds one exact redirect URI the authorization and token endpoints accept (the gate's callback).
func (p *Provider) AllowRedirect(uri string) {
	p.mu.Lock()
	p.redirects = append(p.redirects, uri)
	p.mu.Unlock()
}

// RequireSecret makes the token endpoint ask for this client secret (client_secret_post or HTTP Basic), as a confidential client has.
func (p *Provider) RequireSecret(secret string) { p.mu.Lock(); p.secret = secret; p.mu.Unlock() }

// SetSub fixes the `sub` of every login from now on (the default is user-1).
func (p *Provider) SetSub(sub string) { p.mu.Lock(); p.subFixed = sub; p.mu.Unlock() }

// SetClaim adds a claim (an e-mail address, a user name) to every ID token the stand-in signs from now on.
func (p *Provider) SetClaim(k string, v any) {
	p.mu.Lock()
	if p.extra == nil {
		p.extra = map[string]any{}
	}
	p.extra[k] = v
	p.mu.Unlock()
}

// Authorizations are the query parameters of every authorization request the provider has answered, oldest first.
func (p *Provider) Authorizations() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]url.Values(nil), p.asked...)
}

// TokenCalls is the number of calls the token endpoint has had.
func (p *Provider) TokenCalls() int { p.mu.Lock(); defer p.mu.Unlock(); return p.tokens }

func (p *Provider) redirectOK(uri string) bool {
	if uri == RedirectURI {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range p.redirects {
		if r == uri {
			return true
		}
	}
	return false
}

func (p *Provider) alg() string {
	if p.rsaKey != nil {
		return "RS256"
	}
	return "ES256"
}

func (p *Provider) discovery(w http.ResponseWriter, r *http.Request) {
	iss := p.Issuer
	if p.k.IssuerMismatch {
		iss = "https://other.example"
	}
	methods := []string{"S256"}
	if p.k.NoS256 {
		methods = []string{"plain"}
	}
	doc := map[string]any{"issuer": iss, "authorization_endpoint": p.Issuer + "/authorize", "token_endpoint": p.Issuer + "/token", "jwks_uri": p.Issuer + "/jwks",
		"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{p.alg()},
		"code_challenge_methods_supported": methods}
	if !p.k.NoEndSession {
		doc["end_session_endpoint"] = p.Issuer + "/logout"
	}
	if p.k.PromptSelect {
		doc["prompt_values_supported"] = []string{"none", "login", "consent", "select_account"}
	}
	writeJSON(w, doc)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (p *Provider) jwks(w http.ResponseWriter, r *http.Request) {
	var keys []map[string]string
	if p.rsaKey != nil {
		pub := p.rsaKey.PublicKey
		keys = append(keys, map[string]string{"kty": "RSA", "kid": p.kid(), "use": "sig", "alg": "RS256", "n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes())})
	} else {
		pub := p.ec.PublicKey
		keys = append(keys, map[string]string{"kty": "EC", "crv": "P-256", "kid": p.kid(), "use": "sig", "alg": "ES256", "x": b64(pub.X.FillBytes(make([]byte, 32))), "y": b64(pub.Y.FillBytes(make([]byte, 32)))})
	}
	writeJSON(w, map[string]any{"keys": keys})
}

func (p *Provider) sessionOf(r *http.Request) (time.Time, bool) {
	c, err := r.Cookie("sid")
	if err != nil {
		return time.Time{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.sessions[c.Value]
	return t, ok
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.mu.Lock()
	p.asked = append(p.asked, q)
	p.mu.Unlock()
	if q.Get("client_id") != ClientID || !p.redirectOK(q.Get("redirect_uri")) || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	needLogin := false
	t, has := p.sessionOf(r)
	switch {
	case !has:
		needLogin = true
	case q.Get("prompt") == "login" && !p.k.IgnorePrompt:
		needLogin = true
	case q.Get("max_age") != "" && !p.k.IgnoreMaxAge:
		if n, err := strconv.Atoi(q.Get("max_age")); err == nil && p.Now().Sub(t) > time.Duration(n)*time.Second {
			needLogin = true
		}
	}
	if needLogin {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><body><form id="login" method="post" action="/login"><input type="hidden" name="q" value="%s">`+
			`<input name="username" type="text"><input name="password" type="password"><input type="submit" value="Sign in"></form></body></html>`, html.EscapeString(r.URL.RawQuery))
		return
	}
	p.redirectWithCode(w, r, q, t)
}

func (p *Provider) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("username") != User || r.PostForm.Get("password") != Password {
		http.Error(w, "refused", http.StatusUnauthorized)
		return
	}
	q, err := url.ParseQuery(r.PostForm.Get("q"))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	now := p.Now().Truncate(time.Second)
	sid := b64(randBytes(16))
	p.mu.Lock()
	p.sessions[sid] = now
	p.logins++
	p.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/", HttpOnly: true})
	p.redirectWithCode(w, r, q, now)
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func (p *Provider) redirectWithCode(w http.ResponseWriter, r *http.Request, q url.Values, authTime time.Time) {
	code := b64(randBytes(18))
	sub := "user-1"
	p.mu.Lock()
	if p.subFixed != "" {
		sub = p.subFixed
	}
	if p.k.SubChanges {
		sub = "user-" + strconv.Itoa(p.logins) + "-" + b64(randBytes(4))
	}
	p.codes[code] = issued{clientID: q.Get("client_id"), redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), authTime: authTime, sub: sub, prompt: q.Get("prompt"), maxAge: q.Get("max_age")}
	p.mu.Unlock()
	loc := q.Get("redirect_uri") + "?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(q.Get("state"))
	http.Redirect(w, r, loc, http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.tokens++
	secret := p.secret
	p.mu.Unlock()
	if secret != "" {
		u, pw, basic := r.BasicAuth()
		given := r.PostForm.Get("client_secret")
		if basic {
			given = pw
			_ = u
		}
		if subtle.ConstantTimeCompare([]byte(given), []byte(secret)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(w, map[string]string{"error": "invalid_client"})
			return
		}
	}
	p.mu.Lock()
	is, ok := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code")) // one use
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("redirect_uri") != is.redirect || r.PostForm.Get("client_id") != is.clientID || b64(sum[:]) != is.challenge {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	now := p.Now()
	iss, aud, nonce := p.Issuer, is.clientID, is.nonce
	exp := now.Add(5 * time.Minute)
	if p.k.WrongIss {
		iss = "https://evil.example"
	}
	if p.k.WrongAud {
		aud = "another-client"
	}
	if p.k.WrongNonce {
		nonce = "not-the-nonce"
	}
	if p.k.Expired {
		exp = now.Add(-time.Hour)
	}
	claims := map[string]any{"iss": iss, "aud": aud, "sub": is.sub, "iat": now.Unix(), "exp": exp.Unix(), "nonce": nonce}
	p.mu.Lock()
	for k, v := range p.extra {
		claims[k] = v
	}
	p.mu.Unlock()
	if !p.k.NoAuthTime {
		at := is.authTime
		if p.k.StaleAuthTime {
			at = at.Add(-time.Hour)
		}
		if p.k.FutureAuthTimeAtPrompt && is.prompt == "login" || p.k.FutureAuthTimeAtMaxAge && is.maxAge == "1" || p.k.FutureAuthTimeAtFirstMaxAge && is.maxAge == "3600" {
			at = now.Add(24 * time.Hour)
		}
		claims["auth_time"] = at.Unix()
	}
	tokenType := "Bearer"
	if p.k.WrongTokenType {
		tokenType = "MAC"
	}
	writeJSON(w, map[string]any{"access_token": b64(randBytes(16)), "token_type": tokenType, "expires_in": 300, "id_token": p.sign(claims)})
}

func (p *Provider) sign(claims map[string]any) string {
	hdr := map[string]string{"alg": p.alg(), "typ": "JWT", "kid": p.kid()}
	if p.k.UnknownKid {
		hdr["kid"] = "no-such-key"
	}
	if p.k.AlgNone {
		hdr["alg"] = "none"
	}
	if p.k.HMACWithPublic {
		hdr["alg"] = "HS256"
	}
	hb, _ := json.Marshal(hdr)
	cb, _ := json.Marshal(claims)
	signing := b64(hb) + "." + b64(cb)
	switch {
	case p.k.AlgNone:
		return signing + "."
	case p.k.HMACWithPublic:
		var secret []byte
		if p.rsaKey != nil {
			secret, _ = x509.MarshalPKIXPublicKey(&p.rsaKey.PublicKey)
		} else {
			secret, _ = x509.MarshalPKIXPublicKey(&p.ec.PublicKey)
		}
		m := hmac.New(sha256.New, secret)
		m.Write([]byte(signing))
		return signing + "." + b64(m.Sum(nil))
	}
	sum := sha256.Sum256([]byte(signing))
	if p.rsaKey != nil {
		sig, _ := rsa.SignPKCS1v15(rand.Reader, p.rsaKey, crypto.SHA256, sum[:])
		return signing + "." + b64(sig)
	}
	r, s, _ := ecdsa.Sign(rand.Reader, p.ec, sum[:])
	sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	return signing + "." + b64(sig)
}
