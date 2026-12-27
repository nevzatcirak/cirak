package console

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// FIX-2084-2 (review #2095, D147): behind ONE reverse proxy every browser has the same TCP peer. Every test below uses that one address for everybody, the forward-auth path included.

const proxyPeer = "10.0.0.1:443"

func fromProxy(r *http.Request) *http.Request { r.RemoteAddr = proxyPeer; return r }

// B's probe 1 (P1-1): ten anonymous callbacks, then a good forward-auth request. The login routes can never close the other way in.
func TestAnonymousCallbacksFromTheProxyAddressNeverLockTheForwardAuthPath(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for i := 0; i < 60; i++ {
		w := serve(r.g, fromProxy(bare("GET", loginCallback+"?state=x&code=y")))
		if w.Code != http.StatusForbidden {
			t.Fatalf("anonymous callback %d: %d", i, w.Code)
		}
	}
	wantStatus(t, "a good forward-auth request after the callbacks", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
	// and the same after forged and unknown session cookies on ordinary routes
	for i := 0; i < 60; i++ {
		q := fromProxy(bare("GET", "/health"))
		q.AddCookie(&http.Cookie{Name: sessionCookie, Value: randomText(32)})
		if w := serve(r.g, q); w.Code != http.StatusForbidden && w.Code != http.StatusTooManyRequests { // refused: 403, then 429 once the count of requests with no proof is spent
			t.Fatalf("forged session %d: %d", i, w.Code)
		}
	}
	ses := r.login(t)
	if w := serve(r.g, fromProxy(bare("GET", "/health", ses))); w.Code != http.StatusOK {
		t.Errorf("a valid session after forged cookies: %d", w.Code)
	}
	wantStatus(t, "a good forward-auth request after the forged cookies", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
}

// B's probe 2 (P2-1): a person starts, many anonymous starts come from the same address, then the person's callback must log in.
func TestManyAnonymousStartsFromTheSameAddressNeverPushAPersonOut(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	w := serve(r.g, fromProxy(bare("GET", loginStart)))
	if w.Code != http.StatusFound {
		t.Fatalf("the person's start: %d", w.Code)
	}
	st := cookieOf(w, stateCookie)
	res, err := r.drv.Authorize(context.Background(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("the provider's part: %v", err)
	}
	for i := 0; i < 200; i++ {
		if w := serve(r.g, fromProxy(bare("GET", loginStart))); w.Code != http.StatusFound {
			t.Fatalf("anonymous start %d: %d", i, w.Code)
		}
	}
	w = serve(r.g, fromProxy(bare("GET", res.Redirect.RequestURI(), st)))
	if w.Code != http.StatusFound || cookieOf(w, sessionCookie) == nil {
		t.Errorf("the person's callback after 200 anonymous starts: %d %q", w.Code, w.Body.String())
	}
}

// ---- the sealed login (D147 point 2) ----------------------------------------------------------------------------------------------------------------------------------

func TestASealedLoginThatDoesNotOpenIsRefusedBeforeAnyCallToTheProvider(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	before := r.ct.all.Load()
	flip := func(v string, i int) string {
		b := []byte(v)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		return string(b)
	}
	other := newOIDCRig(t, oidctest.Knobs{})
	_, otherSt := other.walk(t)
	for name, c := range map[string]*http.Cookie{
		"a changed byte at the start":  {Name: stateCookie, Value: flip(st.Value, 3)},
		"a changed byte in the middle": {Name: stateCookie, Value: flip(st.Value, len(st.Value)/2)},
		"a changed last byte":          {Name: stateCookie, Value: flip(st.Value, len(st.Value)-2)},
		"a cut value":                  {Name: stateCookie, Value: st.Value[:len(st.Value)-8]},
		"the state itself":             {Name: stateCookie, Value: cb.Query().Get("state")},
		"another gate's login":         {Name: stateCookie, Value: otherSt.Value},
		"an empty value":               {Name: stateCookie, Value: "x"},
	} {
		if w := r.callback(cb, c); w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if got := r.ct.all.Load(); got != before {
		t.Errorf("%d call(s) to the provider for callbacks whose cookie did not open", got-before)
	}
	// the cookie is for the state it was made with: the right cookie with another state is refused too
	if w := serve(r.g, bare("GET", loginCallback+"?state=other&code=x", st)); w.Code != http.StatusForbidden {
		t.Errorf("another state: %d", w.Code)
	}
	if w := r.callback(cb, st); w.Code != http.StatusFound {
		t.Errorf("the right cookie after all that: %d", w.Code)
	}
}

func TestAGateThatRestartedHasNoLoginInFlight(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	g2, err := newOIDCLogin(r.g.oidc.o)
	if err != nil {
		t.Fatal(err)
	}
	r.g.oidc = g2 // the gate is made again: its key is new
	if w := r.callback(cb, st); w.Code != http.StatusForbidden {
		t.Errorf("a login in flight across a restart: %d", w.Code)
	}
}

func TestAnExpiredSealedLoginIsRefusedAndOneCookieIsGoodForOneExchange(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cb, st := r.walk(t)
	r.advance(pendingTTL + time.Second)
	if w := r.callback(cb, st); w.Code != http.StatusForbidden {
		t.Errorf("an old cookie: %d", w.Code)
	}
	cb, st = r.walk(t)
	if w := r.callback(cb, st); w.Code != http.StatusFound {
		t.Fatalf("first use: %d", w.Code)
	}
	before := r.ct.all.Load()
	if w := r.callback(cb, st); w.Code != http.StatusForbidden || r.ct.all.Load() != before {
		t.Errorf("the second use of one cookie: %d, %d call(s) to the provider", w.Code, r.ct.all.Load()-before)
	}
}

// The set of used cookies is bounded and never turns a person away: when it is full the oldest mark goes.
func TestTheSetOfUsedLoginsIsBoundedAndTheNewestIsAlwaysAccepted(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	l := r.g.oidc
	var last string
	for i := 0; i < maxSpentLogins+500; i++ {
		r.advance(time.Millisecond)
		p := loginPayload{State: randomText(8), Nonce: "n", Verifier: "v", ID: randomText(8), Made: r.now().UnixNano()}
		sealed, err := l.seal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := l.take(sealed, p.State); !ok {
			t.Fatalf("login %d was refused: the set must never turn a person away", i)
		}
		last = sealed
	}
	l.mu.Lock()
	n := len(l.spent)
	l.mu.Unlock()
	if n > maxSpentLogins {
		t.Errorf("%d used logins remembered, want at most %d", n, maxSpentLogins)
	}
	pl, _ := l.open(last)
	if _, ok := l.take(last, pl.State); ok {
		t.Error("the newest used cookie was accepted a second time")
	}
}

// Nothing is kept per start: a person's login survives any number of other starts, and the gate holds no table of them.
func TestStartsKeepNothingInTheGate(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for i := 0; i < 300; i++ {
		if w := serve(r.g, fromProxy(bare("GET", loginStart))); w.Code != http.StatusFound || cookieOf(w, stateCookie) == nil {
			t.Fatalf("start %d: %d", i, w.Code)
		}
	}
	r.g.oidc.mu.Lock()
	n := len(r.g.oidc.spent)
	r.g.oidc.mu.Unlock()
	if n != 0 {
		t.Errorf("%d marks held after 300 starts", n)
	}
}

// ---- the outbound calls are bounded (D147 point 3) ---------------------------------------------------------------------------------------------------------------------

func TestWhenEveryOutboundSlotIsTakenANewLoginIsToldToTryAgainAndNothingElseIs(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	ses := r.login(t)
	take := func() {
		for i := 0; i < maxOutbound; i++ {
			r.g.oidc.slots <- struct{}{}
		}
	}
	free := func() {
		for i := 0; i < maxOutbound; i++ {
			<-r.g.oidc.slots
		}
	}
	// a callback: the exchange needs a slot
	cb, st := r.walk(t)
	take()
	if w := r.callback(cb, st); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "try again") {
		t.Errorf("a callback with no slot: %d %q", w.Code, w.Body.String())
	}
	if !r.jr.has("failed", reasonBusy) {
		t.Errorf("the journal does not say busy: %+v", r.jr.snapshot())
	}
	wantStatus(t, "a valid session", serve(r.g, fromProxy(bare("GET", "/health", ses))), r.up, 200)
	wantStatus(t, "the forward-auth path", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
	free()
	// the busy answer did not use the cookie up: the same callback logs in once a slot is free
	if w := r.callback(cb, st); w.Code != http.StatusFound || cookieOf(w, sessionCookie) == nil {
		t.Errorf("the same callback once a slot is free: %d", w.Code)
	}
	// a start whose discovery is old needs a slot too
	r.advance(discoveryTTL + time.Second)
	take()
	w := serve(r.g, fromProxy(bare("GET", loginStart)))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "try again") {
		t.Errorf("a start with no slot: %d %q", w.Code, w.Body.String())
	}
	for i := 0; i < 20; i++ { // refused logins count against nobody
		serve(r.g, fromProxy(bare("GET", loginStart)))
	}
	wantStatus(t, "the forward-auth path after 20 busy starts", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
	wantStatus(t, "a valid session after 20 busy starts", serve(r.g, fromProxy(bare("GET", "/health", ses))), r.up, 200)
	free()
	if w := serve(r.g, fromProxy(bare("GET", loginStart))); w.Code != http.StatusFound {
		t.Errorf("a start once the slots are free: %d", w.Code)
	}
}

// ---- the two counts are separate (D147 point 1) ------------------------------------------------------------------------------------------------------------------------

func TestForgedSessionCookiesAreSlowedLikeAnyRequestWithNoProofAndTheForwardAuthPathStaysOpen(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	ses := r.login(t)
	forged := func() *http.Request {
		q := fromProxy(bare("GET", "/health"))
		q.AddCookie(&http.Cookie{Name: sessionCookie, Value: randomText(32)})
		return q
	}
	got429 := false
	for i := 0; i < 40; i++ {
		if serve(r.g, forged()).Code == http.StatusTooManyRequests {
			got429 = true
		}
	}
	if !got429 {
		t.Error("forged cookies are never limited: a request with no proof is not slowed")
	}
	wantStatus(t, "forward-auth", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
	wantStatus(t, "a valid session", serve(r.g, fromProxy(bare("GET", "/health", ses))), r.up, 200)
	q := fromProxy(req("GET", "/health")) // a good forward-auth request that also carries a stale cookie of the login
	q.AddCookie(&http.Cookie{Name: sessionCookie, Value: randomText(32)})
	wantStatus(t, "forward-auth with a stale cookie", serve(r.g, q), r.up, 200)
	// a POST by a valid session is not stopped either
	// control: the forward-auth path's own refusals still count, and block, as they always did
	for i := 0; i < failBudget; i++ {
		serve(r.g, fromProxy(req("GET", "/health", with(HeaderGate, "wrong"))))
	}
	if w := serve(r.g, fromProxy(req("GET", "/health", with(HeaderGate, "wrong")))); w.Code != http.StatusTooManyRequests {
		t.Errorf("the forward-auth path's own failures no longer block: %d", w.Code)
	}
	// and the login routes and a valid session are not stopped by that block
	if w := serve(r.g, fromProxy(bare("GET", loginStart))); w.Code != http.StatusFound {
		t.Errorf("a login start while the forward-auth path is blocked: %d", w.Code)
	}
	wantStatus(t, "a valid session while the forward-auth path is blocked", serve(r.g, fromProxy(bare("GET", "/health", ses))), r.up, 200)
}

func TestNoRefusalOfALoginRouteCountsAgainstTheForwardAuthPath(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for i := 0; i < 40; i++ {
		fromProxyReq := func(q *http.Request) *http.Request { return fromProxy(q) }
		serve(r.g, fromProxyReq(bare("GET", loginStart+"?x=1")))                                                      // a path refusal
		serve(r.g, fromProxyReq(req("GET", loginCallback+"?state=a&code=b", with("Origin", "https://evil.example")))) // an origin refusal
		q := bare("GET", loginStart)
		q.Host = "other.example"
		serve(r.g, fromProxyReq(q)) // a host refusal
		serve(r.g, fromProxyReq(bare("POST", loginStart)))
		serve(r.g, fromProxyReq(bare("GET", loginCallback+"?error=access_denied&state=a")))
		serve(r.g, fromProxyReq(bare("GET", loginCallback+"?state=a&code=b&iss=https://other.example")))
	}
	wantStatus(t, "forward-auth after 240 login-route refusals", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
}

// The write surface follows the same rule (D148): a POST with a forged session cookie brings no proof, is slowed like any such request, and never closes the forward-auth path.
func TestForgedSessionCookiesOnPostsAreSlowedAndNeverCloseTheForwardAuthPath(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	r.g.writeRT = &fakeProjects{}
	limited := false
	for i := 0; i < 40; i++ {
		q := fromProxy(wreq("/projects", regJSON, without(HeaderGate), without(HeaderUser), without(HeaderEmail)))
		q.AddCookie(&http.Cookie{Name: sessionCookie, Value: randomText(32)})
		switch w := serve(r.g, q); w.Code {
		case http.StatusTooManyRequests:
			limited = true
		case http.StatusForbidden:
		default:
			t.Fatalf("forged POST %d: %d", i, w.Code)
		}
	}
	if !limited {
		t.Error("forged cookies on POSTs are never limited")
	}
	wantStatus(t, "forward-auth after the forged POSTs", serve(r.g, fromProxy(req("GET", "/health"))), r.up, 200)
}
