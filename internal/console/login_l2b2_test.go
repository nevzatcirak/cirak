package console

import (
	"encoding/json"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-L2b-2 (task #2232, D161): the four login templates on console.login_socket, the proof of `on` and `link`, and the link flow (a fresh login, one more subject).

const codeOK = "0123456789abcdef0123"

type loginSockRig struct {
	*l2Rig
	sock *fakeProjects
	acts []ProjectAudit
}

func newLoginSockRig(t *testing.T, mode string, k oidctest.Knobs) *loginSockRig {
	t.Helper()
	r := &loginSockRig{l2Rig: newL2Rig(t, mode, k), sock: &fakeProjects{status: 200, body: `{"ticket":"` + strings.Repeat("ab", 16) + `","extra":"x","secret":"leak"}`}}
	r.g.logRT = r.sock // the rig's own gate (it holds the sessions of the login) gets the login socket
	r.g.projectAudit = func(a ProjectAudit) { r.acts = append(r.acts, a) }
	return r
}

func TestTheFourLoginTemplatesAreExactlyTheLoginSocketsAndNoOtherSocketGetsThem(t *testing.T) {
	var got []string
	for _, p := range WriteTemplates() {
		if strings.HasPrefix(p, "/login/") {
			got = append(got, p)
		}
	}
	if strings.Join(got, ",") != "/login/test,/login/on,/login/off,/login/link,/login/link/confirm,/login/unlink/{id},/login/settings" || len(WriteTemplates()) != 34 { // SETTINGS-S5 (#2941) made it 34, ARCHIVE-POLICY 33, PROJECT-KEY 32, PROJECT-REMOVE 31, ARCHIVE-DELETE (#2723) 30;  // /login/settings made it 26, AGENT-ARCHIVE 27, MRG-2 28, CLONE-KEY 29
		t.Fatalf("%v (%d templates)", got, len(WriteTemplates()))
	}
	// without console.login_socket a login POST does not exist
	g, up, _ := newGate(t, func(o *Options) { o.ProjectsTransport = &fakeProjects{} })
	w := serve(g, wreq("/login/test", `{}`))
	if w.Code != http.StatusNotFound || up.count() != 0 {
		t.Fatalf("%d", w.Code)
	}
}

func TestALoginWriteGoesOnlyToTheLoginSocketWithAFixedBodyAndTheAnswerIsRebuilt(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	w := serve(r.g, wreq("/login/test", `{}`))
	if w.Code != 200 || w.Body.String() != `{"ticket":"`+strings.Repeat("ab", 16)+`"}` {
		t.Fatalf("%d %q (only the ticket may pass)", w.Code, w.Body.String())
	}
	if len(r.sock.calls) != 1 || r.sock.calls[0].URL.Path != "/login/test" || r.sock.bodies[0] != `{}` || r.sock.calls[0].Header.Get(HeaderOperator) == "" {
		t.Fatalf("%+v %q", r.sock.calls, r.sock.bodies)
	}
	for _, c := range r.sock.calls[0].Header {
		for _, v := range c {
			if strings.Contains(v, "secret") {
				t.Fatal("a client header reached the socket")
			}
		}
	}
	w = serve(r.g, wreq("/login/on", `{"code":"`+codeOK+`"}`))
	if w.Code != 200 || r.sock.bodies[1] != `{"code":"`+codeOK+`"}` {
		t.Fatalf("on: %d %q", w.Code, r.sock.bodies)
	}
	for _, a := range r.acts {
		if a.Event == "" || strings.Contains(a.Action+a.Reason+a.Code+a.Operator+a.Route, codeOK) {
			t.Fatalf("the code is in the audit: %+v", a)
		}
	}
	if len(r.acts) != 2 || r.acts[1].Event != "login_on" || r.acts[1].Action != "on" || r.acts[1].Outcome != "accepted" {
		t.Fatalf("%+v", r.acts)
	}
}

func TestAnOnAndALinkNeedTheShellCodeFromTheProxyPathAndAStepUpFromASession(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	for _, p := range []string{"/login/on", "/login/link"} {
		if w := serve(r.g, wreq(p, `{}`)); w.Code != 403 {
			t.Errorf("%s with no code: %d", p, w.Code)
		}
	}
	for _, p := range []string{"/login/test", "/login/off"} {
		if w := serve(r.g, wreq(p, `{"code":"`+codeOK+`"}`)); w.Code != 403 {
			t.Errorf("%s with a code it does not take: %d", p, w.Code)
		}
	}
	if len(r.sock.calls) != 0 {
		t.Fatalf("a refusal reached the socket: %d", len(r.sock.calls))
	}
	// a session of the gate's own login: on and link are refused with `stepup`, test and off pass
	r.turnOn(t)
	sess := r.l2Rig.login(t)
	for _, p := range []string{"/login/on", "/login/link"} {
		w := serve(r.g, wreq(p, `{"code":"`+codeOK+`"}`, func(q *http.Request) {
			q.Header.Del(HeaderGate)
			q.Header.Del(HeaderUser)
			q.Header.Del(HeaderEmail)
			q.AddCookie(sess)
		}))
		if w.Code != 403 {
			t.Errorf("%s from a session: %d", p, w.Code)
		}
	}
	if len(r.sock.calls) != 0 {
		t.Fatalf("a session's on or link reached the socket")
	}
	w := serve(r.g, wreq("/login/test", `{}`, func(q *http.Request) {
		q.Header.Del(HeaderGate)
		q.Header.Del(HeaderUser)
		q.Header.Del(HeaderEmail)
		q.AddCookie(sess)
	}))
	if w.Code != 200 || len(r.sock.calls) != 1 {
		t.Fatalf("a session may start a test: %d", w.Code)
	}
}

func TestLoginWriteBodiesAreStrictAndEveryRefusalNeverTouchesTheSocket(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	bad := map[string]string{
		"unknown field":   `{"x":1}`,
		"upper-case code": `{"code":"` + strings.ToUpper("abcdefabcdefabcdefab") + `"}`,
		"short code":      `{"code":"abc"}`,
		"escaped key":     `{"cod\u0065":"` + codeOK + `"}`,
		"duplicate":       `{"code":"` + codeOK + `","code":"` + codeOK + `"}`,
		"trailing":        `{} {}`,
		"array":           `[]`,
		"null code":       `{"code":null}`,
		"empty":           ``,
	}
	bad["null"] = `null`
	bad["a case variant beside the key"] = `{"code":"` + codeOK + `","Code":"` + codeOK + `"}`
	bad["a case variant alone"] = `{"CODE":"` + codeOK + `"}`
	bad["an escaped value"] = `{"code":"\u0030123456789abcdef0123"}`
	for name, b := range bad {
		if w := serve(r.g, wreq("/login/on", b)); w.Code != 400 && w.Code != 403 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for name, q := range map[string]*http.Request{
		"no header":     wreq("/login/test", `{}`, without("X-Cirak-Console-Action")),
		"no origin":     wreq("/login/test", `{}`, without("Origin")),
		"cross site":    wreq("/login/test", `{}`, with("Sec-Fetch-Site", "cross-site")),
		"form":          wreq("/login/test", `{}`, with("Content-Type", "application/x-www-form-urlencoded")),
		"query":         wreq("/login/test?a=1", `{}`),
		"no secret":     wreq("/login/test", `{}`, without(HeaderGate)),
		"another path":  wreq("/login/reset", `{}`),
		"a trailing /":  wreq("/login/test/", `{}`),
		"a dot segment": wreq("/login/../login/test", `{}`),
		"PUT":           wreq("/login/test", `{}`, func(r *http.Request) { r.Method = "PUT" }),
	} {
		if w := serve(r.g, q); w.Code < 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if len(r.sock.calls) != 0 {
		t.Fatalf("%d refusals reached the socket", len(r.sock.calls))
	}
}

func TestARefusedLoginWriteGivesOnlyTheClosedWords(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.sock.status, r.sock.body = 409, `{"error_code":"CONFLICT","reason":"login_last_way_in","detail":"/etc/passwd"}`
	w := serve(r.g, wreq("/login/off", `{}`))
	var o map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if w.Code != 409 || len(o) != 2 || o["reason"] != "login_last_way_in" || o["error_code"] != "CONFLICT" {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(r.acts) != 1 || r.acts[0].Outcome != "refused" || r.acts[0].Reason != "login_last_way_in" {
		t.Fatalf("%+v", r.acts)
	}
}

// the link flow (FIX-2234: a link is never a bearer)

const confirmP = "/login/link/confirm"

// asSession turns a write request into one of a session of the gate's own login.
func asSession(c *http.Cookie, extra ...*http.Cookie) func(*http.Request) {
	return func(q *http.Request) {
		q.Header.Del(HeaderGate)
		q.Header.Del(HeaderUser)
		q.Header.Del(HeaderEmail)
		q.AddCookie(c)
		for _, e := range extra {
			q.AddCookie(e)
		}
	}
}

func withCookie(c *http.Cookie) func(*http.Request) { return func(q *http.Request) { q.AddCookie(c) } }

// startLink does what the page does: a shell code, POST /login/link, and the answer's cookie. The fake socket answers with a ticket the store really made.
func (r *loginSockRig) startLink(t *testing.T, mods ...func(*http.Request)) (ticket string, bind *http.Cookie) {
	t.Helper()
	code, _ := r.st.NewCode()
	tk, err := r.st.NewLinkTicket(code, "both", r.state.Provider.Subs())
	if err != nil {
		t.Fatal(err)
	}
	r.sock.status, r.sock.body = 200, `{"ticket":"`+tk+`"}`
	w := serve(r.g, wreq("/login/link", `{"code":"`+code+`"}`, mods...))
	if w.Code != 200 {
		t.Fatalf("POST /login/link: %d %q", w.Code, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == linkCookie {
			bind = c
		}
	}
	if bind == nil || !bind.Secure || !bind.HttpOnly || !strings.HasPrefix(bind.Name, "__Host-") || bind.MaxAge <= 0 || strings.Contains(w.Body.String(), bind.Value) {
		t.Fatalf("the link cookie: %+v", bind)
	}
	return tk, bind
}

// walk is the browser's part: the link route with the ticket (and the cookies it holds), the provider, and the callback; it returns the callback's answer.
func (r *loginSockRig) walkLink(t *testing.T, tk string, route []*http.Cookie, callback []*http.Cookie) (*httptest.ResponseRecorder, *httptest.ResponseRecorder) {
	t.Helper()
	w := serve(r.g, bare("GET", loginLink+"?ticket="+tk, route...))
	if w.Code != http.StatusFound {
		return w, nil
	}
	st := cookieOf(w, stateCookie)
	res, err := r.drv.Authorize(t.Context(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("the provider's part: %v", err)
	}
	return w, serve(r.g, bare("GET", res.Redirect.RequestURI(), append([]*http.Cookie{st}, callback...)...))
}

func (r *loginSockRig) linked(t *testing.T) []string {
	rec, _ := r.st.Read()
	return rec.Linked
}

func TestALinkIsPendingAfterTheFreshLoginAndTheSamePersonConfirmsIt(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.turnOn(t)
	r.p.SetSub("user-2")
	tk, bind := r.startLink(t)
	_, cb := r.walkLink(t, tk, []*http.Cookie{bind}, []*http.Cookie{bind})
	if cb == nil || cb.Code != 200 || cookieOf(cb, sessionCookie) != nil || !strings.Contains(cb.Body.String(), "Nothing is linked yet") || !r.jr.has("link_pending", "") {
		t.Fatalf("the callback: %+v", cb)
	}
	asks := r.p.Authorizations()
	if q := asks[len(asks)-1]; q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Fatalf("the link must ask for a fresh login: %v", q)
	}
	if len(r.linked(t)) != 0 || !r.state.SignIn() {
		t.Fatalf("a login alone changed the identities or the state: %v", r.linked(t))
	}
	w := serve(r.g, wreq(confirmP, `{}`, withCookie(bind)))
	if w.Code != 200 || w.Body.String() != "{}" {
		t.Fatalf("confirm: %d %q", w.Code, w.Body.String())
	}
	if got := r.linked(t); len(got) != 1 || got[0] != "user-2" {
		t.Fatalf("%v", got)
	}
	if rec, _ := r.st.Read(); rec.State != "draft" || r.state.SignIn() {
		t.Fatalf("the provider must be draft after a link: %+v", rec)
	}
	if w := serve(r.g, wreq(confirmP, `{}`, withCookie(bind))); w.Code != 409 {
		t.Fatalf("a second confirm: %d", w.Code)
	}
	// the audit line has the hash of the subject, never the subject
	b, _ := os.ReadFile(r.st.Path + ".audit")
	if h := loginstate.SubHash(r.state.Provider.Issuer, "user-2"); !strings.Contains(string(b), `"action":"linked"`) || !strings.Contains(string(b), h) || strings.Contains(string(b), "user-2") {
		t.Fatalf("audit: %s", b)
	}
}

func TestALeakedLinkTicketLinksNobody(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.p.SetSub("stranger")
	tk, bind := r.startLink(t)
	// the URL alone (a proxy log, the history): no cookie, no way in, and the ticket is NOT spent by the attempt
	if w, _ := r.walkLink(t, tk, nil, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the ticket without the browser: %d", w.Code)
	}
	// another browser that holds a cookie of its own (another operator's pending link)
	otherBind, _ := r.g.oidc.newPending("other-op", strings.Repeat("c", 32))
	other := &http.Cookie{Name: linkCookie, Value: otherBind}
	if w, _ := r.walkLink(t, tk, []*http.Cookie{other}, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the ticket with another operator's cookie: %d", w.Code)
	}
	// the right browser starts, but the stranger finishes the login elsewhere: no link cookie at the callback
	_, cb := r.walkLink(t, tk, []*http.Cookie{bind}, nil)
	if cb == nil || cb.Code != 403 {
		t.Fatalf("a login finished without the browser's cookie: %+v", cb)
	}
	if w := serve(r.g, wreq(confirmP, `{}`, withCookie(bind))); w.Code != 409 {
		t.Fatalf("confirm after a refused login: %d", w.Code)
	}
	if len(r.linked(t)) != 0 {
		t.Fatalf("a stranger was linked: %v", r.linked(t))
	}
}

func TestAConfirmByAnotherOperatorOrBrowserOrAfterTenMinutesAddsNothing(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.turnOn(t)
	r.p.SetSub("user-2")
	tk, bind := r.startLink(t)
	if _, cb := r.walkLink(t, tk, []*http.Cookie{bind}, []*http.Cookie{bind}); cb == nil || cb.Code != 200 {
		t.Fatalf("%+v", cb)
	}
	// the same cookie, but another operator (a session of the gate's login is "maintainer", the proxy path is the decoy)
	r.p.SetSub(rigSub)
	sess := r.l2Rig.login(t)
	if w := serve(r.g, wreq(confirmP, `{}`, asSession(sess, bind))); w.Code != 409 {
		t.Fatalf("another operator's confirm: %d", w.Code)
	}
	if w := serve(r.g, wreq(confirmP, `{}`)); w.Code != 409 { // right operator, wrong browser (no cookie)
		t.Fatalf("a confirm without the browser: %d", w.Code)
	}
	if w := serve(r.g, wreq(confirmP, `{}`, withCookie(&http.Cookie{Name: linkCookie, Value: strings.Repeat("a", 43)}))); w.Code != 409 {
		t.Fatalf("a confirm with a guessed cookie: %d", w.Code)
	}
	if w := serve(r.g, wreq(confirmP, `{"x":1}`, withCookie(bind))); w.Code != 400 {
		t.Fatalf("a confirm with a body: %d", w.Code)
	}
	r.advance(pendingLinkTTL + time.Second)
	if w := serve(r.g, wreq(confirmP, `{}`, withCookie(bind))); w.Code != 409 {
		t.Fatalf("a confirm after ten minutes: %d", w.Code)
	}
	if len(r.linked(t)) != 0 {
		t.Fatalf("%v", r.linked(t))
	}
}

func TestOnePendingLinkPerOperatorAndTheNewerReplacesTheOlder(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.p.SetSub("user-2")
	tk1, bind1 := r.startLink(t)
	tk2, bind2 := r.startLink(t)
	if n := len(r.g.oidc.pend); n != 1 {
		t.Fatalf("%d pending links for one operator", n)
	}
	if w, _ := r.walkLink(t, tk1, []*http.Cookie{bind1}, nil); w.Code != http.StatusForbidden {
		t.Fatalf("the replaced pending link still opens: %d", w.Code)
	}
	if w, _ := r.walkLink(t, tk2, []*http.Cookie{bind2}, []*http.Cookie{bind2}); w.Code != http.StatusFound {
		t.Fatalf("the newer one: %d", w.Code)
	}
}

func TestALinkWithoutAFreshLoginIsRefusedAndNothingIsPending(t *testing.T) {
	for name, k := range map[string]oidctest.Knobs{"no auth_time": {NoAuthTime: true}, "a stale auth_time": {StaleAuthTime: true}, "a future auth_time": {FutureAuthTimeAtPrompt: true}} {
		r := newLoginSockRig(t, "both", k)
		r.p.SetSub("user-2")
		tk, bind := r.startLink(t)
		_, cb := r.walkLink(t, tk, []*http.Cookie{bind}, []*http.Cookie{bind})
		if cb == nil || cb.Code == 200 {
			t.Errorf("%s: a stale login passed: %+v", name, cb)
		}
		if w := serve(r.g, wreq(confirmP, `{}`, withCookie(bind))); w.Code != 409 || len(r.linked(t)) != 0 {
			t.Errorf("%s: confirm %d linked %v", name, w.Code, r.linked(t))
		}
	}
}

func TestALinkTicketIsOnlyForTheLinkRouteAndATestTicketIsOnlyForTheTestRoute(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	lt, bind := r.startLink(t)
	if w := serve(r.g, bare("GET", loginTest+"?ticket="+lt, bind)); w.Code != http.StatusForbidden {
		t.Fatalf("a link ticket on the test route: %d", w.Code)
	}
	tt, _ := r.st.NewTicket()
	if w := serve(r.g, bare("GET", loginLink+"?ticket="+tt, bind)); w.Code != http.StatusForbidden {
		t.Fatalf("a test ticket on the link route: %d", w.Code)
	}
	if w := serve(r.g, bare("GET", loginLink, bind)); w.Code != http.StatusForbidden {
		t.Fatalf("no ticket: %d", w.Code)
	}
	// a test ticket made meanwhile does not cancel the link ticket (a slot each)
	if w, _ := r.walkLink(t, lt, []*http.Cookie{bind}, nil); w.Code != http.StatusFound {
		t.Fatalf("the link ticket after a test ticket was made: %d", w.Code)
	}
	if !r.jr.has("refused", reasonTicket) {
		t.Fatal("no closed reason")
	}
}

func TestALinkOfAKnownSubjectOrUnderOidcHoldsNothing(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{}) // the configured subject again
	tk, bind := r.startLink(t)
	if _, cb := r.walkLink(t, tk, []*http.Cookie{bind}, []*http.Cookie{bind}); cb == nil || cb.Code == 200 {
		t.Fatalf("a known subject was held: %+v", cb)
	}
	o := newLoginSockRig(t, "oidc", oidctest.Knobs{}) // oidc: the provider must be on first, and a link would close the last way in
	o.turnOn(t)
	o.p.SetSub("user-2")
	code, _ := o.st.NewCode()
	tk, err := o.st.NewLinkTicket(code, "both", o.state.Provider.Subs()) // made as a `both` console would have
	if err != nil {
		t.Fatal(err)
	}
	bv, _ := o.g.oidc.newPending(testUser, tk) // the proxy path is closed under oidc while on, so the pending link is made as the page's POST would have
	bind2 := &http.Cookie{Name: linkCookie, Value: bv}
	_ = code
	if _, cb := o.walkLink(t, tk, []*http.Cookie{bind2}, []*http.Cookie{bind2}); cb == nil || cb.Code == 200 {
		t.Fatalf("a link under oidc was held: %+v", cb)
	}
	if len(o.linked(t)) != 0 || !o.state.SignIn() {
		t.Fatal("the state changed")
	}
}

func TestCheckWayInCountsTheLinkedIdentitiesOfTheStateFile(t *testing.T) {
	l := newL2Rig(t, "oidc", oidctest.Knobs{})
	l.turnOn(t) // on for the configured identity
	c := Config{Login: "oidc", Providers: []config.ConsoleLoginProvider{l.state.Provider}, LoginStateFile: l.st.Path, Hosts: []string{testHost}}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
		t.Fatalf("on with the configured identity: %v", err)
	}
	// a link by another process (Link is refused under oidc, so the record is written as a `both` console would have) returns the provider to draft: oidc no longer has a way in
	if err := l.st.Link("both", l.state.Provider.Subs(), "user-2"); err != nil {
		t.Fatal(err)
	}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil {
		t.Fatal("a provider made draft by a link still counts as a way in")
	}
	if l.state.ProxyClosed() {
		t.Fatal("the proxy path is closed while the provider is draft")
	}
	// tested and on again for the settings WITH the linked identity: oidc has its way in again, and only the effective identities make it so
	rec, _ := l.st.Read()
	eff := l.state.settingsOf(rec)
	if err := l.st.Test(eff, "user-2"); err != nil {
		t.Fatal(err)
	}
	if err := l.st.On(eff); err != nil {
		t.Fatal(err)
	}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
		t.Fatalf("on for the settings with the linked identity: %v", err)
	}
}

func TestTheLinkRouteAsksForExactlyOneGoodCookieAndAReplayDoesNotKillThePendingLink(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.p.SetSub("user-2")
	tk, bind := r.startLink(t)
	two := []*http.Cookie{bind, bind}
	if w := serve(r.g, bare("GET", loginLink+"?ticket="+tk, two...)); w.Code != http.StatusForbidden {
		t.Fatalf("two link cookies: %d", w.Code)
	}
	if w := serve(r.g, bare("GET", loginLink+"?ticket="+tk, &http.Cookie{Name: linkCookie, Value: "short"})); w.Code != http.StatusForbidden {
		t.Fatalf("a short cookie: %d", w.Code)
	}
	w := serve(r.g, bare("GET", loginLink+"?ticket="+tk, bind))
	if w.Code != http.StatusFound {
		t.Fatalf("the right browser: %d", w.Code)
	}
	st := cookieOf(w, stateCookie)
	res, err := r.drv.Authorize(t.Context(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatal(err)
	}
	// somebody replays the URL in the same browser meanwhile: refused, and the pending link of the first start stands
	if w := serve(r.g, bare("GET", loginLink+"?ticket="+tk, bind)); w.Code != http.StatusForbidden {
		t.Fatalf("a replay: %d", w.Code)
	}
	if cb := serve(r.g, bare("GET", res.Redirect.RequestURI(), st, bind)); cb.Code != 200 {
		t.Fatalf("the first login could not finish after a replay: %d", cb.Code)
	}
}

func TestANullBodyIsNotAnEmptyObject(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	if w := serve(r.g, wreq("/login/test", `null`)); w.Code != 400 {
		t.Fatalf("%d", w.Code)
	}
	if len(r.sock.calls) != 0 {
		t.Fatal("reached the socket")
	}
}

// LOGIN-L2b-page: /login/unlink/{id} names one linked sign-in by its twelve-hex fingerprint in the PATH; the body is `{}`, there is no proof, and only the login socket is called.
func TestUnlinkGoesToTheLoginSocketWithTheFingerprintInThePathAndAnEmptyBody(t *testing.T) {
	r := newLoginSockRig(t, "both", oidctest.Knobs{})
	r.sock.body = `{"linked":["0123456789ab","not a hash"],"junk":"x"}`
	w := serve(r.g, wreq("/login/unlink/0123456789ab", `{}`))
	if w.Code != 200 || w.Body.String() != `{"linked":["0123456789ab"]}` {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(r.sock.calls) != 1 || r.sock.calls[0].URL.Path != "/login/unlink/0123456789ab" || r.sock.bodies[0] != `{}` || r.sock.calls[0].Method != "POST" || r.sock.calls[0].URL.RawQuery != "" {
		t.Fatalf("%+v %q", r.sock.calls, r.sock.bodies)
	}
	// a session of the gate's own login may unlink (it only closes a way in, like off)
	r.turnOn(t)
	r.p.SetSub(rigSub)
	sess := r.l2Rig.login(t)
	if w := serve(r.g, wreq("/login/unlink/0123456789ab", `{}`, asSession(sess))); w.Code != 200 {
		t.Errorf("a session's unlink: %d", w.Code)
	}
	n := len(r.sock.calls)
	// everything else does not reach the socket: a code, another body, a short or upper-case or longer id, a query, a trailing slash, GET
	for name, q := range map[string]*http.Request{
		"a code":      wreq("/login/unlink/0123456789ab", `{"code":"`+codeOK+`"}`),
		"a body":      wreq("/login/unlink/0123456789ab", `{"id":"x"}`),
		"short":       wreq("/login/unlink/0123456789a", `{}`),
		"upper":       wreq("/login/unlink/0123456789AB", `{}`),
		"long":        wreq("/login/unlink/0123456789abc", `{}`),
		"slash":       wreq("/login/unlink/0123456789ab/", `{}`),
		"a query":     wreq("/login/unlink/0123456789ab?x=1", `{}`),
		"no id":       wreq("/login/unlink", `{}`),
		"escaped":     wreq("/login/unlink/0123456789%61b", `{}`),
		"no operator": wreq("/login/unlink/0123456789ab", `{}`, func(q *http.Request) { q.Header.Del(HeaderGate) }),
	} {
		if w := serve(r.g, q); w.Code == 200 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if len(r.sock.calls) != n {
		t.Errorf("a refused unlink reached the socket: %d calls", len(r.sock.calls)-n)
	}
	if w := serve(r.g, bare("GET", "/login/unlink/0123456789ab")); w.Code == 200 {
		t.Error("a GET of the unlink template")
	}
}
