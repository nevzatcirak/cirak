package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-PAGE (task #2740, D217): the page before the console, the closed return address, the page of an account that cannot come in, and the password page in the same look.

func TestTheReturnAddressIsAPathOfThisConsoleOfAClosedShape(t *testing.T) {
	good := []string{"/", "/projects", "/projects/api/main/kindi", "/history", "/workspaces/", "/a-b_c.d~e/f", "/projects/x/y/z/w/v/u"}
	for _, p := range good {
		if got := cleanReturn(p); got != p {
			t.Errorf("%q was changed to %q", p, got)
		}
	}
	bad := []string{"", "projects", "//evil.example", "//", "///", "/\\evil", "https://evil.example/", "javascript:alert(1)", "/a//b", "/a/../b", "/..", "/a/./b", "/%2e%2e/x", "/a?b=1", "/a#b", "/a b", "/a\nb", "/a\x00b",
		"/login", "/login/", "/login/oidc/start", "/login/password", "/api/state", "/p/é", strings.Repeat("/a", 150), "/" + strings.Repeat("a", 65), "/a/b/c/d/e/f/g/h/i"}
	for _, p := range bad {
		if got := cleanReturn(p); got != "/" {
			t.Errorf("%q gave %q, want /", p, got)
		}
	}
}

func TestTheStartOfTheProviderLoginReadsTheReturnAndTheAnotherFlagAndNothingElse(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for q, want := range map[string]int{"": 302, "?return=%2Fprojects": 302, "?another=1": 302, "?return=%2Fa&another=1": 302, "?return=%2F%2Fevil.example": 302, // a bad return is sanitised, never refused
		"?another=2": 404, "?another=1&another=1": 404, "?x=1": 404, "?return=%2Fa&return=%2Fb": 404, "?ticket=1": 404, "?" + strings.Repeat("a", 600): 404} {
		if w := serve(r.g, bare("GET", loginStart+q)); w.Code != want {
			t.Errorf("start%s: %d, want %d", q, w.Code, want)
		}
	}
}

func TestASignInGoesBackWhereItCameFromAndNeverWhereARequestSays(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for query, want := range map[string]string{"?return=%2Fprojects%2Fapi%2Fmain%2Fkindi": "/projects/api/main/kindi", "?return=%2F%2Fevil.example": "/", "?return=https%3A%2F%2Fevil.example": "/", "?return=%2Flogin": "/",
		"?return=%2Fa%2F..%2Fb": "/", "": "/"} {
		w := serve(r.g, bare("GET", loginStart+query))
		if w.Code != http.StatusFound {
			t.Fatalf("start%s: %d", query, w.Code)
		}
		state := cookieOf(w, stateCookie)
		res, err := r.drv.Authorize(t.Context(), w.Header().Get("Location"))
		if err != nil || res.Redirect == nil {
			t.Fatalf("%s: the provider's part: %v", query, err)
		}
		cb := serve(r.g, bare("GET", res.Redirect.RequestURI(), state))
		if cb.Code != http.StatusFound || cb.Header().Get("Location") != want || cookieOf(cb, sessionCookie) == nil {
			t.Errorf("start%s: callback %d to %q, want %q", query, cb.Code, cb.Header().Get("Location"), want)
		}
	}
}

func TestOneWayAloneGoesStraightThereAndTheReturnTravelsWithIt(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	for target, want := range map[string]string{"/login": "/login/oidc/start", "/login?return=%2Fprojects": "/login/oidc/start?return=%2Fprojects", "/login?return=%2F%2Fevil.example": "/login/oidc/start"} {
		w := serve(r.g, bare("GET", target))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, want 303 %q", target, w.Code, w.Header().Get("Location"), want)
		}
	}
	if w := serve(r.g, bare("GET", "/login", r.login(t))); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("a signed-in browser at /login: %d %q, want 303 /", w.Code, w.Header().Get("Location"))
	}
}

// FIX-2820 (D's P2-1 of #2828): a signed-in browser at /login is sent on to the CLEANED return, never to what the query says. A mutant that redirects to the raw `?return=` is an open redirect behind a session.
func TestASignedInBrowserIsSentOnToTheCleanedReturnAndNeverToTheRawOne(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	cookie := r.login(t)
	for target, want := range map[string]string{
		"/login?return=%2F%2Fevil.example":         "/",
		"/login?return=%2Fprojects":                "/projects",
		"/login?return=%2Fprojects%2Fapi%2Fmain":   "/projects/api/main",
		"/login?return=https%3A%2F%2Fevil.example": "/",
		"/login?return=%2F%2F":                     "/",
		"/login?return=%2Flogin":                   "/",
		"/login?return=%2Fapi%2Fstate":             "/",
		"/login?return=%5Cevil":                    "/",
		"/login?return=%2Fa%2F..%2Fb":              "/",
		"/login":                                   "/",
	} {
		w := serve(r.g, bare("GET", target, cookie))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s (signed in): %d %q, want 303 %q", target, w.Code, w.Header().Get("Location"), want)
		}
	}
}

func TestAfterASignOutTheLoginPageShowsItselfOnceSoNobodyIsSignedInAgainAtOnce(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	ses := r.login(t)
	out := serve(r.g, bare("GET", loginLogout, ses))
	oc := cookieOf(out, outCookie)
	if out.Code != http.StatusOK || oc == nil || !oc.HttpOnly || !oc.Secure || oc.MaxAge != outTTL || strings.Count(out.Body.String(), "\n") != 1 {
		t.Fatalf("logout: %d cookie %+v body %q (the sentence of D165 stands as it was)", out.Code, oc, out.Body.String())
	}
	w := serve(r.g, bare("GET", "/login", oc))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Continue with 127.0.0.1") || !strings.Contains(body, "signed out of the console") || !strings.Contains(body, `href="/login/oidc/start"`) {
		t.Fatalf("/login after a sign-out: %d %q", w.Code, body)
	}
	if w := serve(r.g, bare("GET", "/login?out=1")); w.Code != http.StatusOK {
		t.Errorf("/login?out=1: %d", w.Code)
	}
	// the start clears the cookie: the next /login is a straight way again
	st := serve(r.g, bare("GET", loginStart, oc))
	if !hasCleared(st.Result().Cookies(), outCookie) {
		t.Error("the start left the sign-out cookie")
	}
	if w := serve(r.g, bare("GET", "/login")); w.Code != http.StatusSeeOther {
		t.Errorf("/login with no sign-out cookie: %d", w.Code)
	}
}

func TestTheLoginPageIsStrictAboutMethodQueryHostAndBody(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	if w := serve(r.g, bare("POST", "/login")); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") == "" {
		t.Errorf("POST /login: %d", w.Code)
	}
	for _, target := range []string{"/login?x=1", "/login?out=2", "/login?return=%2Fa&return=%2Fb", "/login?out=1&out=1", "/login/page.css?x=1", "/login/other"} {
		if w := serve(r.g, bare("GET", target)); w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
	other := bare("GET", "/login?out=1")
	other.Host = "evil.example"
	if w := serve(r.g, other); w.Code != http.StatusForbidden {
		t.Errorf("another Host: %d", w.Code)
	}
	css := serve(r.g, bare("GET", "/login/page.css"))
	if css.Code != http.StatusOK || !strings.HasPrefix(css.Header().Get("Content-Type"), "text/css") || strings.Contains(css.Body.String(), "url(") || strings.Contains(css.Body.String(), "@import") {
		t.Errorf("the style sheet: %d %q", css.Code, css.Header().Get("Content-Type"))
	}
	pg := serve(r.g, bare("GET", "/login?out=1"))
	csp := pg.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "style-src 'self'", "form-action 'self'", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the page's policy lacks %q: %q", want, csp)
		}
	}
	if strings.Contains(csp, "script") || strings.Contains(strings.ToLower(pg.Body.String()), "<script") || strings.Contains(pg.Body.String(), "http://") || pg.Header().Get("X-Frame-Options") != "DENY" || pg.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("the page's headers or body: %v", pg.Header())
	}
	if h := serve(r.g, bare("HEAD", "/login?out=1")); h.Code != http.StatusOK || h.Body.Len() != 0 {
		t.Errorf("HEAD: %d with %d bytes", h.Code, h.Body.Len())
	}
}

func TestABrowserThatIsNotSignedInIsSentToTheSignInPageAndAScriptIsRefusedAsBefore(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	page := func(path string) *http.Request {
		q := bare("GET", path)
		q.Header.Set("Accept", "text/html,application/xhtml+xml")
		return q
	}
	if w := serve(r.g, page("/projects")); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login?return=%2Fprojects" {
		t.Errorf("a page of the console: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := serve(r.g, page("/")); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("the home page: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := serve(r.g, page("/api/state")); w.Code != http.StatusForbidden {
		t.Errorf("the API with a page's Accept: %d, want 403", w.Code)
	}
	if w := serve(r.g, bare("GET", "/projects")); w.Code != http.StatusForbidden { // no Accept: a script
		t.Errorf("a script: %d, want 403", w.Code)
	}
	post := bare("POST", "/projects")
	post.Header.Set("Accept", "text/html")
	if w := serve(r.g, post); w.Code == http.StatusSeeOther {
		t.Error("a POST was redirected to the sign-in page")
	}
	if r.up.count() != 0 {
		t.Error("a request without a session reached the dashboard")
	}
}

func TestAnAccountThatCannotComeInGetsAPageThatNamesItAndTheProviderAndNothingAboutWhoMay(t *testing.T) {
	r := newOIDCRig(t, oidctest.Knobs{})
	r.p.SetSub("a-stranger")
	r.p.SetClaim("email", "ada@example.com")
	cb, st := r.walk(t)
	w := r.callback(cb, st)
	body := w.Body.String()
	if w.Code != http.StatusForbidden || cookieOf(w, sessionCookie) != nil || !hasCleared(w.Result().Cookies(), stateCookie) || !r.jr.has("refused", reasonIdentity) {
		t.Fatalf("a stranger: %d %v", w.Code, r.jr.snapshot())
	}
	for _, want := range []string{"This account cannot come in", "<strong>ada@example.com</strong>", " at 127.0.0.1", "The owner of this Cirak has not added you.", `href="/login/oidc/start?another=1"`, "Use another account"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q: %s", want, body)
		}
	}
	for _, never := range []string{"identity", "allowed list", "a-stranger", "maintainer", rigSub} {
		if strings.Contains(body, never) {
			t.Errorf("the page says %q", never)
		}
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || strings.Contains(strings.ToLower(body), "<script") {
		t.Errorf("headers %v", w.Header())
	}
}

func TestTheAccountOfAPageThatCannotComeInIsCleanedAndNeverMarkup(t *testing.T) {
	for who, want := range map[string]string{"ada@example.com": "ada@example.com", "user_name.1": "user_name.1", "<script>alert(1)</script>": "", "a b": "", "a\nb": "", "x‮y": "", "\"quoted\"": "", strings.Repeat("a", 65): "", "": "", "café@example.com": "café@example.com"} {
		if got := accountLabel(map[string]any{"email": who}); got != want {
			t.Errorf("%q gave %q, want %q", who, got, want)
		}
	}
	if got := accountLabel(map[string]any{"email": "<x>", "preferred_username": "ada"}); got != "ada" {
		t.Errorf("a bad e-mail falls to the user name: %q", got)
	}
	if got := accountLabel(map[string]any{"email": 7, "preferred_username": []string{"x"}}); got != "" {
		t.Errorf("not text: %q", got)
	}
	r := newOIDCRig(t, oidctest.Knobs{})
	r.p.SetSub("a-stranger")
	r.p.SetClaim("email", "<script>alert(1)</script>")
	cb, st := r.walk(t)
	w := r.callback(cb, st)
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "alert(1)") || !strings.Contains(w.Body.String(), "an account") {
		t.Errorf("a hostile address: %d %s", w.Code, w.Body.String())
	}
}

func TestAnotherAccountAsksTheProviderToChooseAgainWithTheWordItKnows(t *testing.T) {
	for _, c := range []struct {
		knobs oidctest.Knobs
		want  string
	}{{oidctest.Knobs{}, "login"}, {oidctest.Knobs{PromptSelect: true}, "select_account"}} {
		r := newOIDCRig(t, c.knobs)
		w := serve(r.g, bare("GET", loginStart+"?another=1"))
		loc, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || err != nil || loc.Query().Get("prompt") != c.want || loc.Query().Get("max_age") != "" {
			t.Errorf("%+v: %d %q", c.knobs, w.Code, w.Header().Get("Location"))
		}
		if plain := serve(r.g, bare("GET", loginStart)); strings.Contains(plain.Header().Get("Location"), "prompt=") {
			t.Errorf("a plain sign-in carries a prompt: %q", plain.Header().Get("Location"))
		}
	}
}

func TestThePasswordPageIsInTheSameLookAndSaysHowToGetBackIn(t *testing.T) {
	r := newPwRig(t)
	w := r.get("/login/password", nil)
	body := w.Body.String()
	for _, want := range []string{`href="/login/page.css"`, "Set your password", "Setup code", "at least 12 characters", "Password lost?", "cirak console password reset", "docker compose exec cirak cirak console password reset", "What is Cirak?"} {
		if !strings.Contains(body, want) {
			t.Errorf("the password page lacks %q", want)
		}
	}
	if strings.Contains(strings.ToLower(body), "<script") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Error("the password page's script or policy")
	}
	if got := r.get("/login/password.css", nil); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), ".lp-main") {
		t.Errorf("the old style sheet address: %d", got.Code)
	}
}

func TestThePasswordWayGoesBackWhereItCameFromAndNeverWhereARequestSays(t *testing.T) {
	r := newPwRig(t)
	ses := r.setup(t, "correct horse battery staple")
	_ = ses
	if w := r.get("/login", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login/password" {
		t.Errorf("/login: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := r.get("/login?return=%2Fprojects", nil); w.Header().Get("Location") != "/login/password?return=%2Fprojects" {
		t.Errorf("/login?return: %q", w.Header().Get("Location"))
	}
	if w := r.get("/projects", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login/password?return=%2Fprojects" {
		t.Errorf("a page with no session: %d %q", w.Code, w.Header().Get("Location"))
	}
	pg := r.get("/login/password?return=%2Fprojects", nil)
	if !strings.Contains(pg.Body.String(), `name="return" value="/projects"`) {
		t.Errorf("the form does not carry the return: %s", pg.Body.String())
	}
	if w := r.get("/login/password?x=1", nil); w.Code != http.StatusNotFound {
		t.Errorf("a query that is not the return: %d", w.Code)
	}
	for ret, want := range map[string]string{"/projects/api/main/kindi": "/projects/api/main/kindi", "//evil.example": "/", "https://evil.example": "/", "/login": "/", "": "/"} {
		csrf, _ := r.page(t)
		w := r.post(t, "/login/password", url.Values{"csrf": {csrf}, "password": {"correct horse battery staple"}, "return": {ret}})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("return %q: %d %q, want %q", ret, w.Code, w.Header().Get("Location"), want)
		}
	}
}

func TestWithNoWayOnThereIsNoLoginPage(t *testing.T) {
	g, _, _ := newGate(t)
	if w := serve(g, bare("GET", "/login")); w.Code != http.StatusNotFound {
		t.Errorf("/login with no login of the gate's own: %d", w.Code)
	}
	if w := serve(g, bare("GET", "/login/page.css")); w.Code != http.StatusNotFound {
		t.Errorf("the style sheet with no login: %d", w.Code)
	}
}

func TestTheProviderIsNamedByItsFixedHostOrByItsHostName(t *testing.T) {
	for issuer, want := range map[string]string{"https://accounts.google.com": "Google", "https://login.microsoftonline.com/x": "Microsoft", "https://sts.windows.net": "Microsoft", "https://github.com": "GitHub",
		"https://token.actions.githubusercontent.com": "GitHub", "https://auth.example.com": "auth.example.com", "https://AUTH.Example.COM:8443": "auth.example.com", "": "your identity provider", "::bad": "your identity provider"} {
		if got := providerLabel(issuer); got != want {
			t.Errorf("%q: %q, want %q", issuer, got, want)
		}
	}
	if got := providerLabel("https://" + strings.Repeat("a", 100) + ".example.com"); len(got) > 70 {
		t.Errorf("a long host is not cut: %d", len(got))
	}
}

func TestATestOfTheProviderKeepsItsOwnSentenceAndGetsNoSignInPage(t *testing.T) {
	// a test login (LOGIN-L2) of an account that is not an identity is not a person coming in: the old answer stays, the page of "cannot come in" is only for a plain sign-in
	l := newL2Rig(t, "both", oidctest.Knobs{})
	l.p.SetSub("a-stranger")
	l.p.SetClaim("email", "ada@example.com")
	w := l.test(t)
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "cannot come in") || strings.Contains(w.Body.String(), "ada@example.com") || !strings.Contains(w.Body.String(), "Reason: identity") {
		t.Errorf("a test of a stranger: %d %q", w.Code, w.Body.String())
	}
}

func TestThePasswordPageHasItsLostPasswordHelpOpenToAnyoneWithoutScript(t *testing.T) {
	r := newPwRig(t)
	body := r.get("/login/password", nil).Body.String()
	if !strings.Contains(body, "<details><summary>Password lost?</summary>") {
		t.Errorf("the help is hidden or gone: %s", body)
	}
}
