// Package oidccheck is the checklist of ADR-031 Amendment A4 (LOGIN-OIDC, D141, D144) section 5, as code: it judges an OpenID Connect provider by walking a real authorization-code flow
// against it, and reports, row by row, whether the gate could rely on it for a sign-in and for a fresh login (the step-up on Approve). It is slice L0: there is no login code in the gate
// here, and nothing in this package is reachable from a running Bridge. The same checker judges the stand-in provider of package oidctest (every fault of it must fail exactly one row)
// and, in CI only, a temporary official Keycloak container.
package oidccheck

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Status of one row.
type Status string

const (
	Pass Status = "pass"
	Fail Status = "fail"
	// Skip: the row was not judged because a row it rests on failed (the detail names it).
	Skip Status = "skip"
	// Info: a fact that is reported and never fails a provider (logout).
	Info Status = "info"
)

// The row identifiers, in the order of the report.
const (
	RowDiscovery  = "discovery"
	RowPKCE       = "pkce_s256"
	RowSignature  = "id_token_signature"
	RowClaims     = "id_token_claims"
	RowAuthTime   = "auth_time"
	RowPromptLogn = "prompt_login"
	RowMaxAge     = "max_age"
	RowSub        = "sub_stable"
	RowEndSession = "end_session"
)

// Row is one judged item. Detail is a short closed sentence: it never holds a token, a code, a secret or the text of the provider.
type Row struct {
	ID     string
	Status Status
	Detail string
}

// Report is the result of one Check.
type Report struct{ Rows []Row }

// Get returns the row with an identifier.
func (r Report) Get(id string) Row {
	for _, x := range r.Rows {
		if x.ID == id {
			return x
		}
	}
	return Row{ID: id, Status: Skip, Detail: "no such row"}
}

// Failed lists the identifiers of the rows that failed.
func (r Report) Failed() []string {
	var out []string
	for _, x := range r.Rows {
		if x.Status == Fail {
			out = append(out, x.ID)
		}
	}
	return out
}

func (r Report) allPass(ids ...string) bool {
	for _, id := range ids {
		if r.Get(id).Status != Pass {
			return false
		}
	}
	return true
}

// SignIn says the provider may be used to sign a person in (section 5: rows 1, 2 and 3 and the claims and a stable `sub`).
func (r Report) SignIn() bool {
	return r.allPass(RowDiscovery, RowPKCE, RowSignature, RowClaims, RowSub)
}

// StepUp says the provider may also prove a fresh login (section 2): it honours `prompt=login` and `max_age` and puts `auth_time` in the token. A provider that fails any of these is refused for
// step-up and may still be accepted for sign-in.
func (r Report) StepUp() bool {
	return r.SignIn() && r.allPass(RowAuthTime, RowPromptLogn, RowMaxAge)
}

// String is the report as lines, for a log.
func (r Report) String() string {
	var b strings.Builder
	for _, x := range r.Rows {
		fmt.Fprintf(&b, "%-20s %-5s %s\n", x.ID, x.Status, x.Detail)
	}
	return b.String()
}

// Result of one walk of the user agent.
type Result struct {
	// Redirect is the redirect URI the provider sent the browser to, with its query.
	Redirect *url.URL
	// LoggedIn says a login form was shown and answered during the walk.
	LoggedIn bool
}

// Driver is the user agent: it walks an authorization URL to the redirect URI, logging in where the provider asks. Its cookies are the provider's session, kept from walk to walk.
type Driver interface {
	Authorize(ctx context.Context, authURL string) (Result, error)
}

// Config is what is checked and how.
type Config struct {
	// Issuer is the exact issuer the gate would be configured with (no trailing slash).
	Issuer       string
	ClientID     string
	ClientSecret string // empty for a public client
	RedirectURI  string
	// Client reaches discovery, the key set and the token endpoint; its Timeout bounds each call (a provider that is down or slow fails the first row).
	Client *http.Client
	Driver Driver
	// MaxAgeWait is how long the checker lets the session age before it asks for `max_age=1` (default 3 s).
	MaxAgeWait time.Duration
	// Now is the clock (default time.Now); Sleep waits (default time.Sleep).
	Now   func() time.Time
	Sleep func(time.Duration)
}

// skew is the tolerance for clock and one-second rounding.
const skew = time.Second

type discovery struct {
	Issuer       string   `json:"issuer"`
	AuthEndpoint string   `json:"authorization_endpoint"`
	TokenEnd     string   `json:"token_endpoint"`
	JWKSURI      string   `json:"jwks_uri"`
	PKCE         []string `json:"code_challenge_methods_supported"`
	EndSession   string   `json:"end_session_endpoint"`
}

type checker struct {
	cfg  Config
	rows map[string]*Row
	ord  []string
}

func (c *checker) set(id string, s Status, detail string) {
	r, ok := c.rows[id]
	if !ok {
		r = &Row{ID: id}
		c.rows[id] = r
		c.ord = append(c.ord, id)
	}
	if r.Status == Fail { // the first failure of a row stays
		return
	}
	r.Status, r.Detail = s, detail
}

func (c *checker) status(id string) Status {
	if r, ok := c.rows[id]; ok {
		return r.Status
	}
	return ""
}

func (c *checker) report() Report {
	var rep Report
	for _, id := range []string{RowDiscovery, RowPKCE, RowSignature, RowClaims, RowAuthTime, RowPromptLogn, RowMaxAge, RowSub, RowEndSession} {
		if r, ok := c.rows[id]; ok {
			rep.Rows = append(rep.Rows, *r)
		} else {
			rep.Rows = append(rep.Rows, Row{ID: id, Status: Skip, Detail: "not reached"})
		}
	}
	return rep
}

func (c *checker) skipFrom(why string, ids ...string) {
	for _, id := range ids {
		if c.status(id) == "" {
			c.set(id, Skip, why)
		}
	}
}

// future says an auth_time lies ahead of now by more than the skew. It is the one two-sided bound of every row that reads auth_time (FIX-2117, P2-1 of review #2116): a login that "has not
// happened yet" is never a fresh one, and a negative age must not pass as "younger than max_age".
func (c *checker) future(at int64) bool { return time.Unix(at, 0).After(c.now().Add(skew)) }

func (c *checker) now() time.Time {
	if c.cfg.Now != nil {
		return c.cfg.Now()
	}
	return time.Now()
}

func randText(n int) string {
	b := make([]byte, n)
	_, _ = io.ReadFull(rand.Reader, b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func getJSON(ctx context.Context, hc *http.Client, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return errors.New("the provider did not answer in time or at all")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("the provider answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || json.Unmarshal(b, into) != nil {
		return errors.New("the answer is not the JSON document expected")
	}
	return nil
}

// walk is one authorization request: a fresh state, nonce and PKCE pair, the user agent's walk, and the code exchange. It returns the ID token's claims, verified, or an error that names the
// row it belongs to ("" for the flow itself).
type walkResult struct {
	claims   map[string]any
	loggedIn bool
	sigErr   error
	claimErr string
}

func (c *checker) walk(ctx context.Context, d discovery, extra url.Values) (walkResult, error) {
	var w walkResult
	state, nonce, verifier := randText(16), randText(16), randText(32)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {c.cfg.ClientID}, "redirect_uri": {c.cfg.RedirectURI}, "scope": {"openid"}, "state": {state}, "nonce": {nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	for k, v := range extra {
		q[k] = v
	}
	sep := "?"
	if strings.Contains(d.AuthEndpoint, "?") {
		sep = "&"
	}
	res, err := c.cfg.Driver.Authorize(ctx, d.AuthEndpoint+sep+q.Encode())
	if err != nil {
		return w, errors.New("the walk to the redirect failed")
	}
	w.loggedIn = res.LoggedIn
	rq := res.Redirect.Query()
	if rq.Get("error") != "" || rq.Get("state") != state || rq.Get("code") == "" {
		return w, errors.New("the redirect carries no code for this state")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {rq.Get("code")}, "redirect_uri": {c.cfg.RedirectURI}, "client_id": {c.cfg.ClientID}, "code_verifier": {verifier}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEnd, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(c.cfg.ClientSecret))
	}
	resp, err := c.cfg.Client.Do(req)
	if err != nil {
		return w, errors.New("the token endpoint did not answer")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(body, &tok) != nil || tok.IDToken == "" {
		return w, errors.New("the token endpoint gave no ID token")
	}
	var set jwks
	if err := getJSON(ctx, c.cfg.Client, d.JWKSURI, &set); err != nil {
		return w, errors.New("the key set could not be read")
	}
	claims, serr := verifyJWS(tok.IDToken, set)
	if serr != nil {
		w.sigErr = serr
		return w, nil
	}
	w.claims = claims
	w.claimErr = c.claimsProblem(claims, nonce)
	return w, nil
}

// claimsProblem is "" or the closed word of the first claim that is wrong: the issuer, the audience, the expiry, the issue time, the nonce or the subject.
func (c *checker) claimsProblem(cl map[string]any, nonce string) string {
	now := c.now()
	if iss, _ := cl["iss"].(string); iss != c.cfg.Issuer {
		return "iss is not the issuer"
	}
	okAud := false
	switch a := cl["aud"].(type) {
	case string:
		okAud = a == c.cfg.ClientID
	case []any:
		for _, x := range a {
			okAud = okAud || x == c.cfg.ClientID
		}
	}
	if !okAud {
		return "aud does not name the client"
	}
	exp, ok := num(cl["exp"])
	if !ok || !now.Before(time.Unix(exp, 0).Add(skew)) {
		return "the token is expired or has no exp"
	}
	if iat, ok := num(cl["iat"]); ok && time.Unix(iat, 0).After(now.Add(time.Minute)) {
		return "iat is in the future"
	}
	if n, _ := cl["nonce"].(string); n != nonce {
		return "nonce is not the one sent"
	}
	if s, _ := cl["sub"].(string); s == "" || len(s) > 255 {
		return "sub is missing or too long"
	}
	return ""
}

func num(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f > 1e12 {
		return 0, false
	}
	return int64(f), true
}

// Check judges a provider. It never panics on a provider's text and never returns it: the report holds closed sentences only.
func Check(ctx context.Context, cfg Config) Report {
	c := &checker{cfg: cfg, rows: map[string]*Row{}}
	if cfg.Client == nil || cfg.Driver == nil || cfg.Issuer == "" || cfg.ClientID == "" || cfg.RedirectURI == "" {
		c.set(RowDiscovery, Fail, "the check is not configured (issuer, client, redirect, client and driver are needed)")
		c.skipFrom("discovery failed", RowPKCE, RowSignature, RowClaims, RowAuthTime, RowPromptLogn, RowMaxAge, RowSub, RowEndSession)
		return c.report()
	}
	wait := cfg.MaxAgeWait
	if wait <= 0 {
		wait = 3 * time.Second
	}
	sleep := cfg.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	rest := []string{RowPKCE, RowSignature, RowClaims, RowAuthTime, RowPromptLogn, RowMaxAge, RowSub, RowEndSession}

	// 1. discovery
	var d discovery
	if err := getJSON(ctx, cfg.Client, strings.TrimSuffix(cfg.Issuer, "/")+"/.well-known/openid-configuration", &d); err != nil {
		c.set(RowDiscovery, Fail, err.Error())
		c.skipFrom("discovery failed", rest...)
		return c.report()
	}
	switch {
	case d.Issuer != cfg.Issuer:
		c.set(RowDiscovery, Fail, "the document's issuer is not the configured issuer")
		c.skipFrom("discovery failed", rest...)
		return c.report()
	case d.AuthEndpoint == "" || d.TokenEnd == "" || d.JWKSURI == "":
		c.set(RowDiscovery, Fail, "the document lacks the authorization, token or key endpoint")
		c.skipFrom("discovery failed", rest...)
		return c.report()
	}
	c.set(RowDiscovery, Pass, "the issuer is the configured one and the three endpoints are given")

	// 2. PKCE
	hasS256 := false
	for _, m := range d.PKCE {
		hasS256 = hasS256 || m == "S256"
	}
	if hasS256 {
		c.set(RowPKCE, Pass, "S256 is advertised")
	} else {
		c.set(RowPKCE, Fail, "code_challenge_methods_supported does not hold S256")
	}
	if d.EndSession != "" {
		c.set(RowEndSession, Info, "end_session_endpoint is advertised")
	} else {
		c.set(RowEndSession, Info, "end_session_endpoint is not advertised (logout is not required)")
	}

	// the walks: 1 a plain login, 2 asks for auth_time with a large max_age, 3 prompt=login, 4 max_age=1 after the session aged
	var subs []string
	var authTimes []int64
	take := func(w walkResult) bool { // false: the token is not trusted, so its claims are not read
		if w.sigErr != nil {
			c.set(RowSignature, Fail, w.sigErr.Error())
			return false
		}
		c.set(RowSignature, Pass, "the signature verifies with RS256 or ES256 against the key set")
		if w.claimErr != "" {
			c.set(RowClaims, Fail, w.claimErr)
			return true
		}
		c.set(RowClaims, Pass, "iss, aud, exp, iat, nonce and sub are right")
		return true
	}
	flowFail := func(err error) Report {
		c.set(RowSignature, Fail, err.Error())
		c.skipFrom("the flow failed", RowClaims, RowAuthTime, RowPromptLogn, RowMaxAge, RowSub)
		return c.report()
	}

	w1, err := c.walk(ctx, d, nil)
	if err != nil {
		return flowFail(err)
	}
	trusted := take(w1)
	if trusted {
		if s, _ := w1.claims["sub"].(string); s != "" {
			subs = append(subs, s)
		}
	}
	w2, err := c.walk(ctx, d, url.Values{"max_age": {"3600"}})
	if err != nil {
		return flowFail(err)
	}
	if t := take(w2); !t {
		trusted = false
	} else if s, _ := w2.claims["sub"].(string); s != "" {
		subs = append(subs, s)
	}
	if !trusted {
		c.skipFrom("the ID token is not trusted (the signature row failed)", RowClaims, RowAuthTime, RowPromptLogn, RowMaxAge, RowSub)
		return c.report()
	}

	// 5. auth_time when max_age is asked
	at2, hasAT := num(w2.claims["auth_time"])
	if !hasAT {
		c.set(RowAuthTime, Fail, "no auth_time although max_age was asked (OpenID Connect Core section 2 requires it)")
	} else if c.future(at2) {
		c.set(RowAuthTime, Fail, "auth_time is in the future")
	} else {
		c.set(RowAuthTime, Pass, "auth_time is present when max_age is asked")
		authTimes = append(authTimes, at2)
	}

	// 6. prompt=login
	w3, err := c.walk(ctx, d, url.Values{"prompt": {"login"}})
	if err != nil {
		return flowFail(err)
	}
	if !take(w3) {
		c.skipFrom("the ID token is not trusted (the signature row failed)", RowPromptLogn, RowMaxAge, RowSub)
		return c.report()
	}
	if s, _ := w3.claims["sub"].(string); s != "" {
		subs = append(subs, s)
	}
	switch at3, has3 := num(w3.claims["auth_time"]); {
	case !w3.loggedIn:
		c.set(RowPromptLogn, Fail, "prompt=login did not show the login again")
	case has3 && c.future(at3):
		c.set(RowPromptLogn, Fail, "auth_time is in the future")
	case has3 && c.status(RowAuthTime) == Pass && at3 < at2: // only against an auth_time that was itself accepted
		c.set(RowPromptLogn, Fail, "auth_time went back after a new login")
	default:
		c.set(RowPromptLogn, Pass, "prompt=login shows the login again")
	}

	// 7. max_age, after the session has aged
	if c.status(RowAuthTime) != Pass {
		c.set(RowMaxAge, Skip, "auth_time is not given, so max_age cannot be judged")
	} else {
		sleep(wait)
		w4, err := c.walk(ctx, d, url.Values{"max_age": {"1"}})
		if err != nil {
			return flowFail(err)
		}
		if !take(w4) {
			c.skipFrom("the ID token is not trusted (the signature row failed)", RowMaxAge, RowSub)
			return c.report()
		}
		if s, _ := w4.claims["sub"].(string); s != "" {
			subs = append(subs, s)
		}
		at4, has4 := num(w4.claims["auth_time"])
		age := c.now().Sub(time.Unix(at4, 0))
		switch {
		case !w4.loggedIn:
			c.set(RowMaxAge, Fail, "max_age=1 after the session aged did not ask for a login")
		case !has4:
			c.set(RowMaxAge, Fail, "no auth_time after max_age")
		case c.future(at4):
			c.set(RowMaxAge, Fail, "auth_time is in the future")
		case age > time.Second+skew:
			c.set(RowMaxAge, Fail, "auth_time is older than the max_age that was asked")
		default:
			c.set(RowMaxAge, Pass, "max_age forces a new login and auth_time is fresh")
		}
	}
	_ = authTimes

	// 8. the subject is the same person's every time
	same := len(subs) > 0
	for _, s := range subs {
		same = same && s == subs[0]
	}
	if same {
		c.set(RowSub, Pass, "sub is the same across logins of one user")
	} else {
		c.set(RowSub, Fail, "sub differs between logins of one user")
	}
	return c.report()
}
