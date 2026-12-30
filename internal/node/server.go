package node

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/passauth"
)

// The password, the setup code and the lockout are internal/passauth's (D191); what is here is the page: the Host and Origin rules, the CSRF token, the session and the words.
const (
	MinPassword    = passauth.MinPassword
	maxPassword    = 1024
	SessionIdle    = 30 * time.Minute
	SessionMax     = 12 * time.Hour
	maxSessions    = 16
	HostAuditEvery = time.Minute
	cookieName     = "cirak_node"
	maxBody        = 4096
)

// Config is what the caller gives the page.
type Config struct {
	Auth  *passauth.Service // the password service of the node's state directory (OpenAuth)
	Now   func() time.Time
	Audit func(string) // a line for the log; never holds a secret
}

type session struct {
	created, last time.Time
	epoch         string
}

// Server is the node's page. One lock guards the sessions.
type Server struct {
	cfg Config
	key []byte // makes the CSRF tokens; per process

	sessMu   sync.Mutex
	sessions map[string]*session

	auditMu    sync.Mutex
	hostCount  int
	hostLast   time.Time
	hostLogged bool
	lockAudit  time.Time
}

// New makes the page's server.
func New(cfg Config) (*Server, error) {
	if cfg.Auth == nil {
		return nil, fmt.Errorf("the node needs its password service")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Audit == nil {
		cfg.Audit = func(string) {}
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, key: k, sessions: map[string]*session{}}, nil
}

// EnsureCode is called at the start: with no password it makes a setup code (a new start makes a new one, A2 section 1) and returns it for the log ("" when a password is set).
func (s *Server) EnsureCode() (string, error) {
	set, err := s.cfg.Auth.Status()
	if err != nil {
		return "", err
	}
	if set {
		return "", nil
	}
	c := s.cfg.Auth.StartCode()
	if c == "" {
		return "", errors.New("the node cannot make a setup code")
	}
	return c, nil
}

// HostAllowed is the allowlist: localhost, 127.0.0.1 and [::1], with any port (a published port and an SSH tunnel give another one). Nothing else, and nothing empty.
func HostAllowed(h string) bool {
	host, port := h, ""
	if strings.HasPrefix(h, "[") {
		end := strings.Index(h, "]")
		if end < 0 {
			return false
		}
		host = h[1:end]
		if rest := h[end+1:]; rest != "" {
			if rest[0] != ':' {
				return false
			}
			port = rest[1:]
			if !validPort(port) {
				return false
			}
		}
		return host == "::1"
	}
	if i := strings.LastIndex(h, ":"); i >= 0 {
		host, port = h[:i], h[i+1:]
		if !validPort(port) {
			return false
		}
	}
	host = strings.ToLower(host)
	return host == "localhost" || host == "127.0.0.1"
}

func validPort(p string) bool {
	if p == "" || len(p) > 5 {
		return false
	}
	n := 0
	for _, c := range p {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 65535
}

func (s *Server) csrf(sess string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("csrf|" + sess))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) setHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; form-action 'self'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "text/html; charset=utf-8")
}

// Handler is the whole page. The Host allowlist is the first thing every request meets, before the route.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.setHeaders(w)
		if !HostAllowed(r.Host) {
			s.wrongHost(w, r)
			return
		}
		switch r.URL.Path {
		case "/style.css":
			if r.Method != http.MethodGet {
				methodNotAllowed(w)
				return
			}
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			_, _ = w.Write([]byte(styleCSS))
		case "/":
			if r.Method != http.MethodGet {
				methodNotAllowed(w)
				return
			}
			s.home(w, r)
		case "/setup", "/login", "/logout":
			if r.Method != http.MethodPost {
				methodNotAllowed(w)
				return
			}
			s.post(w, r)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	})
}

func methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

var wrongHostTmpl = template.Must(template.New("h").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>cirak: this computer only</title><link rel="stylesheet" href="/style.css"></head><body><main><h1>This page opens only on the computer it runs on</h1><p>It was reached as {{.}}. Publish its port as 127.0.0.1:&lt;port&gt;.</p></main></body></html>`))

func (s *Server) wrongHost(w http.ResponseWriter, r *http.Request) {
	s.auditMu.Lock()
	s.hostCount++
	now := s.cfg.Now()
	if !s.hostLogged || now.Sub(s.hostLast) >= HostAuditEvery {
		n := s.hostCount
		s.hostCount, s.hostLast, s.hostLogged = 0, now, true
		s.cfg.Audit(fmt.Sprintf("node: refused a request whose Host was %q (%d request(s) since the last line)", clip(printable(r.Host), 60), n))
	}
	s.auditMu.Unlock()
	w.WriteHeader(http.StatusMisdirectedRequest)
	_ = wrongHostTmpl.Execute(w, clip(printable(r.Host), 100))
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return '?'
		}
		return r
	}, s)
}

// own is the page's own origin as a browser writes it in Origin.
func own(r *http.Request) string { return "http://" + r.Host }

// postChecks are the rules of a state-changing request: the Origin of the page itself (a missing one is refused), Sec-Fetch-Site same-origin when the browser sends it, and the CSRF
// token of the session (or the token of the forms before a session). A refused request is never a try.
func (s *Server) postChecks(r *http.Request, sessID string) bool {
	if r.Header.Get("Origin") != own(r) {
		return false
	}
	if v := r.Header.Get("Sec-Fetch-Site"); v != "" && v != "same-origin" {
		return false
	}
	r.Body = http.MaxBytesReader(nil, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(s.csrf(sessID))) == 1
}

func (s *Server) sessionOf(r *http.Request, epoch string) (string, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil || len(c.Value) != 64 {
		return "", false
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	x, ok := s.sessions[c.Value]
	now := s.cfg.Now()
	if !ok {
		return "", false
	}
	if x.epoch != epoch || now.Sub(x.last) > SessionIdle || now.Sub(x.created) > SessionMax {
		delete(s.sessions, c.Value)
		return "", false
	}
	x.last = now
	return c.Value, true
}

// newSession starts a session, or reports that too many are open (at most maxSessions live ones: a flood of right passwords does not grow the map).
func (s *Server) newSession(w http.ResponseWriter, epoch string) bool {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	now := s.cfg.Now()
	s.sessMu.Lock()
	for k, v := range s.sessions { // dead ones go as new ones come
		if now.Sub(v.last) > SessionIdle || now.Sub(v.created) > SessionMax || v.epoch != epoch {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= maxSessions {
		s.sessMu.Unlock()
		return false
	}
	s.sessions[id] = &session{created: now, last: now, epoch: epoch}
	s.sessMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(SessionMax / time.Second)})
	return true
}

// state is what every route asks first: whether a password is set, and under which epoch; a refused password file (a weak hash, a loose mode) is the "broken" page, never the setup.
func (s *Server) state(w http.ResponseWriter) (set bool, epoch string, ok bool) {
	set, err := s.cfg.Auth.Status()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = pageTmpl.Execute(w, view{Kind: "broken", Msg: "The node's password file was refused: " + clip(printable(err.Error()), 300)})
		return false, "", false
	}
	return set, s.cfg.Auth.Epoch(), true
}

func lockedMsg(until time.Time) string {
	return "Locked until " + until.UTC().Format("15:04 UTC") + "."
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	set, epoch, ok := s.state(w)
	if !ok {
		return
	}
	if !set {
		_ = pageTmpl.Execute(w, view{Kind: "setup", CSRF: s.csrf(""), Min: MinPassword})
		return
	}
	if id, ok := s.sessionOf(r, epoch); ok {
		_ = pageTmpl.Execute(w, view{Kind: "running", CSRF: s.csrf(id)})
		return
	}
	v := view{Kind: "login", CSRF: s.csrf("")}
	if u := s.cfg.Auth.LockedUntil(); !u.IsZero() {
		v.Msg = lockedMsg(u)
	}
	_ = pageTmpl.Execute(w, v)
}

func (s *Server) post(w http.ResponseWriter, r *http.Request) {
	set, epoch, ok := s.state(w)
	if !ok {
		return
	}
	sess, signedIn := s.sessionOf(r, epoch)
	if r.URL.Path == "/logout" {
		if !signedIn || !s.postChecks(r, sess) {
			refused(w)
			return
		}
		s.sessMu.Lock()
		delete(s.sessions, sess)
		s.sessMu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !s.postChecks(r, "") {
		refused(w)
		return
	}
	if r.URL.Path == "/setup" {
		if set {
			http.Error(w, "not found", http.StatusNotFound) // nothing is served to set a password once there is one
			return
		}
		s.setup(w, r)
		return
	}
	if !set {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	s.login(w, r)
}

func refused(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	_ = pageTmpl.Execute(w, view{Kind: "refused"})
}

const wrongWords = "That code or password did not work."

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	pw, pw2 := r.PostForm.Get("password"), r.PostForm.Get("password2")
	// the shape is judged first and alone, so a short password says nothing about the code
	if utf8.RuneCountInString(pw) < MinPassword || len(pw) > maxPassword || pw != pw2 {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = pageTmpl.Execute(w, view{Kind: "setup", CSRF: s.csrf(""), Min: MinPassword, Msg: "At least 12 characters, the same twice."})
		return
	}
	err := s.cfg.Auth.SetPassword(r.PostForm.Get("code"), pw, pw2)
	switch {
	case err == nil:
	case errors.Is(err, passauth.ErrBadCode):
		w.WriteHeader(http.StatusUnauthorized)
		_ = pageTmpl.Execute(w, view{Kind: "setup", CSRF: s.csrf(""), Min: MinPassword, Msg: wrongWords})
		return
	case errors.Is(err, passauth.ErrAlreadySet):
		http.Error(w, "not found", http.StatusNotFound)
		return
	default:
		s.cfg.Audit("node: the password could not be saved: " + clip(printable(err.Error()), 200))
		http.Error(w, "the node cannot save the password", http.StatusInternalServerError)
		return
	}
	if !s.newSession(w, s.cfg.Auth.Epoch()) {
		http.Error(w, "too many sessions are open", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	pw := r.PostForm.Get("password")
	if pw == "" || len(pw) > maxPassword { // not the shape of a login: no try
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: wrongWords})
		return
	}
	ok, err := s.cfg.Auth.Login(pw)
	var lk *passauth.LockedError
	switch {
	case errors.As(err, &lk):
		w.WriteHeader(http.StatusTooManyRequests)
		_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: lockedMsg(lk.Until)})
		return
	case errors.Is(err, passauth.ErrNoPassword):
		http.Error(w, "not found", http.StatusNotFound)
		return
	case err != nil:
		http.Error(w, "the node cannot check the password", http.StatusInternalServerError)
		return
	case !ok:
		msg := wrongWords
		if u := s.cfg.Auth.LockedUntil(); !u.IsZero() { // this try was the one that closed the login
			msg = lockedMsg(u)
			s.auditMu.Lock()
			first := !u.Equal(s.lockAudit)
			s.lockAudit = u
			s.auditMu.Unlock()
			if first {
				s.cfg.Audit(fmt.Sprintf("node: five wrong passwords; the login is closed until %s", u.UTC().Format(time.RFC3339)))
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
		_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: msg})
		return
	}
	if !s.newSession(w, s.cfg.Auth.Epoch()) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: "Too many sessions are open. Try again later."})
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Listen opens the page's listener on addr.
func Listen(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
