package node

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/passauth"
)

type rig struct {
	t      *testing.T
	dir    string
	svc    *passauth.Service
	srv    *Server
	h      http.Handler
	now    time.Time
	mu     sync.Mutex
	sleeps []time.Duration
	audit  []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, now: time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)}
	r.dir = filepath.Join(t.TempDir(), "node")
	r.start()
	r.audit = nil // the first code line is the start's, not what a test counts
	return r
}

// start is a (re)start of the process on the same state directory: new server, no sessions, no lockout.
func (r *rig) start() string {
	now := func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
	audit := func(s string) { r.mu.Lock(); r.audit = append(r.audit, s); r.mu.Unlock() }
	svc, err := OpenAuth(r.dir, passauth.Options{Iterations: minIterations, Now: now, Log: audit, Command: "cirak node code",
		Sleep: func(d time.Duration) { r.mu.Lock(); r.sleeps = append(r.sleeps, d); r.mu.Unlock() }})
	if err != nil {
		r.t.Fatal(err)
	}
	r.svc = svc
	srv, err := New(Config{Auth: svc, Now: now, Audit: audit})
	if err != nil {
		r.t.Fatal(err)
	}
	r.srv, r.h = srv, srv.Handler()
	code, err := srv.EnsureCode()
	if err != nil {
		r.t.Fatal(err)
	}
	return code
}

func (r *rig) advance(d time.Duration) { r.mu.Lock(); r.now = r.now.Add(d); r.mu.Unlock() }

type req struct {
	method, path, host string
	hdr                map[string]string
	form               url.Values
	cookie             string
}

const host = "localhost:8080"

func (r *rig) do(q req) *httptest.ResponseRecorder {
	r.t.Helper()
	if q.host == "" {
		q.host = host
	}
	var body *strings.Reader
	if q.form != nil {
		body = strings.NewReader(q.form.Encode())
	} else {
		body = strings.NewReader("")
	}
	rq := httptest.NewRequest(q.method, "http://"+q.host+q.path, body)
	rq.Host = q.host
	if q.form != nil {
		rq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range q.hdr {
		rq.Header.Set(k, v)
	}
	if q.cookie != "" {
		rq.AddCookie(&http.Cookie{Name: cookieName, Value: q.cookie})
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, rq)
	return w
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([0-9a-f]{64})"`)

func (r *rig) token(cookie string) string {
	r.t.Helper()
	w := r.do(req{method: "GET", path: "/", cookie: cookie})
	m := csrfRe.FindStringSubmatch(w.Body.String())
	if m == nil {
		r.t.Fatalf("no csrf token on the page: %d %s", w.Code, w.Body.String())
	}
	return m[1]
}

// post is a well-formed post of the page itself.
func (r *rig) post(path, cookie string, kv ...string) *httptest.ResponseRecorder {
	r.t.Helper()
	f := url.Values{"csrf": {r.token(cookie)}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return r.do(req{method: "POST", path: path, form: f, cookie: cookie, hdr: map[string]string{"Origin": "http://" + host}})
}

func sessionCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			return c
		}
	}
	return nil
}

const goodPW = "correct horse battery"

// setUp makes the password with the printed code and returns the session cookie.
func (r *rig) setUp() string {
	r.t.Helper()
	code, err := r.svc.Code()
	if err != nil {
		r.t.Fatal(err)
	}
	w := r.post("/setup", "", "code", code, "password", goodPW, "password2", goodPW)
	c := sessionCookie(w)
	if w.Code != http.StatusSeeOther || c == nil {
		r.t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	return c.Value
}

func (r *rig) fileMode(name string) os.FileMode {
	fi, err := os.Lstat(filepath.Join(r.dir, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// the values of the test's own: the page's rules and passauth's numbers are the record's (A2 sections 1 and 6)
const (
	minIterations = 1000
	codeFile      = "setup-code"
	stateFile     = "password.json"
	CodeTries     = 5
	LoginFailures = 5
)
