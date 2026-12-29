package node

import (
	"errors"
	"net/http/httptest"

	"github.com/nevzatcirak/cirak/internal/passauth"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTheHostAllowlistIsExactAndTakesAnyPort(t *testing.T) {
	for _, h := range []string{"localhost", "localhost:9000", "LOCALHOST:80", "127.0.0.1", "127.0.0.1:8080", "[::1]", "[::1]:8080"} {
		if !HostAllowed(h) {
			t.Errorf("%q refused", h)
		}
	}
	for _, h := range []string{"", "evil.example", "localhost.evil.example", "127.0.0.1.evil.example", "192.168.1.5:8080", "localhost:", "localhost:abc", "localhost:0", "localhost:99999",
		"[::2]:80", "[::1", "[::1]x", "[::1]:", "127.0.0.1@evil.example", "0.0.0.0:8080", "localhost@evil", " localhost", "localhost ", "localhost:80:80", "10.0.0.1"} {
		if HostAllowed(h) {
			t.Errorf("%q allowed", h)
		}
	}
}

// A.2 section 5: rebinding. A Host of another name gets the 421 page on every route, before the route is chosen, and nothing of the page.
func TestAHostOfAnotherNameGetsThe421PageOnEveryRoute(t *testing.T) {
	r := newRig(t)
	r.setUp()
	for _, p := range []string{"/", "/setup", "/login", "/logout", "/style.css", "/nothing", "/.git/config"} {
		for _, m := range []string{"GET", "POST", "OPTIONS"} {
			w := r.do(req{method: m, path: p, host: "192.168.1.5:8080", hdr: map[string]string{"Origin": "http://192.168.1.5:8080"}})
			if w.Code != http.StatusMisdirectedRequest || !strings.Contains(w.Body.String(), "opens only on the computer it runs on") || strings.Contains(w.Body.String(), "csrf") {
				t.Errorf("%s %s: %d %.80s", m, p, w.Code, w.Body.String())
			}
		}
	}
}

func TestThe421PageEscapesTheHostItNames(t *testing.T) {
	r := newRig(t)
	w := r.do(req{method: "GET", path: "/", host: `<script>alert(1)</script>.example`})
	b := w.Body.String()
	if w.Code != 421 || strings.Contains(b, "<script>alert") || !strings.Contains(b, "&lt;script&gt;") {
		t.Errorf("not escaped: %d %s", w.Code, b)
	}
}

func TestTheAuditLineOfThe421IsOneAMinuteWithACount(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 50; i++ {
		r.do(req{method: "GET", path: "/", host: "evil.example"})
	}
	if len(r.audit) != 1 || !strings.Contains(r.audit[0], "1 request(s)") {
		t.Fatalf("a flood wrote %d lines: %v", len(r.audit), r.audit)
	}
	r.advance(30 * time.Second)
	r.do(req{method: "GET", path: "/", host: "evil.example"})
	if len(r.audit) != 1 {
		t.Errorf("a second line inside the minute: %v", r.audit)
	}
	r.advance(31 * time.Second)
	r.do(req{method: "GET", path: "/", host: "evil.example"})
	if len(r.audit) != 2 || !strings.Contains(r.audit[1], "51 request(s)") && !strings.Contains(r.audit[1], "2 request(s)") {
		t.Errorf("the next line has no count: %v", r.audit)
	}
	for _, l := range r.audit {
		if strings.Contains(l, "\n") {
			t.Errorf("a line holds a newline: %q", l)
		}
	}
}

func TestEveryAnswerHasTheHeadersAndNoCORS(t *testing.T) {
	r := newRig(t)
	for _, q := range []req{{method: "GET", path: "/"}, {method: "GET", path: "/style.css"}, {method: "GET", path: "/nothing"}, {method: "OPTIONS", path: "/"}, {method: "POST", path: "/setup"},
		{method: "GET", path: "/", host: "evil.example"}, {method: "PUT", path: "/login"}} {
		q.hdr = map[string]string{"Origin": "http://evil.example"}
		w := r.do(q)
		h := w.Header()
		if h.Get("X-Frame-Options") != "DENY" || !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") ||
			h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s %s (%d): headers %v", q.method, q.path, w.Code, h)
		}
		for k := range h {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Errorf("%s %s: a CORS header %s", q.method, q.path, k)
			}
		}
	}
	if w := r.do(req{method: "OPTIONS", path: "/"}); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("OPTIONS: %d", w.Code)
	}
	if w := r.do(req{method: "GET", path: "/setup"}); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /setup: %d", w.Code)
	}
	for _, p := range []string{"/mcp", "/chat", "/oauth/token", "/dashboard", "/api/sessions", "/admin", "/healthz"} {
		if w := r.do(req{method: "GET", path: p}); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

// What a refused request is: a page of another origin, a missing Origin, a cross-site fetch, a missing or wrong token. None of them is a try, so a flood of them locks nobody out.
func TestARequestThatFailsOriginOrCSRFIsRefusedAndNeverCounts(t *testing.T) {
	r := newRig(t)
	code, _ := r.svc.Code()
	good := func() url.Values {
		return url.Values{"csrf": {r.token("")}, "code": {code}, "password": {goodPW}, "password2": {goodPW}}
	}
	bad := map[string]req{
		"no Origin":          {method: "POST", path: "/setup", form: good()},
		"another Origin":     {method: "POST", path: "/setup", form: good(), hdr: map[string]string{"Origin": "http://evil.example"}},
		"Origin with port":   {method: "POST", path: "/setup", form: good(), hdr: map[string]string{"Origin": "http://localhost:9999"}},
		"https Origin":       {method: "POST", path: "/setup", form: good(), hdr: map[string]string{"Origin": "https://" + host}},
		"null Origin":        {method: "POST", path: "/setup", form: good(), hdr: map[string]string{"Origin": "null"}},
		"cross-site fetch":   {method: "POST", path: "/setup", form: good(), hdr: map[string]string{"Origin": "http://" + host, "Sec-Fetch-Site": "cross-site"}},
		"same-site fetch":    {method: "POST", path: "/setup", form: good(), hdr: map[string]string{"Origin": "http://" + host, "Sec-Fetch-Site": "same-site"}},
		"no token":           {method: "POST", path: "/setup", form: url.Values{"code": {code}, "password": {goodPW}, "password2": {goodPW}}, hdr: map[string]string{"Origin": "http://" + host}},
		"a wrong token":      {method: "POST", path: "/setup", form: url.Values{"csrf": {strings.Repeat("0", 64)}, "code": {code}, "password": {goodPW}, "password2": {goodPW}}, hdr: map[string]string{"Origin": "http://" + host}},
		"a token in a query": {method: "POST", path: "/setup?csrf=" + r.token(""), form: url.Values{"code": {code}, "password": {goodPW}, "password2": {goodPW}}, hdr: map[string]string{"Origin": "http://" + host}},
	}
	for name, q := range bad {
		for i := 0; i < 10; i++ {
			if w := r.do(q); w.Code != http.StatusForbidden || sessionCookie(w) != nil {
				t.Fatalf("%s: %d", name, w.Code)
			}
		}
	}
	if got, _ := r.svc.Code(); got != code {
		t.Errorf("a refused request burnt the code")
	}
	if set, _ := r.svc.Status(); set {
		t.Errorf("a refused request set the password")
	}
	r.setUp() // the right code, after 100 refused requests, still works
}

// D193: wrong tries wait a second and change nothing: the 100-bit code is not burnt, no new one is printed, and the right code works after any number of them.
func TestTheFirstVisitorWithoutTheCodeGetsNothingAndWrongTriesNeitherBurnTheCodeNorRefuseTheRightOne(t *testing.T) {
	r := newRig(t)
	code, _ := r.svc.Code()
	if w := r.do(req{method: "GET", path: "/"}); !strings.Contains(w.Body.String(), "Choose a password") {
		t.Fatalf("the setup page: %s", w.Body.String())
	}
	logs := len(r.audit)
	for i := 0; i < 300; i++ {
		w := r.post("/setup", "", "code", "AAAA BBBB CCCC DDDD EEEE", "password", goodPW, "password2", goodPW)
		if w.Code != 401 || sessionCookie(w) != nil {
			t.Fatalf("try %d: %d", i, w.Code)
		}
	}
	if len(r.sleeps) != 300 || r.sleeps[0] < time.Second {
		t.Errorf("a wrong try did not wait a second: %d", len(r.sleeps))
	}
	if next, err := r.svc.Code(); err != nil || next != code || len(r.audit) != logs {
		t.Fatalf("wrong tries replaced or reprinted the code: %q %v %v", next, err, r.audit[logs:])
	}
	if set, _ := r.svc.Status(); set {
		t.Fatal("a password was set without the code")
	}
	r.setUp() // the right code, after 300 wrong tries, still works
}

func TestTheNodesCodeEndsByTimeAndANewOneComesOnlyFromTheServer(t *testing.T) {
	r := newRig(t)
	code, _ := r.svc.Code()
	logs := len(r.audit)
	r.advance(passauth.CodeTTL + time.Minute)
	if w := r.post("/setup", "", "code", code, "password", goodPW, "password2", goodPW); w.Code != 401 || sessionCookie(w) != nil {
		t.Fatalf("an ended code: %d", w.Code)
	}
	if len(r.audit) != logs {
		t.Errorf("a request made a new code: %v", r.audit[logs:])
	}
	if fresh, err := r.svc.Code(); err != nil || fresh == code || fresh == "" {
		t.Fatalf("the person at the server asks: %q %v", fresh, err)
	}
	r.setUp()
}

func TestTheCodeIsUsedOnceAndNothingIsServedToSetAPasswordAfterIt(t *testing.T) {
	r := newRig(t)
	code, _ := r.svc.Code()
	r.setUp()
	if _, err := r.svc.Code(); !errors.Is(err, passauth.ErrAlreadySet) {
		t.Errorf("the code stays after use: %v", err)
	}
	if w := r.do(req{method: "POST", path: "/setup", form: url.Values{"csrf": {r.token("")}, "code": {code}, "password": {"another password!"}, "password2": {"another password!"}}, hdr: map[string]string{"Origin": "http://" + host}}); w.Code != 404 {
		t.Errorf("a second setup: %d", w.Code)
	}
	if w := r.do(req{method: "GET", path: "/"}); strings.Contains(w.Body.String(), "Choose a password") {
		t.Errorf("the setup page after the password")
	}
}

func TestTheCodeShapeAndRestart(t *testing.T) {
	r := newRig(t)
	c1, _ := r.svc.Code()
	if !regexp.MustCompile(`^[A-Z2-7]{4}( [A-Z2-7]{4}){4}$`).MatchString(c1) {
		t.Errorf("code %q is not 20 base32 characters in groups of four", c1)
	}
	if fm := r.fileMode(codeFile); fm != 0o600 {
		t.Errorf("code file mode %v", fm)
	}
	if c2 := r.start(); c2 == c1 || c2 == "" {
		t.Errorf("a new start without a password must make a new code: %q %q", c1, c2)
	}
	// typed any way: lower case, spaces, no spaces, dashes are not a separator
	code, _ := r.svc.Code()
	typed := strings.ToLower(strings.ReplaceAll(code, " ", ""))
	w := r.post("/setup", "", "code", typed, "password", goodPW, "password2", goodPW)
	if w.Code != 303 {
		t.Errorf("a code typed in lower case without spaces: %d", w.Code)
	}
}

func TestThePasswordsShapeIsJudgedFirstAndSaysNothingAboutTheCode(t *testing.T) {
	r := newRig(t)
	code, _ := r.svc.Code()
	for name, kv := range map[string][]string{
		"short":     {"password", "short", "password2", "short"},
		"different": {"password", goodPW, "password2", goodPW + "x"},
		"empty":     {},
		"11 runes":  {"password", "elevenchars", "password2", "elevenchars"},
	} {
		right := r.post("/setup", "", append([]string{"code", code}, kv...)...)
		wrong := r.post("/setup", "", append([]string{"code", "WRONG"}, kv...)...)
		if right.Code != 422 || wrong.Code != 422 || right.Body.String() != wrong.Body.String() {
			t.Errorf("%s: the shape answer depends on the code: %d %d", name, right.Code, wrong.Code)
		}
	}
	if got, _ := r.svc.Code(); got != code {
		t.Error("a bad shape used a try or the code")
	}
	if len(r.sleeps) != 0 {
		t.Errorf("a shape error counted as a try: %v", r.sleeps)
	}
	// twelve characters are enough, counted in characters
	if w := r.post("/setup", "", "code", code, "password", "ünïcödé-pässwört", "password2", "ünïcödé-pässwört"); w.Code != 303 {
		t.Errorf("a 16-character password: %d", w.Code)
	}
}

func TestThePasswordIsHashedAndTheFilesAreMode0600In0700(t *testing.T) {
	if passauth.DefaultIterations < 600000 {
		t.Errorf("DefaultIterations %d", passauth.DefaultIterations)
	}
	r := newRig(t)
	r.setUp()
	if r.fileMode(stateFile) != 0o600 {
		t.Errorf("password.json mode %v", r.fileMode(stateFile))
	}
	if fi, _ := os.Stat(r.dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v", fi.Mode().Perm())
	}
	b2, _ := os.ReadFile(filepath.Join(r.dir, stateFile))
	if strings.Contains(string(b2), goodPW) {
		t.Error("the password is in the file")
	}
	// a looser file and a looser directory are refused by the page (the "broken" page, never the setup page)
	for name, damage := range map[string]func(){
		"file":      func() { os.Chmod(filepath.Join(r.dir, stateFile), 0o644) },
		"directory": func() { os.Chmod(r.dir, 0o755) },
	} {
		damage()
		w := r.do(req{method: "GET", path: "/"})
		if w.Code != 500 || strings.Contains(w.Body.String(), "Choose a password") {
			t.Errorf("a loose %s: the page answered %d", name, w.Code)
		}
		os.Chmod(filepath.Join(r.dir, stateFile), 0o600)
		os.Chmod(r.dir, 0o700)
	}
	if _, err := OpenAuth(r.dir+"/../node", passauth.Options{}); err == nil {
		t.Error("an unclean path was accepted")
	}
	link := filepath.Join(t.TempDir(), "l")
	os.Symlink(r.dir, link)
	if _, err := OpenAuth(link, passauth.Options{}); err == nil {
		t.Error("a link was accepted as the state directory")
	}
	if _, err := OpenAuth(filepath.Join(t.TempDir(), "x"), passauth.Options{}); err != nil {
		t.Errorf("a new directory: %v", err)
	}
}

// D191: a weak stored hash is refused by the page, and the setup page is not offered for a file that was refused.
func TestAWeakStoredHashIsTheBrokenPageNotTheSetupPage(t *testing.T) {
	r := newRig(t)
	r.setUp() // minIterations (1000) in the test's own service
	srv2, err := func() (*Server, error) {
		au, err := OpenAuth(r.dir, passauth.Options{}) // the default floor: 600000
		if err != nil {
			return nil, err
		}
		return New(Config{Auth: au})
	}()
	if err == nil {
		w := httptest.NewRecorder()
		srv2.Handler().ServeHTTP(w, httptest.NewRequest("GET", "http://"+host+"/", nil))
		t.Errorf("a weak hash was taken at the default floor: %d", w.Code)
	}
}

func TestTheCookieAndTheSession(t *testing.T) {
	r := newRig(t)
	code, _ := r.svc.Code()
	w := r.post("/setup", "", "code", code, "password", goodPW, "password2", goodPW)
	c := sessionCookie(w)
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Secure || len(c.Value) != 64 {
		t.Fatalf("cookie %+v", c)
	}
	if !strings.Contains(r.do(req{method: "GET", path: "/", cookie: c.Value}).Body.String(), "managed in the main Cirak, not here") {
		t.Error("no running page for a session")
	}
	// idle: 30 minutes
	r.advance(SessionIdle - time.Minute)
	if !strings.Contains(r.do(req{method: "GET", path: "/", cookie: c.Value}).Body.String(), "Sign out") {
		t.Error("the session ended before the idle limit")
	}
	r.advance(SessionIdle + time.Second)
	if strings.Contains(r.do(req{method: "GET", path: "/", cookie: c.Value}).Body.String(), "Sign out") {
		t.Error("the session outlived the idle limit")
	}
	// absolute: 12 hours, though it is used all the time
	c2 := r.login(goodPW)
	for i := 0; i < 25; i++ {
		r.advance(29 * time.Minute)
		if !strings.Contains(r.do(req{method: "GET", path: "/", cookie: c2}).Body.String(), "Sign out") {
			if r.now.Sub(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)) < SessionMax {
				t.Fatalf("ended early at step %d", i)
			}
			return
		}
	}
	t.Error("a session outlived 12 hours")
}

func (r *rig) login(pw string) string {
	r.t.Helper()
	w := r.post("/login", "", "password", pw)
	c := sessionCookie(w)
	if c == nil {
		r.t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	return c.Value
}

func TestARestartSignsEveryoneOutAndLogoutNeedsItsToken(t *testing.T) {
	r := newRig(t)
	c := r.setUp()
	if w := r.do(req{method: "POST", path: "/logout", cookie: c, hdr: map[string]string{"Origin": "http://" + host}, form: url.Values{"csrf": {r.token("")}}}); w.Code != 403 {
		t.Errorf("logout with the form token of no session: %d", w.Code)
	}
	if !strings.Contains(r.do(req{method: "GET", path: "/", cookie: c}).Body.String(), "Sign out") {
		t.Fatal("still signed in expected")
	}
	r.start()
	if strings.Contains(r.do(req{method: "GET", path: "/", cookie: c}).Body.String(), "Sign out") {
		t.Error("a restart kept a session")
	}
	c = r.login(goodPW)
	if w := r.post("/logout", c); w.Code != 303 {
		t.Errorf("logout %d", w.Code)
	}
	if strings.Contains(r.do(req{method: "GET", path: "/", cookie: c}).Body.String(), "Sign out") {
		t.Error("logout kept the session")
	}
}

// A wrong password and a wrong code answer in the same words (the form is the same for a right and a wrong one), and wait a second.
func TestTheLockoutSteps(t *testing.T) {
	r := newRig(t)
	r.setUp()
	r.sleeps = nil
	wrong := func(n int) *string {
		var last string
		for i := 0; i < n; i++ {
			w := r.post("/login", "", "password", "not the password")
			last = w.Body.String()
		}
		return &last
	}
	body := wrong(LoginFailures - 1)
	if !strings.Contains(*body, "That code or password did not work.") || strings.Contains(*body, "Locked") {
		t.Errorf("the fourth try: %s", *body)
	}
	if len(r.sleeps) != LoginFailures-1 {
		t.Errorf("%d wrong tries waited %d times", LoginFailures-1, len(r.sleeps))
	}
	for _, d := range r.sleeps {
		if d < time.Second {
			t.Errorf("a wrong try waited %v", d)
		}
	}
	body = wrong(1)
	if !strings.Contains(*body, "Locked until 09:15 UTC") {
		t.Errorf("fifth try: %.300s", *body)
	}
	// locked: even the right password is refused, and nothing is verified
	if w := r.post("/login", "", "password", goodPW); w.Code != 429 || sessionCookie(w) != nil {
		t.Errorf("locked, right password: %d", w.Code)
	}
	r.advance(15*time.Minute + time.Second)
	wrong(LoginFailures) // second: 30 minutes
	if !strings.Contains(r.do(req{method: "GET", path: "/"}).Body.String(), "Locked until 09:45 UTC") {
		t.Errorf("second lock: %s", r.do(req{method: "GET", path: "/"}).Body.String())
	}
	r.advance(30*time.Minute + time.Second)
	wrong(LoginFailures) // third: 60
	r.advance(60*time.Minute + time.Second)
	wrong(LoginFailures) // a fourth stays at the 60 minute cap
	if w := r.post("/login", "", "password", goodPW); w.Code != 429 {
		t.Errorf("the cap: %d", w.Code)
	}
	r.advance(59 * time.Minute)
	if w := r.post("/login", "", "password", goodPW); w.Code != 429 {
		t.Errorf("one minute short of the cap: %d", w.Code)
	}
	r.advance(2 * time.Minute)
	r.login(goodPW) // a right password resets the count and the level
	wrong(LoginFailures)
	if !strings.Contains(r.do(req{method: "GET", path: "/"}).Body.String(), "Locked until") {
		t.Fatal("not locked")
	}
	r.advance(15*time.Minute + time.Second)
	r.login(goodPW)
}

func TestFailuresOlderThanTenMinutesDoNotAdd(t *testing.T) {
	r := newRig(t)
	r.setUp()
	for i := 0; i < LoginFailures-1; i++ {
		r.post("/login", "", "password", "no")
		r.advance(3 * time.Minute)
	}
	r.post("/login", "", "password", "no") // the fifth, but the first is 12 minutes old
	r.login(goodPW)                        // not locked
}

func TestAFloodOfRefusedRequestsNeverLocksTheOwnerOut(t *testing.T) {
	r := newRig(t)
	r.setUp()
	for i := 0; i < 100; i++ {
		r.do(req{method: "POST", path: "/login", form: url.Values{"csrf": {"x"}, "password": {"no"}}, hdr: map[string]string{"Origin": "http://evil.example"}})
		r.do(req{method: "POST", path: "/login", form: url.Values{"password": {"no"}}, host: "evil.example", hdr: map[string]string{"Origin": "http://evil.example"}})
		r.do(req{method: "POST", path: "/login", form: url.Values{"password": {"no"}}, hdr: map[string]string{"Origin": "http://" + host}}) // no token
		r.post("/login", "", "password", "")                                                                                                // not the shape of a login
	}
	r.login(goodPW)
}

func TestTheLocalResetDeletesThePasswordEndsSessionsAndOpensALockedNode(t *testing.T) {
	r := newRig(t)
	c := r.setUp()
	machineKey := filepath.Join(r.dir, "machine.json")
	os.WriteFile(machineKey, []byte(`{"key":"stays"}`), 0o600)
	for i := 0; i < LoginFailures; i++ {
		r.post("/login", "", "password", "no")
	}
	if w := r.post("/login", "", "password", goodPW); w.Code != 429 {
		t.Fatalf("not locked: %d", w.Code)
	}
	code, err := r.svc.Reset() // a lockout never blocks the local reset
	if err != nil || code == "" {
		t.Fatalf("reset: %q %v", code, err)
	}
	if b, _ := os.ReadFile(machineKey); string(b) != `{"key":"stays"}` {
		t.Error("the reset touched the machine's key")
	}
	if strings.Contains(r.do(req{method: "GET", path: "/", cookie: c}).Body.String(), "Sign out") {
		t.Error("the old session survived the reset")
	}
	if !strings.Contains(r.do(req{method: "GET", path: "/"}).Body.String(), "Choose a password") {
		t.Error("the page does not ask for a new password after the reset")
	}
	if w := r.post("/login", "", "password", goodPW); w.Code != 404 {
		t.Errorf("a login with no password set: %d", w.Code)
	}
	w := r.post("/setup", "", "code", code, "password", "a brand new password", "password2", "a brand new password")
	if w.Code != 303 {
		t.Fatalf("setup after the reset: %d", w.Code)
	}
	// the old password is gone, the lock is gone
	r.login("a brand new password")
	if w := r.post("/login", "", "password", goodPW); w.Code != 401 {
		t.Errorf("the old password still works: %d", w.Code)
	}
}

func TestTheLoginPageDoesNotReflectWhatWasSent(t *testing.T) {
	r := newRig(t)
	r.setUp()
	w := r.post("/login", "", "password", "<script>alert(1)</script>")
	if strings.Contains(w.Body.String(), "alert(1)") {
		t.Error("reflected")
	}
	w = r.do(req{method: "GET", path: "/?next=<script>alert(1)</script>"})
	if strings.Contains(w.Body.String(), "alert(1)") {
		t.Error("a query value is reflected")
	}
}

func TestNoStateIsWrittenBeforeThePassword(t *testing.T) {
	r := newRig(t)
	ents, _ := os.ReadDir(r.dir)
	for _, e := range ents {
		if e.Name() != codeFile {
			t.Errorf("a file before the password: %s", e.Name())
		}
	}
}

// A session belongs to an epoch of the password: a reset and a new password by another way (the local command) make a new one, and a session of the old epoch is dead.
func TestASessionOfAnOlderEpochIsDeadEvenWithAPasswordSet(t *testing.T) {
	r := newRig(t)
	c := r.setUp()
	code, err := r.svc.Reset()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.svc.SetPassword(code, goodPW, goodPW); err != nil { // the same password again: a new salt, a new epoch
		t.Fatal(err)
	}
	if strings.Contains(r.do(req{method: "GET", path: "/", cookie: c}).Body.String(), "Sign out") {
		t.Error("a session of an older epoch lives")
	}
	if w := r.do(req{method: "POST", path: "/logout", cookie: c, hdr: map[string]string{"Origin": "http://" + host}, form: url.Values{"csrf": {r.csrfOf(c)}}}); w.Code != 403 {
		t.Errorf("logout with a dead session: %d", w.Code)
	}
}

func (r *rig) csrfOf(cookie string) string { return r.srv.csrf(cookie) }

// The numbers are the record's own (A2 sections 1 and 6); the page's are here, the code's and the lockout's are passauth's (its tests hold them).
func TestTheNumbersAreTheRecordsOwn(t *testing.T) {
	if MinPassword != 12 || SessionIdle != 30*time.Minute || SessionMax != 12*time.Hour || HostAuditEvery != time.Minute || maxSessions != 16 {
		t.Errorf("a number changed: %d %v %v %v %d", MinPassword, SessionIdle, SessionMax, HostAuditEvery, maxSessions)
	}
}

// At most 16 sessions are open: a flood of right passwords does not grow the map.
func TestAtMostSixteenSessionsAreOpen(t *testing.T) {
	r := newRig(t)
	r.setUp()
	for i := 0; i < maxSessions+4; i++ {
		r.post("/login", "", "password", goodPW)
	}
	if n := len(r.srv.sessions); n > maxSessions {
		t.Errorf("%d sessions", n)
	}
	if w := r.post("/login", "", "password", goodPW); w.Code != http.StatusServiceUnavailable || sessionCookie(w) != nil {
		t.Errorf("the 17th session: %d", w.Code)
	}
}

// R2510-C P3-1 and P3-2, closed by the one package: a code file left beside a password is never printed, and the local reset needs no readable password file.
func TestAStaleCodeBesideAPasswordIsNotPrintedAndTheResetNeedsNoReadableFile(t *testing.T) {
	r := newRig(t)
	r.setUp()
	if err := os.WriteFile(filepath.Join(r.dir, codeFile), []byte("AAAA BBBB CCCC DDDD EEEE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := r.svc.Code(); err == nil || c != "" {
		t.Errorf("a code beside a password was printed: %q %v", c, err)
	}
	if err := os.Chmod(filepath.Join(r.dir, stateFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := r.svc.Reset(); err != nil || c == "" {
		t.Errorf("the reset with a loose password file: %q %v", c, err)
	}
}
