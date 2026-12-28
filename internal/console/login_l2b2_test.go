package console

import (
	"encoding/json"
	"github.com/nevzatcirak/cirak/internal/config"
	"net/http"
	"os"
	"strings"
	"testing"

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
	if strings.Join(got, ",") != "/login/test,/login/on,/login/off,/login/link" || len(WriteTemplates()) != 23 {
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

// the link flow

func (l *l2Rig) linkTicket(t *testing.T) string {
	t.Helper()
	code, _ := l.st.NewCode()
	tk, err := l.st.NewLinkTicket(code)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (l *l2Rig) walkLink(t *testing.T, tk string) (*http.Request, int) {
	t.Helper()
	w := serve(l.g, bare("GET", loginLink+"?ticket="+tk))
	if w.Code != http.StatusFound {
		return nil, w.Code
	}
	st := cookieOf(w, stateCookie)
	res, err := l.drv.Authorize(t.Context(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("the provider's part: %v", err)
	}
	return bare("GET", res.Redirect.RequestURI(), st), 0
}

func TestALinkIsAFreshLoginWhoseSubjectIsAddedAndTheProviderIsDraftAfterIt(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.turnOn(t)
	l.p.SetSub("user-2")
	tk := l.linkTicket(t)
	cb, code := l.walkLink(t, tk)
	if cb == nil {
		t.Fatalf("the link route: %d", code)
	}
	asks := l.p.Authorizations()
	q := asks[len(asks)-1]
	if q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Fatalf("the link must ask for a fresh login: %v", q)
	}
	w := serve(l.g, cb)
	if w.Code != 200 || cookieOf(w, sessionCookie) != nil || !strings.Contains(w.Body.String(), "linked") || !l.jr.has("linked", "") {
		t.Fatalf("%d %q cookies %v", w.Code, w.Body.String(), w.Result().Cookies())
	}
	r, _ := l.st.Read()
	if len(r.Linked) != 1 || r.Linked[0] != "user-2" || r.State != "draft" {
		t.Fatalf("%+v", r)
	}
	if l.state.SignIn() {
		t.Fatal("a linked provider is on before its new test")
	}
	// the new identity is one of the provider's now: a test by user-2 passes, and then it signs in under its stranger's label
	if w := l.test(t); w.Code != 200 {
		t.Fatalf("a test as the new identity: %d %q", w.Code, w.Body.String())
	}
	if err := l.st.On(l.state.settingsOf(r)); err != nil {
		t.Fatal(err)
	}
	c := l.login(t)
	op, ok := l.g.oidc.session(&http.Request{Header: http.Header{"Cookie": {c.String()}}})
	if !ok || !strings.HasPrefix(op, "oidc-") {
		t.Fatalf("the linked identity's operator label: %q %v", op, ok)
	}
	if l.p.Authorizations() == nil {
		t.Fatal("no authorizations")
	}
}

func TestALinkWithoutAFreshLoginIsRefusedAndAddsNothing(t *testing.T) {
	for name, k := range map[string]oidctest.Knobs{"no auth_time": {NoAuthTime: true}, "a stale auth_time": {StaleAuthTime: true}, "a future auth_time": {FutureAuthTimeAtPrompt: true}} {
		l := newL2Rig(t, "both", k)
		l.p.SetSub("user-2")
		cb, code := l.walkLink(t, l.linkTicket(t))
		if cb == nil {
			t.Fatalf("%s: %d", name, code)
		}
		w := serve(l.g, cb)
		if w.Code == 200 {
			t.Errorf("%s: a stale login linked: %q", name, w.Body.String())
		}
		if r, _ := l.st.Read(); len(r.Linked) != 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestALinkTicketIsOnlyForTheLinkRouteAndATestTicketIsOnlyForTheTestRoute(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	lt := l.linkTicket(t)
	if w := serve(l.g, bare("GET", loginTest+"?ticket="+lt)); w.Code != http.StatusForbidden {
		t.Fatalf("a link ticket on the test route: %d", w.Code)
	}
	tt, _ := l.st.NewTicket()
	if w := serve(l.g, bare("GET", loginLink+"?ticket="+tt)); w.Code != http.StatusForbidden {
		t.Fatalf("a test ticket on the link route: %d", w.Code)
	}
	if w := serve(l.g, bare("GET", loginLink)); w.Code != http.StatusForbidden {
		t.Fatalf("no ticket: %d", w.Code)
	}
	if !l.jr.has("refused", reasonTicket) {
		t.Fatal("no closed reason")
	}
}

func TestALinkOfAKnownSubjectOrUnderOidcAddsNothing(t *testing.T) {
	// the configured subject again
	l := newL2Rig(t, "both", oidctest.Knobs{})
	cb, _ := l.walkLink(t, l.linkTicket(t))
	if w := serve(l.g, cb); w.Code == 200 {
		t.Fatalf("a known subject linked: %q", w.Body.String())
	}
	// under oidc: the provider must be on first; a link would return it to draft and close the last way in
	o := newL2Rig(t, "oidc", oidctest.Knobs{})
	o.turnOn(t)
	o.p.SetSub("user-2")
	cb, _ = o.walkLink(t, o.linkTicket(t))
	if w := serve(o.g, cb); w.Code == 200 {
		t.Fatalf("a link under oidc: %q", w.Body.String())
	}
	if r, _ := o.st.Read(); len(r.Linked) != 0 || !o.state.SignIn() {
		t.Fatalf("%+v", r)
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
