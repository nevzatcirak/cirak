package node

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The numbers are this record's own (A2 section 6: proposed, no source).
const (
	MinPassword    = 12
	maxPassword    = 1024
	CodeTries      = 5
	LoginFailures  = 5
	LoginWindow    = 10 * time.Minute
	SessionIdle    = 30 * time.Minute
	SessionMax     = 12 * time.Hour
	WrongTryWait   = time.Second
	HostAuditEvery = time.Minute
	cookieName     = "cirak_node"
	maxBody        = 4096
)

// LockSteps are the lockout's lengths: the first, the second, and every one after.
var LockSteps = [...]time.Duration{15 * time.Minute, 30 * time.Minute, 60 * time.Minute}

// Config is what the caller gives the page.
type Config struct {
	Store      *Store
	Now        func() time.Time
	Sleep      func(time.Duration) // the wait after a wrong try
	Audit      func(string)        // a line for the log; never holds a secret
	Iterations int                 // PBKDF2 rounds of a new password; DefaultIterations when 0
}

type session struct {
	created, last time.Time
	epoch         int64
}

// Server is the node's page. One lock orders the tries (the code's, the password's), a second guards the sessions.
type Server struct {
	cfg Config
	key []byte // makes the CSRF tokens; per process

	tryMu    sync.Mutex // the setup code, the password and the lockout
	tries    map[string]int
	fails    []time.Time
	level    int
	lockedTo time.Time

	sessMu   sync.Mutex
	sessions map[string]*session

	auditMu    sync.Mutex
	hostCount  int
	hostLast   time.Time
	hostLogged bool
}

// New makes the page's server. With no password in the state, a setup code is made when none waits, and its line is audited by the caller (Code()).
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("the node needs its state directory")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = time.Sleep
	}
	if cfg.Audit == nil {
		cfg.Audit = func(string) {}
	}
	if cfg.Iterations == 0 {
		cfg.Iterations = DefaultIterations
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, key: k, tries: map[string]int{}, sessions: map[string]*session{}}, nil
}

// EnsureCode is called at the start: with no password it makes a setup code if none waits and returns it for the log ("" when a password is set).
func (s *Server) EnsureCode() (string, error) {
	st, err := s.cfg.Store.Load()
	if err != nil {
		return "", err
	}
	if st.Password != "" {
		return "", nil
	}
	// a new start without a password makes a new code (A2 section 1)
	return s.cfg.Store.NewCode()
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

func (s *Server) sessionOf(r *http.Request, st State) (string, bool) {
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
	if x.epoch != st.Epoch || now.Sub(x.last) > SessionIdle || now.Sub(x.created) > SessionMax {
		delete(s.sessions, c.Value)
		return "", false
	}
	x.last = now
	return c.Value, true
}

func (s *Server) newSession(w http.ResponseWriter, st State) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	now := s.cfg.Now()
	s.sessMu.Lock()
	for k, v := range s.sessions { // dead ones go as new ones come
		if now.Sub(v.last) > SessionIdle || now.Sub(v.created) > SessionMax || v.epoch != st.Epoch {
			delete(s.sessions, k)
		}
	}
	s.sessions[id] = &session{created: now, last: now, epoch: st.Epoch}
	s.sessMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(SessionMax / time.Second)})
}

func (s *Server) load(w http.ResponseWriter) (State, bool) {
	st, err := s.cfg.Store.Load()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = pageTmpl.Execute(w, view{Kind: "broken", Msg: "The node's own file was refused: " + err.Error() + "."})
		return State{}, false
	}
	if st.Password == "" { // a reset (or a first start) leaves no lockout and no sessions behind
		s.tryMu.Lock()
		s.fails, s.level, s.lockedTo = nil, 0, time.Time{}
		s.tryMu.Unlock()
	}
	return st, true
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	st, ok := s.load(w)
	if !ok {
		return
	}
	if st.Password == "" {
		_ = pageTmpl.Execute(w, view{Kind: "setup", CSRF: s.csrf(""), Min: MinPassword})
		return
	}
	if id, ok := s.sessionOf(r, st); ok {
		_ = pageTmpl.Execute(w, view{Kind: "running", CSRF: s.csrf(id)})
		return
	}
	v := view{Kind: "login", CSRF: s.csrf("")}
	s.tryMu.Lock()
	if now := s.cfg.Now(); now.Before(s.lockedTo) {
		v.Msg = "Locked until " + s.lockedTo.UTC().Format("15:04 UTC") + "."
	}
	s.tryMu.Unlock()
	_ = pageTmpl.Execute(w, v)
}

func (s *Server) post(w http.ResponseWriter, r *http.Request) {
	st, ok := s.load(w)
	if !ok {
		return
	}
	sess, signedIn := s.sessionOf(r, st)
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
		if st.Password != "" {
			http.Error(w, "not found", http.StatusNotFound) // nothing is served to set a password once there is one
			return
		}
		s.setup(w, r)
		return
	}
	if st.Password == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	s.login(w, r, st)
}

func refused(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	_ = pageTmpl.Execute(w, view{Kind: "refused"})
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	pw, pw2 := r.PostForm.Get("password"), r.PostForm.Get("password2")
	// the shape is judged first and alone, so a short password says nothing about the code
	if utf8.RuneCountInString(pw) < MinPassword || len(pw) > maxPassword || pw != pw2 {
		msg := "At least 12 characters, the same twice."
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = pageTmpl.Execute(w, view{Kind: "setup", CSRF: s.csrf(""), Min: MinPassword, Msg: msg})
		return
	}
	s.tryMu.Lock()
	defer s.tryMu.Unlock()
	st, err := s.cfg.Store.Load()
	if err != nil || st.Password != "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	code, err := s.cfg.Store.Code()
	if err != nil {
		if code, err = s.cfg.Store.NewCode(); err != nil {
			http.Error(w, "the node cannot make a setup code", http.StatusInternalServerError)
			return
		}
		s.cfg.Audit("Setup code: " + code)
	}
	given := NormalizeCode(r.PostForm.Get("code"))
	if subtle.ConstantTimeCompare([]byte(given), []byte(NormalizeCode(code))) != 1 {
		s.cfg.Sleep(WrongTryWait)
		s.tries[code]++
		if s.tries[code] >= CodeTries {
			delete(s.tries, code)
			if nc, err := s.cfg.Store.NewCode(); err == nil {
				s.cfg.Audit("Setup code (the last one was burnt by five wrong tries): " + nc)
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
		_ = pageTmpl.Execute(w, view{Kind: "setup", CSRF: s.csrf(""), Min: MinPassword, Msg: "That code or password did not work."})
		return
	}
	hash, err := HashPassword(pw, s.cfg.Iterations)
	if err != nil {
		http.Error(w, "the node cannot hash the password", http.StatusInternalServerError)
		return
	}
	st.Password = hash
	st.Epoch++
	if err := s.cfg.Store.Save(st); err != nil {
		http.Error(w, "the node cannot save the password", http.StatusInternalServerError)
		return
	}
	_ = s.cfg.Store.ClearCode() // used once
	delete(s.tries, code)
	s.newSession(w, st)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, st State) {
	pw := r.PostForm.Get("password")
	if pw == "" || len(pw) > maxPassword { // not the shape of a login: no try
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: "That code or password did not work."})
		return
	}
	s.tryMu.Lock()
	defer s.tryMu.Unlock()
	now := s.cfg.Now()
	if now.Before(s.lockedTo) {
		w.WriteHeader(http.StatusTooManyRequests)
		_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: "Locked until " + s.lockedTo.UTC().Format("15:04 UTC") + "."})
		return
	}
	if VerifyPassword(st.Password, pw) {
		s.fails, s.level = nil, 0
		s.newSession(w, st)
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.cfg.Sleep(WrongTryWait)
	now = s.cfg.Now()
	kept := s.fails[:0]
	for _, t := range s.fails {
		if now.Sub(t) < LoginWindow {
			kept = append(kept, t)
		}
	}
	s.fails = append(kept, now)
	msg := "That code or password did not work."
	if len(s.fails) >= LoginFailures {
		step := s.level
		if step >= len(LockSteps) {
			step = len(LockSteps) - 1
		}
		s.lockedTo = now.Add(LockSteps[step])
		s.level++
		s.fails = nil
		s.cfg.Audit(fmt.Sprintf("node: five wrong passwords; the login is closed until %s", s.lockedTo.UTC().Format(time.RFC3339)))
		msg = "Locked until " + s.lockedTo.UTC().Format("15:04 UTC") + "."
	}
	w.WriteHeader(http.StatusUnauthorized)
	_ = pageTmpl.Execute(w, view{Kind: "login", CSRF: s.csrf(""), Msg: msg})
}

// Listen opens the page's listener on addr.
func Listen(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
