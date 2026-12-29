package console

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/passauth"
)

// FIRST-LOGIN (D188, ADR-031 A5): the gate's password sign-in from a setup code.

type pwRig struct {
	g     *Gate
	up    *fakeUpstream
	clock *time.Time
	svc   *passauth.Service
	logs  []string
	dir   string
}

func newPwRig(t *testing.T) *pwRig { return newPwRigWith(t, nil) }

func newPwRigWith(t *testing.T, mod func(*Options)) *pwRig {
	t.Helper()
	r := &pwRig{}
	dir := filepath.Join(t.TempDir(), "pw")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var clk *time.Time
	svc, err := passauth.Open(passauth.Options{Dir: dir, Iterations: 1000, Log: func(m string) { r.logs = append(r.logs, m) }, Sleep: func(time.Duration) {}, Now: func() time.Time { return *clk }})
	if err != nil {
		t.Fatal(err)
	}
	r.svc, r.dir = svc, dir
	r.g, r.up, r.clock = newGate(t, func(o *Options) {
		o.Password = svc
		if mod != nil {
			mod(o)
		}
	})
	clk = r.clock
	svc.StartCode()
	return r
}

func (r *pwRig) page(t *testing.T) (csrf string, body string) {
	t.Helper()
	w := serve(r.g, httptest.NewRequest("GET", "/login/password", nil).WithContext(t.Context()))
	_ = w
	req := httptest.NewRequest("GET", "/login/password", nil)
	req.Host = testHost
	req.RemoteAddr = "10.9.9.9:1"
	w = httptest.NewRecorder()
	r.g.ServeHTTP(w, req)
	body = w.Body.String()
	m := regexp.MustCompile(`name="csrf" value="([0-9a-f]{64})"`).FindStringSubmatch(body)
	if w.Code != 200 || m == nil {
		t.Fatalf("the sign-in page: %d %q", w.Code, body)
	}
	return m[1], body
}

func (r *pwRig) post(t *testing.T, path string, form url.Values, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Host = testHost
	req.RemoteAddr = "10.9.9.9:1"
	req.Header.Set("Origin", "https://"+testHost)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, m := range mods {
		m(req)
	}
	w := httptest.NewRecorder()
	r.g.ServeHTTP(w, req)
	return w
}

func pwCookieOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == "cirak_session" {
			return c
		}
	}
	return nil
}

func (r *pwRig) get(path string, c *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = testHost
	req.RemoteAddr = "10.9.9.8:1"
	if c != nil {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	r.g.ServeHTTP(w, req)
	return w
}

func (r *pwRig) setup(t *testing.T, pw string) *http.Cookie {
	t.Helper()
	csrf, _ := r.page(t)
	code, _ := r.svc.Code()
	w := r.post(t, "/login/password", url.Values{"csrf": {csrf}, "code": {code}, "password": {pw}, "password2": {pw}})
	c := pwCookieOf(w)
	if w.Code != 303 || c == nil {
		t.Fatalf("setting the password: %d %q", w.Code, w.Body.String())
	}
	return c
}

func TestTheSetupPageNeedsNothingAndEveryOtherPageSendsABrowserThere(t *testing.T) {
	r := newPwRig(t)
	_, body := r.page(t)
	for _, want := range []string{"Set your password", `name="code"`, `name="password2"`, "at least 12 characters", "cirak console password reset"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if len(r.logs) != 1 {
		t.Errorf("the code was printed %d times", len(r.logs))
	}
	if w := r.get("/", nil); w.Code != 303 || w.Header().Get("Location") != "/login/password" {
		t.Errorf("GET / with no session: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := r.get("/api/state", nil); w.Code != 403 {
		t.Errorf("an API request with no session must be refused, not redirected: %d", w.Code)
	}
	if r.up.count() != 0 {
		t.Error("a request without a session reached the dashboard")
	}
	w := r.get("/login/password", nil)
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("the page's security headers")
	}
}

func TestTheFirstPasswordGivesASessionTheGateAdmitsAsTheOperator(t *testing.T) {
	r := newPwRig(t)
	c := r.setup(t, "a long enough password")
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || len(c.Value) != 64 {
		t.Errorf("the cookie: %+v", c)
	}
	if w := r.get("/", c); w.Code != 200 || r.up.count() != 1 {
		t.Errorf("GET / with the session: %d, %d upstream calls", w.Code, r.up.count())
	}
	if _, err := r.svc.Code(); err == nil {
		t.Error("the code outlives the first password")
	}
	_, body := r.page(t)
	if !strings.Contains(body, "Sign in") || strings.Contains(body, `name="code"`) {
		t.Error("with a password set the page is the sign-in, with no code field")
	}
}

func TestASessionEndsIdleAfter30MinutesAtMost12HoursAndWithAResetOrALogout(t *testing.T) {
	r := newPwRig(t)
	c := r.setup(t, "a long enough password")
	*r.clock = r.clock.Add(29 * time.Minute)
	if r.get("/", c).Code != 200 {
		t.Fatal("a session 29 minutes idle ended")
	}
	*r.clock = r.clock.Add(31 * time.Minute)
	if r.get("/", c).Code == 200 {
		t.Error("a session 31 minutes idle did not end")
	}
	c = r.login(t, "a long enough password")
	for i := 0; i < 24; i++ { // keep it busy for 11.6 hours, then pass 12
		*r.clock = r.clock.Add(29 * time.Minute)
		r.get("/", c)
	}
	*r.clock = r.clock.Add(29 * time.Minute)
	if r.get("/", c).Code == 200 {
		t.Error("a session older than 12 hours did not end")
	}
	c = r.login(t, "a long enough password")
	if _, err := r.svc.Reset(); err != nil {
		t.Fatal(err)
	}
	if r.get("/", c).Code == 200 {
		t.Error("a reset did not end the session")
	}
	c = r.setup(t, "another long password")
	csrf, _ := r.page(t)
	r.post(t, "/login/password/logout", url.Values{"csrf": {csrf}}, func(q *http.Request) { q.AddCookie(c) })
	if r.get("/", c).Code == 200 {
		t.Error("a logout did not end the session")
	}
}

func (r *pwRig) login(t *testing.T, pw string) *http.Cookie {
	t.Helper()
	csrf, _ := r.page(t)
	w := r.post(t, "/login/password", url.Values{"csrf": {csrf}, "password": {pw}})
	c := pwCookieOf(w)
	if w.Code != 303 || c == nil {
		t.Fatalf("the sign-in: %d %q", w.Code, w.Body.String())
	}
	return c
}

func TestARequestTheChecksRefuseNeverCountsTowardTheCodeOrTheLockout(t *testing.T) {
	r := newPwRig(t)
	csrf, _ := r.page(t)
	code, _ := r.svc.Code()
	form := url.Values{"csrf": {csrf}, "code": {"AAAA AAAA AAAA AAAA AAAA"}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	for i := 0; i < 20; i++ {
		for name, mod := range map[string]func(*http.Request){
			"foreign origin": func(q *http.Request) { q.Header.Set("Origin", "https://evil.example") },
			"no origin":      func(q *http.Request) { q.Header.Del("Origin") },
			"cross site":     func(q *http.Request) { q.Header.Set("Sec-Fetch-Site", "cross-site") },
			"foreign host":   func(q *http.Request) { q.Host = "evil.example" },
			"json":           func(q *http.Request) { q.Header.Set("Content-Type", "application/json") },
		} {
			if w := r.post(t, "/login/password", form, mod); w.Code < 400 || w.Code == 401 {
				t.Fatalf("%s: %d", name, w.Code)
			}
		}
	}
	bad := url.Values{"csrf": {"0000"}, "code": {"AAAA"}}
	for i := 0; i < 10; i++ {
		if w := r.post(t, "/login/password", bad); w.Code != 403 {
			t.Fatalf("a wrong csrf token: %d", w.Code)
		}
	}
	if c, err := r.svc.Code(); err != nil || c != code {
		t.Errorf("forged requests burnt or changed the code: %q %v", c, err)
	}
	if len(r.logs) != 1 {
		t.Errorf("a new code was printed: %v", r.logs)
	}
}

func TestAWrongCodeAndAWrongPasswordGetTheSameSentenceAndFiveWrongLockTheLogin(t *testing.T) {
	r := newPwRig(t)
	csrf, _ := r.page(t)
	w := r.post(t, "/login/password", url.Values{"csrf": {csrf}, "code": {"AAAA AAAA AAAA AAAA AAAA"}, "password": {"a long enough password"}, "password2": {"a long enough password"}})
	if w.Code != 401 || !strings.Contains(w.Body.String(), "That code or password is not right.") {
		t.Fatalf("a wrong code: %d %q", w.Code, w.Body.String())
	}
	code, _ := r.svc.Code()
	if w := r.post(t, "/login/password", url.Values{"csrf": {csrf}, "code": {code}, "password": {"short"}, "password2": {"short"}}); w.Code != 422 || !strings.Contains(w.Body.String(), "at least 12") {
		t.Errorf("a short password: %d", w.Code)
	}
	r.setup(t, "a long enough password")
	bad := func() *httptest.ResponseRecorder {
		return r.post(t, "/login/password", url.Values{"csrf": {csrf}, "password": {"not the password!!"}})
	}
	if w := bad(); w.Code != 401 || !strings.Contains(w.Body.String(), "That code or password is not right.") {
		t.Errorf("a wrong password: %d %q", w.Code, w.Body.String())
	}
	for i := 0; i < 4; i++ {
		bad()
	}
	w = r.post(t, "/login/password", url.Values{"csrf": {csrf}, "password": {"a long enough password"}})
	if w.Code != 429 || !strings.Contains(w.Body.String(), "locked until") || pwCookieOf(w) != nil {
		t.Errorf("a locked login: %d %q", w.Code, w.Body.String())
	}
}

func TestThePasswordSignInNeverExistsBesideAProviderAndTheProxyPathIsUnchanged(t *testing.T) {
	svc, _ := passauth.Open(passauth.Options{Dir: func() string { d := filepath.Join(t.TempDir(), "p"); _ = os.Mkdir(d, 0o700); return d }()})
	if _, err := NewGate(Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: &fakeUpstream{}, Password: svc, OIDC: &OIDCOptions{}}); err == nil {
		t.Error("a gate with both a provider and a password was built")
	}
	r := newPwRig(t)
	w := serve(r.g, req("GET", "/health"))
	if w.Code != 200 {
		t.Errorf("the forward-auth path with the password login on: %d", w.Code)
	}
	_ = io.Discard
}

func TestConfigRefusesAPasswordDirBesideAProvider(t *testing.T) {
	c := Config{PasswordDir: "/var/lib/cirak/pw", Login: "both"}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "no identity provider") && !strings.Contains(err.Error(), "console.listen") {
		t.Logf("validate: %v", err)
	}
	c = Config{PasswordDir: "relative/dir"}
	if err := validatePasswordDir(c); err == nil {
		t.Error("a relative directory was accepted")
	}
	if err := validatePasswordDir(Config{PasswordDir: "/var/lib/cirak/pw", Login: "oidc"}); err == nil {
		t.Error("oidc beside a password directory was accepted")
	}
	if err := validatePasswordDir(Config{PasswordDir: "/var/lib/cirak/pw"}); err != nil {
		t.Error(err)
	}
}

// R2511-B P2-1, D193: a person outside is slowed and stopped, cannot turn the setup code over (wrong tries never burn it) and never refuses the right code, from any peer.
func TestAWrongCodeCountsInThePeersBudgetNeverBurnsTheCodeAndTheRightCodeIsNeverRefused(t *testing.T) {
	r := newPwRig(t)
	csrf, _ := r.page(t)
	code, _ := r.svc.Code()
	form := url.Values{"csrf": {csrf}, "code": {"AAAA AAAA AAAA AAAA AAAA"}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	blocked := 0
	for i := 0; i < 200; i++ {
		switch w := r.post(t, "/login/password", form); w.Code {
		case 401:
		case 429:
			blocked++
		default:
			t.Fatalf("a wrong code: %d", w.Code)
		}
	}
	if blocked == 0 {
		t.Error("the outsider was never slowed to a stop")
	}
	if len(r.logs) != 1 {
		t.Errorf("wrong tries printed a new code: %v", r.logs)
	}
	if have, _ := r.svc.Code(); have != code {
		t.Errorf("wrong tries replaced the code: %q", have)
	}
	// the very peer the budget has closed, with the right code: in (D193)
	right := url.Values{"csrf": {csrf}, "code": {code}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	if w := r.post(t, "/login/password", right); w.Code != 303 {
		t.Errorf("a closed peer with the right code: %d %q", w.Code, w.Body.String())
	}
}

// D193 (the probe of #2550): 6000 addresses, each with one wrong code, fill the table of peers; no new code is printed and the owner, from a new address, gets in.
func TestSixThousandAddressesDoNotTurnTheCodeOverNorRefuseTheOwner(t *testing.T) {
	r := newPwRig(t)
	csrf, _ := r.page(t)
	code, _ := r.svc.Code()
	wrong := url.Values{"csrf": {csrf}, "code": {"AAAA AAAA AAAA AAAA AAAA"}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	for i := 0; i < 6000; i++ {
		addr := fmt.Sprintf("10.%d.%d.%d:4000", i/65025%250, i/255%255, i%255+1)
		if w := r.post(t, "/login/password", wrong, func(q *http.Request) { q.RemoteAddr = addr }); w.Code != 401 && w.Code != 429 {
			t.Fatalf("address %d: %d", i, w.Code)
		}
	}
	if len(r.logs) != 1 {
		t.Fatalf("a new setup code was printed (%d times)", len(r.logs)-1)
	}
	// every peer the budget keeps is full: more than the table holds were tried; the owner comes from an address the table has never seen, twice over (a retry too)
	right := url.Values{"csrf": {csrf}, "code": {code}, "password": {"short"}, "password2": {"short"}}
	for i := 0; i < 2; i++ {
		if w := r.post(t, "/login/password", right, func(q *http.Request) { q.RemoteAddr = "198.51.100.200:5000" }); w.Code != 422 {
			t.Fatalf("the owner with the right code (a short password asks again, it is not a refusal of the code): %d", w.Code)
		}
	}
	ok := url.Values{"csrf": {csrf}, "code": {code}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	if w := r.post(t, "/login/password", ok, func(q *http.Request) { q.RemoteAddr = "198.51.100.200:5000" }); w.Code != 303 {
		t.Errorf("the owner, from a new address, after 6000 addresses: %d %q", w.Code, w.Body.String())
	}
}

// R2511-B P3-6: a store that cannot be written is said so, not "that code or password is not right".
func TestAStoreThatCannotBeWrittenIsNotAWrongCode(t *testing.T) {
	r := newPwRig(t)
	csrf, _ := r.page(t)
	code, _ := r.svc.Code()
	if err := os.Chmod(r.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(r.dir, 0o700)
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	w := r.post(t, "/login/password", url.Values{"csrf": {csrf}, "code": {code}, "password": {"a long enough password"}, "password2": {"a long enough password"}})
	if w.Code != 503 || strings.Contains(w.Body.String(), "That code or password is not right") {
		t.Errorf("an unwritable store: %d %q", w.Code, w.Body.String())
	}
}

// FIRST-LOGIN, D191: behind a reverse proxy the owner and a person outside are one TCP peer; the operator names the proxy and the forwarded address is what counts.
func proxyOpts(t *testing.T) func(*Options) {
	p, err := ParseProxy("10.9.9.0/24")
	if err != nil {
		t.Fatal(err)
	}
	return func(o *Options) { o.TrustedProxies = []netip.Prefix{p} }
}

func viaProxy(xff string) func(*http.Request) {
	return func(q *http.Request) { q.Header.Set("X-Forwarded-For", xff) }
}

func TestBehindANamedProxyAnOutsiderCannotTurnTheCodeOverNorRefuseTheOwner(t *testing.T) {
	r := newPwRigWith(t, proxyOpts(t))
	csrf, _ := r.page(t)
	wrong := url.Values{"csrf": {csrf}, "code": {"AAAA AAAA AAAA AAAA AAAA"}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	blocked := 0
	for i := 0; i < 100; i++ {
		// the left of the header is the client's own word: a new made-up address each time does not help
		if w := r.post(t, "/login/password", wrong, viaProxy(fmt.Sprintf("1.1.1.%d, 203.0.113.5", i%250))); w.Code == 429 {
			blocked++
		}
	}
	if blocked == 0 {
		t.Fatal("the outsider was never blocked")
	}
	code, _ := r.svc.Code()
	right := url.Values{"csrf": {csrf}, "code": {code}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	if w := r.post(t, "/login/password", right, viaProxy("198.51.100.7")); w.Code != 303 {
		t.Errorf("the owner behind the same proxy: %d %q", w.Code, w.Body.String())
	}
}

func TestWithNoNamedProxyTheForwardedAddressIsNeverTrustedAndTheLogSaysWhatToDo(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	r := newPwRig(t)
	csrf, _ := r.page(t)
	wrong := url.Values{"csrf": {csrf}, "code": {"AAAA AAAA AAAA AAAA AAAA"}, "password": {"a long enough password"}, "password2": {"a long enough password"}}
	blocked := 0
	for i := 0; i < 30; i++ {
		if w := r.post(t, "/login/password", wrong, viaProxy(fmt.Sprintf("203.0.113.%d", i))); w.Code == 429 {
			blocked++
		}
	}
	if blocked == 0 {
		t.Error("a forwarded address from a peer nobody named gave a new budget each time")
	}
	if n := strings.Count(buf.String(), "console.trusted_proxies"); n != 1 || !strings.Contains(buf.String(), "ONE address") {
		t.Errorf("the log should say once what to do: %d\n%s", n, buf.String())
	}
}

func TestTheForwardedAddressRules(t *testing.T) {
	list := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	h := func(v ...string) http.Header {
		x := http.Header{}
		for _, e := range v {
			x.Add("X-Forwarded-For", e)
		}
		return x
	}
	for _, c := range []struct {
		peer string
		h    http.Header
		want string
	}{
		{"10.1.1.1", h("203.0.113.5"), "203.0.113.5"},
		{"10.1.1.1", h("203.0.113.5, 10.2.2.2"), "203.0.113.5"},  // a second proxy in the chain
		{"10.1.1.1", h("9.9.9.9", "203.0.113.5"), "203.0.113.5"}, // two header lines
		{"10.1.1.1", h("fd00::7"), "10.1.1.1"},                   // only proxies named: the TCP peer
		{"10.1.1.1", h("not an address"), "10.1.1.1"},
		{"10.1.1.1", h(""), "10.1.1.1"},
		{"10.1.1.1", h("::ffff:203.0.113.5"), "203.0.113.5"},
		{"192.0.2.1", h("203.0.113.5"), "192.0.2.1"}, // not a proxy: the header is nobody's word
		{"fd00::1", h("2001:db8::5"), "2001:db8::5"},
	} {
		if got, _ := clientOf(list, c.peer, c.h); got != c.want {
			t.Errorf("%s %v: %s, want %s", c.peer, c.h["X-Forwarded-For"], got, c.want)
		}
	}
	for _, bad := range []string{"", "0.0.0.0/0", "::/0", "10.0.0.0/33", "proxy.example", "10.0.0.1/x"} {
		if _, err := ParseProxy(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, ok := range []string{"10.0.0.1", "10.0.0.0/8", "::1", "fd00::/8", "127.0.0.1/32"} {
		if _, err := ParseProxy(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

func TestTrustedProxiesNeedThePasswordSignIn(t *testing.T) {
	env := map[string]string{EnvTrustedProxies: "10.0.0.1, 192.168.0.0/16"}
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || len(c.TrustedProxies) != 2 {
		t.Fatalf("%v %v", c.TrustedProxies, err)
	}
	if err := validateTrustedProxies(c); err == nil || !strings.Contains(err.Error(), "console.trusted_proxies") {
		t.Errorf("trusted proxies with no password sign-in: %v", err)
	}
	env[EnvTrustedProxies] = "0.0.0.0/0"
	if _, err := ConfigFromEnv(func(k string) string { return env[k] }); err == nil {
		t.Error("every address a proxy was accepted")
	}
}
