package console

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/oidccheck"
	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-L1 (ADR-031 A4, D141, D144): the gate's own login through one generic OIDC provider, against the stand-in of slice L0 with each of its faults.

const (
	rigSecret   = "client-secret-of-the-gate"
	rigSub      = "user-1" // the stand-in's default sub
	callbackURL = "https://" + testHost + loginCallback
)

type journalBox struct {
	mu  sync.Mutex
	all []Access
}

func (j *journalBox) add(a Access) { j.mu.Lock(); j.all = append(j.all, a); j.mu.Unlock() }
func (j *journalBox) snapshot() []Access {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Access(nil), j.all...)
}
func (j *journalBox) has(outcome, reason string) bool {
	for _, a := range j.snapshot() {
		if a.Outcome == outcome && a.Reason == reason {
			return true
		}
	}
	return false
}

type countingTransport struct {
	base http.RoundTripper
	jwks atomic.Int32
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/jwks") {
		c.jwks.Add(1)
	}
	return c.base.RoundTrip(r)
}

type oidcRig struct {
	g    *Gate
	up   *fakeUpstream
	p    *oidctest.Provider
	jr   *journalBox
	ct   *countingTransport
	drv  *oidccheck.HTTPDriver
	mu   sync.Mutex
	clk  time.Time
	seen []string
}

func (r *oidcRig) now() time.Time          { r.mu.Lock(); defer r.mu.Unlock(); return r.clk }
func (r *oidcRig) advance(d time.Duration) { r.mu.Lock(); r.clk = r.clk.Add(d); r.mu.Unlock() }

func newOIDCRig(t *testing.T, k oidctest.Knobs, tweak ...func(*OIDCOptions)) *oidcRig {
	t.Helper()
	p := oidctest.New(k)
	t.Cleanup(p.Server.Close)
	p.AllowRedirect(callbackURL)
	p.RequireSecret(rigSecret)
	r := &oidcRig{p: p, jr: &journalBox{}, clk: time.Now()}
	p.Now = r.now
	r.ct = &countingTransport{base: http.DefaultTransport}
	o := OIDCOptions{Issuer: p.Issuer, ClientID: oidctest.ClientID, ClientSecret: []byte(rigSecret), Identities: []config.ConsoleLoginIdentity{{Sub: rigSub, Name: "maintainer"}},
		LoginHost: testHost, AllowHTTP: true, Now: r.now, Client: &http.Client{Transport: r.ct, Timeout: 2 * time.Second}}
	for _, f := range tweak {
		f(&o)
	}
	g, up, _ := newGate(t, func(g *Options) {
		g.OIDC = &o
		g.Journal = r.jr.add
		g.Observe = func(s string) { r.mu.Lock(); r.seen = append(r.seen, s); r.mu.Unlock() }
	})
	r.g, r.up = g, up
	r.drv = oidccheck.NewHTTPDriver(&http.Client{Timeout: 3 * time.Second}, callbackURL, oidctest.User, oidctest.Password)
	return r
}

// bare is a browser request: no forward-auth headers.
func bare(method, target string, cookies ...*http.Cookie) *http.Request {
	r := req(method, target, without(HeaderGate), without(HeaderUser), without(HeaderEmail))
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

func cookieOf(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name && c.MaxAge >= 0 && c.Value != "" {
			return c
		}
	}
	return nil
}

// walk starts a login, lets the browser do the provider's part and returns the callback request the provider sent it to, with the state cookie the gate set.
func (r *oidcRig) walk(t *testing.T) (cb *url.URL, state *http.Cookie) {
	t.Helper()
	w := serve(r.g, bare("GET", loginStart))
	if w.Code != http.StatusFound {
		t.Fatalf("start: %d %q", w.Code, w.Body.String())
	}
	state = cookieOf(w, stateCookie)
	if state == nil {
		t.Fatal("start set no state cookie")
	}
	res, err := r.drv.Authorize(context.Background(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("the provider's part: %v", err)
	}
	return res.Redirect, state
}

func (r *oidcRig) callback(cb *url.URL, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return serve(r.g, bare("GET", cb.RequestURI(), cookies...))
}

func (r *oidcRig) login(t *testing.T) *http.Cookie {
	t.Helper()
	cb, st := r.walk(t)
	w := r.callback(cb, st)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("callback: %d %q", w.Code, w.Body.String())
	}
	c := cookieOf(w, sessionCookie)
	if c == nil {
		t.Fatal("no session cookie")
	}
	return c
}

func TestAProviderLoginGivesASessionTheGateAcceptsAndTheRequestIsTheStandardOne(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	asks := r.p.Authorizations()
	if len(asks) != 1 {
		t.Fatalf("%d authorization requests", len(asks))
	}
	q := asks[0]
	if q.Get("response_type") != "code" || q.Get("client_id") != oidctest.ClientID || q.Get("redirect_uri") != callbackURL || q.Get("scope") != "openid" ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 40 || len(q.Get("nonce")) < 40 || q.Get("prompt") != "" || q.Get("max_age") != "" {
		t.Errorf("the authorization request: %v", q)
	}
	if st.Value != q.Get("state") || !st.Secure || !st.HttpOnly || st.SameSite != http.SameSiteLaxMode || st.Path != "/" || st.Domain != "" || !strings.HasPrefix(st.Name, "__Host-") {
		t.Errorf("the state cookie: %+v", st)
	}
	w := r.callback(cb, st)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Fatalf("callback: %d %q", w.Code, w.Body.String())
	}
	ses := cookieOf(w, sessionCookie)
	if ses == nil || !ses.Secure || !ses.HttpOnly || ses.SameSite != http.SameSiteLaxMode || ses.Path != "/" || ses.Domain != "" || !strings.HasPrefix(ses.Name, "__Host-") || len(ses.Value) < 40 || ses.MaxAge != int(defaultSession/time.Second) {
		t.Fatalf("the session cookie: %+v", ses)
	}
	if cleared := w.Result().Cookies(); !hasCleared(cleared, stateCookie) {
		t.Errorf("the state cookie was not cleared: %v", cleared)
	}
	if !r.jr.has("login", "") {
		t.Errorf("no login line: %+v", r.jr.snapshot())
	}
	// the session is accepted with none of the forward-auth headers, and the Bridge is told the operator
	w2 := serve(r.g, bare("GET", "/health", ses))
	wantStatus(t, "session", w2, r.up, 200)
	if got := r.up.last(t).Header.Get(HeaderOperator); got != "maintainer" {
		t.Errorf("operator %q", got)
	}
	found := false
	for _, a := range r.jr.snapshot() {
		if a.Outcome == "allowed" && a.Via == "oidc" && a.Operator == "maintainer" {
			found = true
		}
	}
	if !found {
		t.Errorf("the journal does not say the request was proven by the login: %+v", r.jr.snapshot())
	}
	// no cookie, no headers: refused with the proxy path's own word
	n := r.up.count()
	if w3 := serve(r.g, bare("GET", "/health")); w3.Code != http.StatusForbidden || r.up.count() != n {
		t.Errorf("no way: %d", w3.Code)
	}
}

func hasCleared(cs []*http.Cookie, name string) bool {
	for _, c := range cs {
		if c.Name == name && c.MaxAge < 0 {
			return true
		}
	}
	return false
}

// Each fault of the stand-in makes exactly one refusal, with a closed reason, no session and no upstream call.
func TestEveryFaultOfTheStandInIsRefusedWithNoSession(t *testing.T) {
	for name, c := range map[string]struct {
		k      oidctest.Knobs
		reason string
	}{
		"a wrong issuer":       {oidctest.Knobs{WrongIss: true}, reasonID},
		"a wrong audience":     {oidctest.Knobs{WrongAud: true}, reasonID},
		"an expired token":     {oidctest.Knobs{Expired: true}, reasonID},
		"a wrong nonce":        {oidctest.Knobs{WrongNonce: true}, reasonID},
		"alg none":             {oidctest.Knobs{AlgNone: true}, reasonID},
		"an HMAC with the key": {oidctest.Knobs{HMACWithPublic: true}, reasonID},
		"an unknown key id":    {oidctest.Knobs{UnknownKid: true}, reasonID},
		"an RS256 key set":     {oidctest.Knobs{Alg: "RS256"}, ""}, // honest: must pass
	} {
		r := newOIDCRig(t, c.k)
		cb, st := r.walk(t)
		w := r.callback(cb, st)
		if c.reason == "" {
			if w.Code != http.StatusFound || cookieOf(w, sessionCookie) == nil {
				t.Errorf("%s: %d", name, w.Code)
			}
			continue
		}
		if w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil || !r.jr.has("refused", c.reason) {
			t.Errorf("%s: %d session=%v journal=%+v", name, w.Code, cookieOf(w, sessionCookie) != nil, r.jr.snapshot())
		}
		if body := w.Body.String(); strings.Contains(body, "tester") || strings.Contains(body, "user-1") || strings.Contains(body, st.Value) {
			t.Errorf("%s: the refusal says something: %q", name, body)
		}
		if r.up.count() != 0 {
			t.Errorf("%s: an upstream call", name)
		}
	}
}

func TestAProviderThatCannotBeTrustedNeverGetsAPageOrASession(t *testing.T) {
	for name, k := range map[string]oidctest.Knobs{"down": {Down: true}, "no S256": {NoS256: true}, "a discovery with another issuer": {IssuerMismatch: true}} {
		r := newOIDCRig(t, k)
		w := serve(r.g, bare("GET", loginStart))
		if w.Code != http.StatusServiceUnavailable || cookieOf(w, stateCookie) != nil || w.Header().Get("Location") != "" || !r.jr.has("failed", reasonDown) {
			t.Errorf("%s: %d %v", name, w.Code, r.jr.snapshot())
		}
		// the proxy path is untouched by a broken provider
		wantStatus(t, name+": proxy", serve(r.g, req("GET", "/health")), r.up, 200)
	}
	r := newOIDCRig(t, oidctest.Knobs{Slow: true}, func(o *OIDCOptions) { o.Client = &http.Client{Timeout: 200 * time.Millisecond} })
	start := time.Now()
	w := serve(r.g, bare("GET", loginStart))
	if w.Code != http.StatusServiceUnavailable || time.Since(start) > 3*time.Second {
		t.Errorf("slow: %d after %v", w.Code, time.Since(start))
	}
}

func TestAStateIsUsedOnceAndBelongsToTheBrowserThatStartedIt(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	if w := r.callback(cb, st); w.Code != http.StatusFound {
		t.Fatalf("first use: %d", w.Code)
	}
	if w := r.callback(cb, st); w.Code != http.StatusForbidden || !r.jr.has("refused", reasonState) {
		t.Errorf("replay: %d %v", w.Code, r.jr.snapshot())
	}
	// a callback with no state cookie, with another browser's, with two, or with none in the URL
	cb2, st2 := r.walk(t)
	_, otherSt := r.walk(t)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no cookie":      r.callback(cb2),
		"another cookie": r.callback(cb2, otherSt),
		"two cookies":    r.callback(cb2, st2, st2),
		"no state":       serve(r.g, bare("GET", loginCallback+"?code=x", st2)),
		"two states":     serve(r.g, bare("GET", cb2.RequestURI()+"&state=other", st2)),
		"an empty code":  serve(r.g, bare("GET", loginCallback+"?state="+url.QueryEscape(st2.Value)+"&code=", st2)),
	} {
		if w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	// the state of the second walk is still good for the browser that holds it
	if w := r.callback(cb2, st2); w.Code != http.StatusFound {
		t.Errorf("the right browser: %d", w.Code)
	}
}

func TestAStateOlderThanTenMinutesIsRefused(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	r.advance(pendingTTL + time.Second)
	if w := r.callback(cb, st); w.Code != http.StatusForbidden || !r.jr.has("refused", reasonState) {
		t.Errorf("%d %v", w.Code, r.jr.snapshot())
	}
}

func TestAnIdentityNotInTheListIsRefusedAndTheEmailNeverMatters(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	r.p.SetSub("a-stranger")
	cb, st := r.walk(t)
	if w := r.callback(cb, st); w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil || !r.jr.has("refused", reasonIdentity) {
		t.Errorf("a stranger: %d %v", w.Code, r.jr.snapshot())
	}
	// a sub that only looks like the allowed one
	for _, sub := range []string{"user-1 ", "User-1", "user-1\u200b", "user-10", "user-"} {
		r.p.SetSub(sub)
		cb, st := r.walk(t)
		if w := r.callback(cb, st); w.Code != http.StatusForbidden {
			t.Errorf("%q: %d", sub, w.Code)
		}
	}
}

func TestAWrongClientSecretIsATokenExchangeFailure(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{}, func(o *OIDCOptions) { o.ClientSecret = []byte("not-the-secret") })
	cb, st := r.walk(t)
	if w := r.callback(cb, st); w.Code != http.StatusForbidden || !r.jr.has("refused", reasonToken) {
		t.Errorf("%d %v", w.Code, r.jr.snapshot())
	}
}

func TestAnErrorOrAnotherIssuerInTheCallbackIsRefused(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	q := cb.Query()
	q.Set("iss", "https://evil.example")
	if w := serve(r.g, bare("GET", loginCallback+"?"+q.Encode(), st)); w.Code != http.StatusForbidden {
		t.Errorf("another issuer: %d", w.Code)
	}
	cb, st = r.walk(t)
	q = url.Values{"state": {st.Value}, "error": {"access_denied"}, "error_description": {"<script>"}}
	w := serve(r.g, bare("GET", loginCallback+"?"+q.Encode(), st))
	if w.Code != http.StatusForbidden || !r.jr.has("refused", reasonProvider) || strings.Contains(w.Body.String(), "script") {
		t.Errorf("an error from the provider: %d %q", w.Code, w.Body.String())
	}
	// an honest issuer parameter is accepted
	cb, st = r.walk(t)
	q = cb.Query()
	q.Set("iss", r.p.Issuer)
	if w := serve(r.g, bare("GET", loginCallback+"?"+q.Encode(), st)); w.Code != http.StatusFound {
		t.Errorf("the right issuer parameter: %d", w.Code)
	}
}

func TestTheSessionExpiresEndsAtLogoutAndOnlyOneCookieCounts(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{}, func(o *OIDCOptions) { o.SessionTTL = time.Hour })
	ses := r.login(t)
	wantStatus(t, "fresh", serve(r.g, bare("GET", "/health", ses)), r.up, 200)
	other := &http.Cookie{Name: sessionCookie, Value: strings.Repeat("x", 43)}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"a guessed id":  serve(r.g, bare("GET", "/health", other)),
		"two cookies":   serve(r.g, bare("GET", "/health", ses, other)),
		"a short value": serve(r.g, bare("GET", "/health", &http.Cookie{Name: sessionCookie, Value: "abc"})),
	} {
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	n := r.up.count()
	// logout ends it at once
	w := serve(r.g, bare("GET", loginLogout, ses))
	if w.Code != http.StatusFound || !hasCleared(w.Result().Cookies(), sessionCookie) {
		t.Errorf("logout: %d", w.Code)
	}
	if w := serve(r.g, bare("GET", "/health", ses)); w.Code != http.StatusForbidden || r.up.count() != n {
		t.Errorf("after logout: %d", w.Code)
	}
	ses = r.login(t)
	r.advance(time.Hour + time.Second)
	if w := serve(r.g, bare("GET", "/health", ses)); w.Code != http.StatusForbidden {
		t.Errorf("expired: %d", w.Code)
	}
}

func TestOnlySixteenSessionsAreHeld(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	first := r.login(t)
	for i := 0; i < maxSessions; i++ {
		r.advance(time.Second)
		r.login(t)
	}
	if w := serve(r.g, bare("GET", "/health", first)); w.Code != http.StatusForbidden {
		t.Errorf("the oldest session survived the cap: %d", w.Code)
	}
}

func TestTheProxyPathIsUnchangedWithTheLoginOnAndTheLoginRoutesAreStrict(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	w := serve(r.g, req("GET", "/health"))
	wantStatus(t, "proxy", w, r.up, 200)
	if got := r.up.last(t).Header.Get(HeaderOperator); got != testUser {
		t.Errorf("operator %q", got)
	}
	for _, a := range r.jr.snapshot() {
		if a.Via != "" {
			t.Errorf("the proxy path's line says %q", a.Via)
		}
	}
	foreign := func(rq *http.Request) { rq.Host = "evil.example" }
	origin := func(rq *http.Request) { rq.Header.Set("Origin", "https://evil.example") }
	for name, c := range map[string]struct {
		rq   *http.Request
		want int
	}{
		"a POST to start":    {bare("POST", loginStart), http.StatusMethodNotAllowed},
		"a query on start":   {bare("GET", loginStart+"?x=1"), http.StatusNotFound},
		"a query on logout":  {bare("GET", loginLogout+"?x=1"), http.StatusNotFound},
		"an unknown route":   {bare("GET", loginPrefix+"other"), http.StatusNotFound},
		"a foreign host":     {req("GET", loginStart, without(HeaderGate), foreign), http.StatusForbidden},
		"a foreign Origin":   {req("GET", loginStart, without(HeaderGate), origin), http.StatusForbidden},
		"a body on callback": {func() *http.Request { q := bare("GET", loginCallback); q.ContentLength = 3; return q }(), http.StatusBadRequest},
	} {
		if w := serve(r.g, c.rq); w.Code != c.want {
			t.Errorf("%s: %d, want %d", name, w.Code, c.want)
		}
	}
}

func TestAnUnknownKeyIdRefetchesTheKeysAtMostOncePerMinute(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{UnknownKid: true})
	for i := 0; i < 4; i++ {
		cb, st := r.walk(t)
		if w := r.callback(cb, st); w.Code != http.StatusForbidden {
			t.Fatalf("round %d: %d", i, w.Code)
		}
	}
	if n := r.ct.jwks.Load(); n != 2 { // the first fetch, and one more for the unknown kid within the minute
		t.Errorf("%d fetches of the key set in four logins within a minute, want 2", n)
	}
	r.advance(2 * time.Minute)
	cb, st := r.walk(t)
	r.callback(cb, st)
	if n := r.ct.jwks.Load(); n != 3 {
		t.Errorf("%d fetches after the minute, want 3", n)
	}
}

func TestWithoutAProviderThereAreNoLoginRoutes(t *testing.T) {
	g, up, _ := newGate(t)
	for _, p := range []string{loginStart, loginCallback, loginLogout} {
		wantStatus(t, p, serve(g, bare("GET", p)), up, 404)
		wantStatus(t, p+" with the headers", serve(g, req("GET", p)), up, 404)
	}
	wantStatus(t, "no way", serve(g, bare("GET", "/health")), up, 403)
}

func TestTheLoginHostAndTheIssuerAreChecked(t *testing.T) {
	good := OIDCOptions{Issuer: "https://id.example.test/realms/x", ClientID: "c", ClientSecret: []byte("sssssssss"), Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}, LoginHost: testHost}
	bad := map[string]func(*OIDCOptions){
		"another host":              func(o *OIDCOptions) { o.LoginHost = "other.example.test" },
		"an http issuer":            func(o *OIDCOptions) { o.Issuer = "http://id.example.test" },
		"a trailing slash":          func(o *OIDCOptions) { o.Issuer = "https://id.example.test/" },
		"no secret":                 func(o *OIDCOptions) { o.ClientSecret = nil },
		"no identity":               func(o *OIDCOptions) { o.Identities = nil },
		"five identities":           func(o *OIDCOptions) { o.Identities = make([]config.ConsoleLoginIdentity, 5) },
		"an identity without a sub": func(o *OIDCOptions) { o.Identities = []config.ConsoleLoginIdentity{{Sub: ""}} },
	}
	for name, f := range bad {
		o := good
		f(&o)
		if _, err := NewGate(Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: &fakeUpstream{}, OIDC: &o}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	o := good
	if _, err := NewGate(Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: &fakeUpstream{}, OIDC: &o}); err != nil {
		t.Errorf("the good options: %v", err)
	}
}

// The claims of an ID token, one defect at a time (OIDC Core 3.1.3.7): the checks the stand-in cannot make a signed token fail on (a list of audiences, azp, the not-before times).
func TestTheClaimsOfAnIDTokenAreCheckedOneByOne(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l, err := newOIDCLogin(OIDCOptions{Issuer: "https://id.example.test/realms/x", ClientID: "cirak", ClientSecret: []byte("sssssssss"), Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}, LoginHost: testHost})
	if err != nil {
		t.Fatal(err)
	}
	good := func() map[string]any {
		return map[string]any{"iss": "https://id.example.test/realms/x", "aud": "cirak", "sub": "abc", "nonce": "N", "exp": float64(now.Add(5 * time.Minute).Unix()), "iat": float64(now.Unix())}
	}
	if !l.claimsOK(good(), "N", now) {
		t.Fatal("the good claims were refused")
	}
	with := func(k string, v any) map[string]any { c := good(); c[k] = v; return c }
	without := func(k string) map[string]any { c := good(); delete(c, k); return c }
	cases := map[string]map[string]any{
		"another issuer":                        with("iss", "https://id.example.test/realms/y"),
		"an issuer with a slash":                with("iss", "https://id.example.test/realms/x/"),
		"no issuer":                             without("iss"),
		"another audience":                      with("aud", "other"),
		"no audience":                           without("aud"),
		"a list without the client":             with("aud", []any{"a", "b"}),
		"a list, no azp":                        with("aud", []any{"cirak", "other"}),
		"a list, another azp":                   func() map[string]any { c := with("aud", []any{"cirak", "other"}); c["azp"] = "other"; return c }(),
		"a single audience, azp not the client": with("azp", "other"),
		"an audience that is a number":          with("aud", 7.0),
		"another nonce":                         with("nonce", "M"),
		"no nonce":                              without("nonce"),
		"a nonce that is a number":              with("nonce", 1.0),
		"expired":                               with("exp", float64(now.Add(-time.Minute).Unix())),
		"no expiry":                             without("exp"),
		"an expiry that is a string":            with("exp", "9999999999"),
		"issued in the future":                  with("iat", float64(now.Add(time.Hour).Unix())),
		"not before in the future":              with("nbf", float64(now.Add(time.Hour).Unix())),
		"an iat that is a string":               with("iat", "1"),
		"no sub":                                without("sub"),
		"an empty sub":                          with("sub", ""),
		"a sub with a space":                    with("sub", "a b"),
		"a sub that is a number":                with("sub", 5.0),
	}
	for name, c := range cases {
		if l.claimsOK(c, "N", now) {
			t.Errorf("%s: accepted", name)
		}
	}
	if l.claimsOK(good(), "", now) {
		t.Error("an empty expected nonce matched")
	}
	// the allowed shapes
	okCases := map[string]map[string]any{
		"a list with azp":           func() map[string]any { c := with("aud", []any{"cirak", "other"}); c["azp"] = "cirak"; return c }(),
		"a one-element list":        with("aud", []any{"cirak"}),
		"an expiry inside the skew": with("exp", float64(now.Add(-10*time.Second).Unix())),
		"an iat inside the skew":    with("iat", float64(now.Add(10*time.Second).Unix())),
	}
	for name, c := range okCases {
		if !l.claimsOK(c, "N", now) {
			t.Errorf("%s: refused", name)
		}
	}
}

func TestTwoValidSessionCookiesAreNotOneSession(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	a, b := r.login(t), r.login(t)
	wantStatus(t, "one", serve(r.g, bare("GET", "/health", a)), r.up, 200)
	n := r.up.count()
	if w := serve(r.g, bare("GET", "/health", a, b)); w.Code != http.StatusForbidden || r.up.count() != n {
		t.Errorf("two valid cookies: %d", w.Code)
	}
}

func TestTheLoginRoutesAnswerOnTheFirstHostOnly(t *testing.T) {
	p := oidctest.New(oidctest.Knobs{})
	t.Cleanup(p.Server.Close)
	o := OIDCOptions{Issuer: p.Issuer, ClientID: oidctest.ClientID, ClientSecret: []byte(rigSecret), Identities: []config.ConsoleLoginIdentity{{Sub: rigSub}}, LoginHost: testHost, AllowHTTP: true, Client: p.Server.Client()}
	g, up, _ := newGate(t, func(g *Options) { g.Hosts = []string{testHost, "second.example.test"}; g.OIDC = &o })
	other := bare("GET", loginStart)
	other.Host = "second.example.test"
	if w := serve(g, other); w.Code != http.StatusForbidden || up.count() != 0 {
		t.Errorf("the second host: %d", w.Code)
	}
	if w := serve(g, bare("GET", loginStart)); w.Code != http.StatusFound {
		t.Errorf("the first host: %d", w.Code)
	}
}

// What the provider says is bounded and a redirect is an answer, not a path (the token endpoint of a rogue provider must not send the gate, and its client secret, elsewhere).
func TestTheGateFollowsNoRedirectAndReadsAtMostAQuarterMegabyte(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer target.Close()
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("a", maxProviderBody+1)))
		case "/edge":
			_, _ = w.Write([]byte(strings.Repeat("a", maxProviderBody)))
		}
	}))
	defer big.Close()
	l, err := newOIDCLogin(OIDCOptions{Issuer: "https://id.example.test/x", ClientID: "c", ClientSecret: []byte("sssssssss"), Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}, LoginHost: testHost})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) ([]byte, error) {
		rq, _ := http.NewRequest("POST", big.URL+path, strings.NewReader("client_secret=x"))
		return l.do(context.Background(), rq)
	}
	if _, err := get("/redirect"); err == nil || hits.Load() != 0 {
		t.Errorf("a redirect was followed (%d hits) or accepted: %v", hits.Load(), err)
	}
	if _, err := get("/big"); err == nil {
		t.Error("a body over the bound was accepted")
	}
	if b, err := get("/edge"); err != nil || len(b) != maxProviderBody {
		t.Errorf("a body at the bound: %d %v", len(b), err)
	}
}

// FIX-2084 (review #2086, P2-1): /login/oidc/start needs no proof, so the logins in flight are bounded per peer and the global bound drops the oldest instead of refusing.
// logoutWith is a logout request that carries the given Sec-Fetch-Site values (none when the list is empty).
func logoutWith(ses *http.Cookie, vals ...string) *http.Request {
	q := bare("GET", loginLogout)
	if ses != nil {
		q.AddCookie(ses)
	}
	if len(vals) > 0 {
		q.Header["Sec-Fetch-Site"] = vals
	}
	return q
}

func startFrom(r *oidcRig, peer string) *httptest.ResponseRecorder {
	q := bare("GET", loginStart)
	q.RemoteAddr = peer + ":4000"
	return serve(r.g, q)
}

func TestOnePeerCannotFillTheLoginsInFlightAndAnotherStillLogsIn(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	var firstStates []string
	for i := 0; i < maxPending+1; i++ { // A's probe: 64 starts from one peer, then the 65th
		w := startFrom(r, "10.9.9.9")
		if w.Code != http.StatusFound {
			t.Fatalf("start %d from one peer: %d", i, w.Code)
		}
		firstStates = append(firstStates, cookieOf(w, stateCookie).Value)
	}
	// the person's own login, from another peer, still works
	w := startFrom(r, "10.1.1.1")
	if w.Code != http.StatusFound {
		t.Fatalf("another peer's start: %d", w.Code)
	}
	st := cookieOf(w, stateCookie)
	res, err := r.drv.Authorize(context.Background(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatal(err)
	}
	if w := serve(r.g, bare("GET", res.Redirect.RequestURI(), st)); w.Code != http.StatusFound || cookieOf(w, sessionCookie) == nil {
		t.Errorf("the other peer's login: %d", w.Code)
	}
	r.g.oidc.mu.Lock()
	n := len(r.g.oidc.pending)
	r.g.oidc.mu.Unlock()
	if n > maxPerPeer {
		t.Errorf("%d logins in flight held for one peer, want at most %d", n, maxPerPeer)
	}
}

func TestThePerPeerCapDropsTheOldestOfThatPeerAndNoOtherPeers(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	other := startFrom(r, "10.2.2.2")
	otherState := cookieOf(other, stateCookie).Value
	var states []string
	for i := 0; i < maxPerPeer+1; i++ {
		r.advance(time.Second)
		states = append(states, cookieOf(startFrom(r, "10.3.3.3"), stateCookie).Value)
	}
	r.g.oidc.mu.Lock()
	defer r.g.oidc.mu.Unlock()
	if _, ok := r.g.oidc.pending[states[0]]; ok {
		t.Error("the oldest login of the peer was kept")
	}
	for _, s := range states[1:] {
		if _, ok := r.g.oidc.pending[s]; !ok {
			t.Errorf("a newer login of the peer was dropped (%d held, cap %d)", len(r.g.oidc.pending), maxPerPeer)
		}
	}
	if _, ok := r.g.oidc.pending[otherState]; !ok {
		t.Error("another peer's login was dropped")
	}
}

func TestTheGlobalCapDropsTheOldestInsteadOfRefusing(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	var first string
	for i := 0; i < maxPending+5; i++ {
		r.advance(time.Second)
		w := startFrom(r, fmt.Sprintf("10.4.%d.%d", i/200, i%200))
		if w.Code != http.StatusFound {
			t.Fatalf("start %d: %d", i, w.Code)
		}
		if i == 0 {
			first = cookieOf(w, stateCookie).Value
		}
	}
	r.g.oidc.mu.Lock()
	defer r.g.oidc.mu.Unlock()
	if len(r.g.oidc.pending) != maxPending {
		t.Errorf("%d held, want %d", len(r.g.oidc.pending), maxPending)
	}
	if _, ok := r.g.oidc.pending[first]; ok {
		t.Error("the oldest login of all survived the global cap")
	}
}

// P3-1: a cross-site navigation must not end the session.
func TestALogoutFromAnotherSiteDoesNotEndTheSession(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	ses := r.login(t)
	for _, v := range []string{"cross-site", "same-site", "bogus", ""} {
		w := serve(r.g, logoutWith(ses, v))
		if w.Code != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Site %q: %d", v, w.Code)
		}
	}
	if w := serve(r.g, logoutWith(ses, "same-origin", "same-origin")); w.Code != http.StatusForbidden {
		t.Errorf("two values: %d", w.Code)
	}
	wantStatus(t, "still signed in", serve(r.g, bare("GET", "/health", ses)), r.up, 200)
	for _, v := range []string{"same-origin", "none"} {
		ses := r.login(t)
		w := serve(r.g, logoutWith(ses, v))
		if w.Code != http.StatusFound {
			t.Errorf("Sec-Fetch-Site %q: %d", v, w.Code)
		}
		if w := serve(r.g, bare("GET", "/health", ses)); w.Code != http.StatusForbidden {
			t.Errorf("%q: the session survived the logout", v)
		}
	}
	// a browser that sends no header at all (old, or a script) still logs out
	ses = r.login(t)
	if w := serve(r.g, logoutWith(ses)); w.Code != http.StatusFound {
		t.Errorf("no header: %d", w.Code)
	}
}

// A link on another site makes the victim's browser send these; they must not use up the victim's failure budget (and so lock the address out).
func TestCrossSiteLogoutsDoNotSpendTheFailureBudget(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for i := 0; i < 30; i++ {
		q := logoutWith(nil, "cross-site")
		q.RemoteAddr = "10.7.7.7:4000"
		if w := serve(r.g, q); w.Code != http.StatusForbidden {
			t.Fatalf("logout %d: %d", i, w.Code)
		}
	}
	q := bare("GET", loginStart)
	q.RemoteAddr = "10.7.7.7:4000"
	if w := serve(r.g, q); w.Code != http.StatusFound {
		t.Errorf("the same address after 30 cross-site logouts: %d", w.Code)
	}
}
