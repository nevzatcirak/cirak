package console

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-L2 (task #2193): the provider is `draft`, `tested` or `on`; people sign in only while it is on; a test is made through a route opened by one ticket a shell asked for; the reset
// ends everything at once; with console.login=oidc the proxy path is closed only while the provider is demonstrably on.

type l2Rig struct {
	*oidcRig
	st    *loginstate.Store
	state *LoginState
}

func newL2Rig(t *testing.T, mode string, k oidctest.Knobs, subs ...string) *l2Rig {
	t.Helper()
	l := &l2Rig{}
	if len(subs) == 0 {
		subs = []string{rigSub}
	}
	l.oidcRig = newOIDCRig(t, k, func(o *OIDCOptions) {
		var ids []config.ConsoleLoginIdentity
		for _, s := range subs {
			ids = append(ids, config.ConsoleLoginIdentity{Sub: s, Name: "maintainer"})
		}
		o.Identities = ids
		l.st = &loginstate.Store{Path: filepath.Join(t.TempDir(), "login-state.json")}
		l.state = &LoginState{Store: l.st, Provider: config.ConsoleLoginProvider{Issuer: o.Issuer, ClientID: o.ClientID, ClientSecretFile: "/etc/cirak/oidc.secret", Identities: ids}, Mode: mode, Host: testHost}
		o.State = l.state
	})
	l.st.Now = l.oidcRig.now
	return l
}

// test runs the whole test: a ticket, the test route, the provider's part, the callback.
func (l *l2Rig) test(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	tk, err := l.st.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	w := serve(l.g, bare("GET", loginTest+"?ticket="+tk))
	if w.Code != http.StatusFound {
		t.Fatalf("the test route: %d %q", w.Code, w.Body.String())
	}
	st := cookieOf(w, stateCookie)
	res, err := l.drv.Authorize(t.Context(), w.Header().Get("Location"))
	if err != nil || res.Redirect == nil {
		t.Fatalf("the provider's part: %v", err)
	}
	return l.callback(res.Redirect, st)
}

func (l *l2Rig) turnOn(t *testing.T) {
	t.Helper()
	if w := l.test(t); w.Code != http.StatusOK || cookieOf(w, sessionCookie) != nil {
		t.Fatalf("the test: %d %q (a test makes no session)", w.Code, w.Body.String())
	}
	if err := l.st.On(l.state.settings()); err != nil {
		t.Fatal(err)
	}
}

func TestADraftProviderLetsNobodySignInAndItsStartDoesNotExist(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	if w := serve(l.g, bare("GET", loginStart)); w.Code != http.StatusNotFound {
		t.Fatalf("start of a draft provider: %d", w.Code)
	}
	if !l.jr.has("refused", reasonOff) {
		t.Fatal("the refusal is not in the journal with its closed reason")
	}
	if l.ct.all.Load() != 0 {
		t.Fatalf("a draft provider made %d calls to the provider", l.ct.all.Load())
	}
}

func TestATestMakesItTestedNotOnAndOnNeedsTheTest(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	if err := l.st.On(l.state.settings()); err == nil {
		t.Fatal("on without a test")
	}
	w := l.test(t)
	if w.Code != http.StatusOK || cookieOf(w, sessionCookie) != nil || !l.jr.has("tested", "") {
		t.Fatalf("test callback: %d %q cookies %v", w.Code, w.Body.String(), w.Result().Cookies())
	}
	if l.state.SignIn() {
		t.Fatal("a test turned the provider on")
	}
	if w := serve(l.g, bare("GET", loginStart)); w.Code != http.StatusNotFound {
		t.Fatalf("a tested provider still lets nobody start: %d", w.Code)
	}
	if err := l.st.On(l.state.settings()); err != nil {
		t.Fatal(err)
	}
	l.login(t) // on: a person signs in
}

func TestTheTestRouteWantsExactlyOneGoodTicketAndSpendsItOnce(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	tk, _ := l.st.NewTicket()
	for name, target := range map[string]string{
		"no query":         loginTest,
		"empty ticket":     loginTest + "?ticket=",
		"a wrong ticket":   loginTest + "?ticket=" + strings.Repeat("0", 32),
		"another name":     loginTest + "?t=" + tk,
		"two tickets":      loginTest + "?ticket=" + tk + "&ticket=" + tk,
		"an extra param":   loginTest + "?ticket=" + tk + "&x=1",
		"an upper-case id": loginTest + "?ticket=" + strings.ToUpper(tk),
	} {
		if w := serve(l.g, bare("GET", target)); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := serve(l.g, bare("GET", loginTest+"?ticket="+tk)); w.Code != http.StatusFound {
		t.Fatalf("the good ticket after the bad ones: %d", w.Code)
	}
	if w := serve(l.g, bare("GET", loginTest+"?ticket="+tk)); w.Code != http.StatusForbidden {
		t.Fatalf("the ticket used twice: %d", w.Code)
	}
	if !l.jr.has("refused", reasonTicket) {
		t.Fatal("no closed reason in the journal")
	}
	for _, s := range l.seen {
		if strings.Contains(s, "rate") {
			t.Fatalf("a refusal of the test route counted into the budget: %v", l.seen)
		}
	}
	if w := serve(l.g, bare("POST", loginTest+"?ticket="+tk)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", w.Code)
	}
}

func TestATestThatNamesAStrangerIsRefusedAndRecordsNothing(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{}, "somebody-else") // the provider will say user-1
	w := l.test(t)
	if w.Code != http.StatusForbidden || !l.jr.has("refused", reasonIdentity) {
		t.Fatalf("a stranger's test: %d %q", w.Code, w.Body.String())
	}
	if r, _ := l.st.Read(); r.State != loginstate.Draft || r.TestedSub != "" {
		t.Fatalf("the file after a stranger's test: %+v", r)
	}
}

func TestTheTestRouteIsOffWithoutAState(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	if w := serve(r.g, bare("GET", loginTest+"?ticket="+strings.Repeat("a", 32))); w.Code != http.StatusForbidden {
		t.Fatalf("a gate with no state: %d", w.Code)
	}
}

func TestTheResetEndsEverySessionAtOnceAndTheStartDisappears(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.turnOn(t)
	ses := l.login(t)
	if w := serve(l.g, bare("GET", "/health", ses)); w.Code != http.StatusOK {
		t.Fatalf("the session before the reset: %d", w.Code)
	}
	if err := l.st.Reset(); err != nil {
		t.Fatal(err)
	}
	rq := bare("GET", "/health", ses)
	if w := serve(l.g, rq); w.Code == http.StatusOK {
		t.Fatalf("the session lives after the reset: %d", w.Code)
	}
	if w := serve(l.g, bare("GET", loginStart)); w.Code != http.StatusNotFound {
		t.Fatalf("start after the reset: %d", w.Code)
	}
	if w := serve(l.g, req("GET", "/health")); w.Code != http.StatusOK {
		t.Fatalf("the proxy path after the reset: %d", w.Code)
	}
}

func TestALoginThatBeganWhileOnIsRefusedIfTheProviderIsOffWhenItComesBack(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.turnOn(t)
	cb, st := l.walk(t)
	if err := l.st.Reset(); err != nil {
		t.Fatal(err)
	}
	w := l.callback(cb, st)
	if w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil || !l.jr.has("refused", reasonOff) {
		t.Fatalf("callback after the reset: %d %q", w.Code, w.Body.String())
	}
}

func TestWithLoginOidcTheProxyPathIsClosedOnlyWhileTheProviderIsOnAndTheResetOpensIt(t *testing.T) {
	l := newL2Rig(t, "oidc", oidctest.Knobs{})
	if w := serve(l.g, req("GET", "/health")); w.Code != http.StatusOK {
		t.Fatalf("oidc with the provider not on: the proxy path must stay a way in: %d", w.Code)
	}
	l.turnOn(t)
	if w := serve(l.g, req("GET", "/health")); w.Code == http.StatusOK {
		t.Fatalf("oidc with the provider on: the proxy path is still a way in: %d", w.Code)
	}
	ses := l.login(t)
	if w := serve(l.g, bare("GET", "/health", ses)); w.Code != http.StatusOK {
		t.Fatalf("the session under oidc: %d", w.Code)
	}
	if err := l.st.Reset(); err != nil {
		t.Fatal(err)
	}
	if w := serve(l.g, req("GET", "/health")); w.Code != http.StatusOK {
		t.Fatalf("after the reset the proxy path is the way in: %d", w.Code)
	}
}

func TestAnUnreadableStateKeepsTheProxyPathOpenUnderOidc(t *testing.T) {
	l := newL2Rig(t, "oidc", oidctest.Knobs{})
	l.turnOn(t)
	if err := writeFile(l.st.Path, "not json"); err != nil {
		t.Fatal(err)
	}
	if w := serve(l.g, req("GET", "/health")); w.Code != http.StatusOK {
		t.Fatalf("a broken state file closed the way back in: %d", w.Code)
	}
	if l.state.SignIn() {
		t.Fatal("a broken state file reads as on")
	}
}

func TestAStateOfOtherSettingsDoesNotCount(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.turnOn(t)
	other := *l.state
	other.Provider.ClientID = "another-client"
	if other.SignIn() {
		t.Fatal("a state reached for other settings lets people in")
	}
}

func TestCheckWayInRefusesOidcWithoutAProviderThatIsOnAndTested(t *testing.T) {
	st := &loginstate.Store{Path: filepath.Join(t.TempDir(), "s.json")}
	p := config.ConsoleLoginProvider{Issuer: "https://id.example.com", ClientID: "c", ClientSecretFile: "/s", Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}}
	c := Config{Login: "oidc", Providers: []config.ConsoleLoginProvider{p}, LoginStateFile: st.Path, Hosts: []string{"console.example.test"}}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil {
		t.Fatal("oidc with a provider that was never tested")
	}
	set := LoginSettings(p, "console.example.test")
	_ = st.Test(set, "a")
	if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil {
		t.Fatal("oidc with a provider that is tested and not on")
	}
	_ = st.On(set)
	if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
		t.Fatalf("oidc with the provider on and tested: %v", err)
	}
	_ = st.Reset()
	if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
		t.Fatalf("oidc after the reset (read as proxy): %v", err)
	}
	if err := writeFile(st.Path, "{"); err != nil {
		t.Fatal(err)
	}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil {
		t.Fatal("oidc with a state file that cannot be read")
	}
	for _, mode := range []string{"", "proxy", "both"} {
		c.Login = mode
		if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
			t.Errorf("%q: %v", mode, err)
		}
	}
	c.Login = "oidc"
	c.LoginStateFile = ""
	if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil {
		t.Fatal("oidc with no state file")
	}
}

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

// proven is what the budget looks at first (D148): under oidc with the provider on, the proxy secret proves nothing on the console host, and still does on a code host (which has no login).
func TestUnderOidcTheSecretProvesNothingOnTheConsoleHostAndStillDoesOnACodeHost(t *testing.T) {
	l := newL2Rig(t, "oidc", oidctest.Knobs{})
	rq := req("GET", "/health")
	if !l.g.proven(rq, false) || !l.g.proven(rq, true) {
		t.Fatal("before the provider is on, the secret must prove both")
	}
	l.turnOn(t)
	if l.g.proven(rq, false) {
		t.Error("the secret proves the console host with the proxy path closed")
	}
	if !l.g.proven(rq, true) {
		t.Error("a code host lost the forward-auth path")
	}
}

func TestUnderBothAnOnProviderDoesNotCloseTheProxyPath(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.turnOn(t)
	if w := serve(l.g, req("GET", "/health")); w.Code != http.StatusOK {
		t.Fatalf("both with the provider on: the proxy path is a way in: %d", w.Code)
	}
	if !l.g.proven(req("GET", "/health"), false) {
		t.Fatal("proven")
	}
}

// FIX-2197 (R2199 P3): the host the flow runs on is part of what a state is reached for.
func TestAProviderOnForOneLoginHostIsDraftForAnother(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.turnOn(t)
	if !l.state.SignIn() {
		t.Fatal("on")
	}
	moved := *l.state
	moved.Host = "console-new.example.test"
	if moved.SignIn() {
		t.Fatal("the console moved to another host and the provider is still on")
	}
	if a, b := LoginSettings(l.state.Provider, "a.example.test"), LoginSettings(l.state.Provider, "b.example.test"); a.Digest == b.Digest {
		t.Fatal("two hosts share a digest")
	}
}

// LOGIN-L2b: the place of the state file is a start refusal and a `config check` refusal for both and oidc, and the hot path uses the cached read.
func TestTheStartAndConfigCheckRefuseAStateFileInADirectoryOthersCanWrite(t *testing.T) {
	dir := t.TempDir()
	p := config.ConsoleLoginProvider{Issuer: "https://id.example.com", ClientID: "c", ClientSecretFile: "/s", Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}}
	for _, mode := range []string{"both", "oidc"} {
		c := Config{Login: mode, Providers: []config.ConsoleLoginProvider{p}, LoginStateFile: filepath.Join(dir, "s.json"), Hosts: []string{"console.example.test"}}
		if mode == "oidc" {
			st := &loginstate.Store{Path: c.LoginStateFile}
			set := LoginSettings(p, "console.example.test")
			_ = st.Test(set, "a")
			_ = st.On(set)
		}
		if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
			t.Fatalf("%s in a private directory: %v", mode, err)
		}
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil || !strings.Contains(err.Error(), "login_state_place") {
			t.Fatalf("%s in a directory others can write: %v", mode, err)
		}
		os.Chmod(dir, 0o700)
	}
	c := Config{Login: "proxy", LoginStateFile: filepath.Join(dir, "s.json")}
	os.Chmod(dir, 0o777)
	defer os.Chmod(dir, 0o700)
	if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
		t.Fatalf("proxy never looks at the state file: %v", err)
	}
}

func TestTheGateReadsTheStateThroughTheCache(t *testing.T) {
	b, err := os.ReadFile("loginstate_gate.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "s.Store.ReadCached()") < 2 || strings.Contains(string(b), "s.Store.Read()") {
		t.Fatal("SignIn and ProxyClosed must both read through ReadCached, and nothing on the request path through Read")
	}
}

// LOGIN-KEYCLOAK (task #2296): the answer a passed test gives says where to go on from the console, not only from a shell.
func TestThePassedTestPageSendsThePersonBackToTheSigninPage(t *testing.T) {
	l := newL2Rig(t, "both", oidctest.Knobs{})
	w := l.test(t)
	b := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(b, "Sign-in page") || !strings.Contains(b, "cirak console login code") || !strings.Contains(b, "cirak console login on") {
		t.Fatalf("%d %q", w.Code, b)
	}
}

// LOGIN-KEYCLOAK (task #2296): a callback that fails because the provider could not be reached (502) used to be an empty page.
func TestEveryRefusalTheLoginCallbackCanGiveHasWords(t *testing.T) {
	for _, st := range []int{http.StatusForbidden, http.StatusBadGateway} {
		if strings.TrimSpace(refusalText[st]) == "" {
			t.Errorf("status %d has no words", st)
		}
	}
}
