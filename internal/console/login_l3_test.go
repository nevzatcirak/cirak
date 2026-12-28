package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-L3 (ADR-031 A4 section 2 and the L3 row; the gate side of ADR-039 A1 M1, task #2263): the step-up on the console's Approve. A person who signed in through the gate's own provider asks
// for `/login/oidc/stepup?request=<id>`; the gate sends them to the provider with prompt=login and max_age=0, checks auth_time ITSELF on return, and only then holds ONE approval for that
// request id and that session. Fake provider only.

const stepReq = "req_0a1b2c3d4e5f"

type stepRig struct{ *l2Rig }

func newStepRig(t *testing.T, k oidctest.Knobs) (*stepRig, *http.Cookie) {
	t.Helper()
	r := &stepRig{newL2Rig(t, "both", k, rigSub, "user-2")}
	r.turnOn(t)
	return r, r.login(t)
}

// walk is the browser's part: the step-up route with the session, the provider, the callback with the cookies given (nil: the session and the state cookie).
func (r *stepRig) walk(t *testing.T, req string, sess *http.Cookie, callbackSess ...*http.Cookie) (route, cb *httptest.ResponseRecorder) {
	t.Helper()
	route = serve(r.g, bare("GET", loginStepUp+"?request="+req, sess))
	if route.Code != http.StatusFound {
		return route, nil
	}
	st := cookieOf(route, stateCookie)
	res, err := r.drv.Authorize(t.Context(), route.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("the provider's part: %v", err)
	}
	if callbackSess == nil {
		callbackSess = []*http.Cookie{sess}
	}
	return route, serve(r.g, bare("GET", res.Redirect.RequestURI(), append([]*http.Cookie{st}, callbackSess...)...))
}

func (r *stepRig) ok(sess *http.Cookie, req string) bool {
	if sess == nil {
		return r.g.StepUpOK(bare("GET", "/"), req)
	}
	return r.g.StepUpOK(bare("GET", "/", sess), req)
}

func TestAStepUpAsksTheProviderForAFreshLoginAndHoldsOneApprovalForOneRequestOfOneSession(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	route, cb := r.walk(t, stepReq, sess)
	if cb == nil || cb.Code != http.StatusOK || cookieOf(cb, sessionCookie) != nil || !strings.Contains(cb.Body.String(), "approve") {
		t.Fatalf("route %d, callback %+v", route.Code, cb)
	}
	asks := r.p.Authorizations()
	if q := asks[len(asks)-1]; q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Fatalf("the step-up must ask for a fresh login: %v", q)
	}
	if !r.jr.has("stepup", "") {
		t.Fatal("no journal line for a passed step-up")
	}
	other := r.login(t) // another browser of the same person
	if r.ok(other, stepReq) || r.ok(sess, "req_ffffffffffff") || r.ok(nil, stepReq) {
		t.Fatal("the approval is not bound to the session and the request id")
	}
	if !r.ok(sess, stepReq) {
		t.Fatal("the session that stepped up does not hold the approval")
	}
	if r.ok(sess, stepReq) {
		t.Fatal("the approval is good more than once")
	}
}

func TestAStepUpWithoutAFreshLoginIsRefusedAndHoldsNothing(t *testing.T) {
	for name, k := range map[string]oidctest.Knobs{"no auth_time": {NoAuthTime: true}, "a stale auth_time": {StaleAuthTime: true}, "a future auth_time": {FutureAuthTimeAtPrompt: true}} {
		r, sess := newStepRig(t, k)
		_, cb := r.walk(t, stepReq, sess)
		if cb == nil || cb.Code != http.StatusForbidden || !r.jr.has("refused", "stepup_stale") {
			t.Errorf("%s: %+v", name, cb)
		}
		if r.ok(sess, stepReq) {
			t.Errorf("%s: an approval was held", name)
		}
	}
	// a provider that ignores prompt=login and max_age answers with the old login: the gate's own check is what refuses
	r, sess := newStepRig(t, oidctest.Knobs{IgnorePrompt: true, IgnoreMaxAge: true})
	r.advance(10 * time.Minute)
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != http.StatusForbidden || r.ok(sess, stepReq) {
		t.Errorf("a provider that ignores prompt and max_age: %+v", cb)
	}
}

func TestAStepUpByAnotherSubjectOrAnotherBrowserHoldsNothing(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	// the login at the provider is finished as another identity of the list: (iss, sub) is not the session's
	r.p.SetSub("user-2")
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != http.StatusForbidden || !r.jr.has("refused", "stepup_identity") || r.ok(sess, stepReq) {
		t.Fatalf("another identity of the list: %+v", cb)
	}
	r.p.SetSub("stranger")
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != http.StatusForbidden || r.ok(sess, stepReq) {
		t.Fatalf("a stranger: %+v", cb)
	}
	r.p.SetSub(rigSub)
	other := r.login(t)
	// the callback in a browser that holds no session, or another session of the same person, is not the browser that asked
	for name, c := range map[string][]*http.Cookie{"no session": {}, "another session": {other}} {
		if _, cb := r.walk(t, stepReq, sess, c...); cb == nil || cb.Code != http.StatusForbidden || !r.jr.has("refused", "stepup_session") || r.ok(sess, stepReq) || r.ok(other, stepReq) {
			t.Errorf("%s: %+v", name, cb)
		}
	}
}

func TestTheStepUpRouteNeedsASessionOfTheGatesOwnLoginAndTheGitHubPathKeepsThePairingCode(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	// the forward-auth headers are not a session: the proxy path has no fresh login to prove, its Approve needs the pairing code
	if w := serve(r.g, req("GET", loginStepUp+"?request="+stepReq)); w.Code != http.StatusForbidden {
		t.Fatalf("the proxy path stepped up: %d", w.Code)
	}
	if w := serve(r.g, bare("GET", loginStepUp+"?request="+stepReq)); w.Code != http.StatusForbidden {
		t.Fatalf("no session: %d", w.Code)
	}
	forged := &http.Cookie{Name: sessionCookie, Value: strings.Repeat("a", 43)}
	if w := serve(r.g, bare("GET", loginStepUp+"?request="+stepReq, forged)); w.Code != http.StatusForbidden {
		t.Fatalf("a forged session: %d", w.Code)
	}
	n := len(r.p.Authorizations())
	if w := serve(r.g, bare("GET", loginStepUp+"?request="+stepReq, sess)); w.Code != http.StatusFound || len(r.p.Authorizations()) != n {
		t.Fatalf("the session of the gate's own login does start it: %d", w.Code) // the one that must work, so the refusals above are not a dead route
	}
}

func TestTheStepUpRouteIsStrictAboutTheRequestAndTheNavigation(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	n := len(r.p.Authorizations())
	for name, target := range map[string]string{
		"no request":      loginStepUp,
		"an empty one":    loginStepUp + "?request=",
		"two requests":    loginStepUp + "?request=" + stepReq + "&request=req_999999999999",
		"an extra key":    loginStepUp + "?request=" + stepReq + "&prompt=none",
		"a bad shape":     loginStepUp + "?request=a%20b%0d%0a",
		"too long":        loginStepUp + "?request=" + strings.Repeat("a", 65),
		"too short":       loginStepUp + "?request=ab",
		"a slash":         loginStepUp + "?request=req_/../../x1234",
		"a fragment-like": loginStepUp + "?request=req_0a1b2c3d4e5f%23x",
	} {
		if w := serve(r.g, bare("GET", target, sess)); w.Code == http.StatusFound || w.Code == http.StatusOK {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	// SameSite=Lax sends the session on a link from another site: a cross-site navigation is refused, as the logout is
	for _, v := range []string{"cross-site", "same-site"} {
		q := bare("GET", loginStepUp+"?request="+stepReq, sess)
		q.Header.Set("Sec-Fetch-Site", v)
		if w := serve(r.g, q); w.Code != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Site %s: %d", v, w.Code)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodHead, http.MethodPut} {
		if w := serve(r.g, bare(m, loginStepUp+"?request="+stepReq, sess)); w.Code == http.StatusFound {
			t.Errorf("%s: %d", m, w.Code)
		}
	}
	if len(r.p.Authorizations()) != n {
		t.Fatal("a refused step-up reached the provider")
	}
}

func TestAnApprovalEndsAfterTenMinutesWithTheProviderOrWithTheSession(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	r.advance(11 * time.Minute)
	if r.ok(sess, stepReq) {
		t.Fatal("an approval older than ten minutes")
	}
	// a reset ends the sessions and with them what they held
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	if err := r.st.Reset(); err != nil {
		t.Fatal(err)
	}
	if r.ok(sess, stepReq) {
		t.Fatal("an approval outlived the provider's turn-off")
	}
}

func TestTheApprovalsAreFewAndTheOldestGoes(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	for i := 0; i < maxStepUps+3; i++ {
		r.g.oidc.holdStepUp(bare("GET", "/", sess), "req_"+strings.Repeat("x", 8)+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	r.g.oidc.mu.Lock()
	n := len(r.g.oidc.steps)
	r.g.oidc.mu.Unlock()
	if n != maxStepUps {
		t.Fatalf("%d approvals held, want %d: the cap, and the newest ones kept", n, maxStepUps)
	}
	if !r.ok(sess, "req_"+strings.Repeat("x", 8)+string(rune('a'+(maxStepUps+2)%26))+string(rune('a'+(maxStepUps+2)/26))) {
		t.Fatal("the newest approval was dropped")
	}
}

func TestWithTheProxyLoginTheStepUpRouteDoesNotExist(t *testing.T) {
	g, _, _ := newGate(t) // console.login=proxy: no provider, no login routes
	a := serve(g, bare("GET", loginStepUp+"?request="+stepReq))
	b := serve(g, bare("GET", loginPrefix+"nothing"))
	if a.Code != b.Code || a.Body.String() != b.Body.String() || g.StepUpOK(bare("GET", "/"), stepReq) {
		t.Fatalf("%d %q vs %d %q", a.Code, a.Body.String(), b.Code, b.Body.String())
	}
}

func TestALogoutEndsWhatTheSessionHeld(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	r.g.oidc.mu.Lock()
	held := len(r.g.oidc.steps)
	r.g.oidc.mu.Unlock()
	if held != 1 {
		t.Fatalf("%d held", held)
	}
	if w := serve(r.g, bare("GET", loginLogout, sess)); w.Code != http.StatusFound {
		t.Fatalf("logout %d", w.Code)
	}
	r.g.oidc.mu.Lock()
	held = len(r.g.oidc.steps)
	r.g.oidc.mu.Unlock()
	if held != 0 || r.ok(sess, stepReq) {
		t.Fatalf("a logout left %d approvals", held)
	}
}

// a sign-in is not changed: its login asks for no fresh login and an old auth_time does not refuse it
func TestASignInStillAsksForNoFreshLoginAndAnOldAuthTimeDoesNotRefuseIt(t *testing.T) {
	r := newL2Rig(t, "both", oidctest.Knobs{StaleAuthTime: true})
	r.turnOn(t)
	_ = r.login(t)
	asks := r.p.Authorizations()
	if q := asks[len(asks)-1]; q.Get("prompt") != "" || q.Get("max_age") != "" {
		t.Fatalf("a sign-in asked for a fresh login: %v", q)
	}
}

func TestTheRecordSaysWhatL3BuiltAndWhatItDoesNot(t *testing.T) {
	s := readLoginRecord(t)
	i := strings.Index(s, "## 13. Slice L3 as built")
	if i < 0 {
		t.Fatal("no section 13")
	}
	for _, w := range []string{"/login/oidc/stepup", "`prompt=login` and `max_age=0`", "`stepup_stale`", "`stepup_identity`", "`stepup_session`", "single use", "`freshLogin`", "keeps the pairing code", "StepUpOK",
		"not built here", "DESIGN-QUESTION", "does not exist", "ahead of now", "ten minutes"} {
		if !strings.Contains(s[i:], w) {
			t.Errorf("section 13 does not say %q", w)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}

// the subject must still be an identity of the list when the step-up comes back (a gate without a state file: the list is the option's)
func TestAStepUpOfASubjectNoLongerOnTheListHoldsNothing(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	sess := r.login(t)
	rr := &stepRig{&l2Rig{oidcRig: r}}
	r.g.oidc.o.Identities = nil
	if _, cb := rr.walk(t, stepReq, sess); cb == nil || cb.Code != http.StatusForbidden || !r.jr.has("refused", "stepup_identity") || rr.ok(sess, stepReq) {
		t.Fatalf("%+v", cb)
	}
}

func TestAnExpiredApprovalDoesNotTakeTheRoomOfANewOne(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	for i := 0; i < maxStepUps; i++ {
		r.g.oidc.holdStepUp(bare("GET", "/", sess), "req_old_"+strings.Repeat("x", i%30)+string(rune('a'+i/30)))
	}
	r.advance(11 * time.Minute)
	sess = r.login(t) // the session of the first login has expired too: a new one
	r.g.oidc.holdStepUp(bare("GET", "/", sess), stepReq)
	r.g.oidc.mu.Lock()
	n := len(r.g.oidc.steps)
	r.g.oidc.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d approvals held, the expired ones must be gone", n)
	}
}

// FIX-2280 (P2-1 of #2273): a session and what it holds belong to ONE turn-on of the provider; off and on again, or a reset and on again, is another one

func TestASessionAndItsApprovalDoNotComeBackWhenTheProviderIsTurnedOffAndOnAgain(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	if err := r.st.Off("both", r.state.settings()); err != nil {
		t.Fatal(err)
	}
	if r.ok(sess, stepReq) { // off: nothing is good (and the ask spends it, so the next one cannot tell)
		t.Fatal("an approval was good while the provider was off")
	}
	if _, cb := r.walk(t, stepReq, sess); cb != nil {
		t.Fatalf("a step-up started while the provider was off: %+v", cb)
	}
	if err := r.st.On(r.state.settings()); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.g.oidc.session(bare("GET", "/", sess)); ok {
		t.Fatal("a session of the earlier turn-on is a session again")
	}
	if w := serve(r.g, bare("GET", loginStepUp+"?request="+stepReq, sess)); w.Code == http.StatusFound {
		t.Fatal("a session of the earlier turn-on started a step-up")
	}
}

func TestAnApprovalHeldBeforeTheOffIsNotGoodAfterTheOn(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	if err := r.st.Off("both", r.state.settings()); err != nil {
		t.Fatal(err)
	}
	if err := r.st.On(r.state.settings()); err != nil {
		t.Fatal(err)
	}
	if r.ok(sess, stepReq) {
		t.Fatal("an approval came back with the turn-on")
	}
}

func TestASessionAndItsApprovalDoNotComeBackAfterAResetAndANewTurnOn(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	if err := r.st.Reset(); err != nil {
		t.Fatal(err)
	}
	r.turnOn(t)
	if r.ok(sess, stepReq) {
		t.Fatal("an approval came back after a reset and a turn-on")
	}
	if _, ok := r.g.oidc.session(bare("GET", "/", sess)); ok {
		t.Fatal("a session came back after a reset and a turn-on")
	}
	if fresh := r.login(t); !r.g.oidc.sessionGood(fresh) { // a login of this turn-on works
		t.Fatal("a new sign-in does not work")
	}
}

func TestATurnOnThatChangesNothingKeepsTheSessionsAndASecondTestWhileOnToo(t *testing.T) {
	r, sess := newStepRig(t, oidctest.Knobs{})
	if err := r.st.On(r.state.settings()); err != nil { // already on: no new turn-on
		t.Fatal(err)
	}
	if w := r.test(t); w.Code != http.StatusOK { // a test while on refreshes the time and keeps the state
		t.Fatalf("%d", w.Code)
	}
	if !r.g.oidc.sessionGood(sess) {
		t.Fatal("a session ended without a turn-off")
	}
}

func TestTheEpochIsNewAtEveryTurnOnAndGoneAtAResetAndAtAChange(t *testing.T) {
	r, _ := newStepRig(t, oidctest.Knobs{})
	e1 := r.readEpoch(t)
	if len(e1) != 32 {
		t.Fatalf("epoch %q", e1)
	}
	_ = r.st.On(r.state.settings())
	if r.readEpoch(t) != e1 {
		t.Fatal("a turn-on of a provider that is on changed the epoch")
	}
	_ = r.st.Off("both", r.state.settings())
	if r.readEpoch(t) != e1 {
		t.Fatal("a turn-off changed the epoch (the sessions are hidden by the state anyway)")
	}
	_ = r.st.On(r.state.settings())
	if e2 := r.readEpoch(t); len(e2) != 32 || e2 == e1 {
		t.Fatalf("a new turn-on kept the epoch %q", e2)
	}
	_ = r.st.Reset()
	if r.readEpoch(t) != "" {
		t.Fatal("a reset kept the epoch")
	}
}

func (r *stepRig) readEpoch(t *testing.T) string {
	t.Helper()
	rec, err := r.st.Read()
	if err != nil {
		t.Fatal(err)
	}
	return rec.Epoch
}

// the cheap P3 of #2271 and #2273

func TestASessionMadeWithoutASubRefusesTheStepUp(t *testing.T) { // P3-1 of #2271
	r, _ := newStepRig(t, oidctest.Knobs{})
	cookie := &http.Cookie{Name: sessionCookie, Value: strings.Repeat("s", 43)}
	r.g.oidc.putSessionForTest(cookie.Value, oidcSession{operator: "maintainer", epoch: r.g.oidc.epoch(), expires: r.now().Add(time.Hour)})
	if _, cb := r.walk(t, stepReq, cookie); cb == nil || cb.Code != http.StatusForbidden || !r.jr.has("refused", "stepup_identity") || r.ok(cookie, stepReq) {
		t.Fatalf("%+v", cb)
	}
}

func TestTheStepUpRouteTakesOnlyANavigationOfTheSameOrigin(t *testing.T) { // P3-3 of #2271: `none` (the address bar, a native app) is refused; no header at all is still taken
	r, sess := newStepRig(t, oidctest.Knobs{})
	for _, v := range []string{"none", "cross-site", "same-site", ""} {
		q := bare("GET", loginStepUp+"?request="+stepReq, sess)
		if v != "" {
			q.Header.Set("Sec-Fetch-Site", v)
		}
		if w := serve(r.g, q); (w.Code == http.StatusFound) != (v == "") {
			t.Errorf("Sec-Fetch-Site %q: %d", v, w.Code)
		}
	}
	q := bare("GET", loginStepUp+"?request="+stepReq, sess)
	q.Header.Set("Sec-Fetch-Site", "same-origin")
	if w := serve(r.g, q); w.Code != http.StatusFound {
		t.Errorf("same-origin: %d", w.Code)
	}
}

func TestAProviderThatIgnoresPromptAndGivesALoginOf50SecondsAgoHoldsNothing(t *testing.T) { // P3-1 of #2273: the login must be after the step-up began
	r, sess := newStepRig(t, oidctest.Knobs{IgnorePrompt: true, IgnoreMaxAge: true})
	r.advance(50 * time.Second)
	if _, cb := r.walk(t, stepReq, sess); cb == nil || cb.Code != http.StatusForbidden || !r.jr.has("refused", "stepup_stale") || r.ok(sess, stepReq) {
		t.Fatalf("a login from before the step-up began was taken: %+v", cb)
	}
}

func TestOneSessionHoldsFewApprovalsAndCannotPushAnotherOnesOut(t *testing.T) { // P3-3 of #2273
	r, sess := newStepRig(t, oidctest.Knobs{})
	other := r.login(t)
	r.g.oidc.holdStepUp(bare("GET", "/", other), "req_other_01")
	for i := 0; i < maxStepUpsPerSession+3; i++ {
		r.advance(time.Second)
		r.g.oidc.holdStepUp(bare("GET", "/", sess), "req_mine_"+string(rune('a'+i)))
	}
	if !r.ok(other, "req_other_01") {
		t.Fatal("another session's approval was pushed out")
	}
	n := 0
	for i := 0; i < maxStepUpsPerSession+3; i++ {
		if r.ok(sess, "req_mine_"+string(rune('a'+i))) {
			n++
			if i < 3 {
				t.Errorf("an old approval (%d) is still held", i)
			}
		}
	}
	if n != maxStepUpsPerSession {
		t.Fatalf("%d held, want %d", n, maxStepUpsPerSession)
	}
}

func TestTheRecordSaysWhatTheApproveMustDoAndWhatIsNotBuilt(t *testing.T) { // P3-2, P3-4, P3-5 of #2271 and P3-2, P3-4, P3-5 of #2273
	s := readLoginRecord(t)
	i := strings.Index(s, "Slice L3 as built")
	if i < 0 {
		t.Fatal("no L3 section")
	}
	for _, w := range []string{"the Approve must", "from its own page", "in the same request", "unpredictable", "a turn-off and a new turn-on", "epoch", "not when they approve", "the second provider", "per session"} {
		if !strings.Contains(s[i:], w) {
			t.Errorf("the L3 section does not say %q", w)
		}
	}
}
