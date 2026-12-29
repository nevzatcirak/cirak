package console

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/passauth"
)

// FIRST-LOGIN (D188, ADR-031 A5): a password sign-in for a console that has no identity provider, from a one-time setup code printed in the log. The gate serves the page and the
// two forms itself, before any other route, checks the Host, the Origin and a CSRF token on every post, keeps its own sessions in memory, and then admits the request as the one
// configured operator. It never exists beside a provider (Config.Validate refuses the pair). The rules of the code, the password and the lockout are internal/passauth's, shared with
// the node's page.

// PasswordLogin is what the gate needs of internal/passauth.
type PasswordLogin interface {
	HasPassword() bool
	SetPassword(code, pw, pw2 string) error
	CheckCode(code string) bool // D193: the right code, asked of a peer the budget has closed, still gets in
	Login(pw string) (bool, error)
	Epoch() string
}

const (
	pwPath      = "/login/password"
	pwLogout    = "/login/password/logout"
	pwCSS       = "/login/password.css"
	pwCookie    = "cirak_session"
	pwIdle      = 30 * time.Minute
	pwAbsolute  = 12 * time.Hour
	pwMaxBody   = 4 << 10
	pwMaxSess   = 16
	pwSameWords = "That code or password is not right."
)

type pwSess struct {
	made, last time.Time
	epoch      string
}

type pwGate struct {
	warned sync.Once
	svc    PasswordLogin
	key    [32]byte
	now    func() time.Time
	mu     sync.Mutex
	sess   map[[32]byte]pwSess
}

func newPwGate(svc PasswordLogin, now func() time.Time) *pwGate {
	p := &pwGate{svc: svc, now: now, sess: map[[32]byte]pwSess{}}
	_, _ = rand.Read(p.key[:])
	return p
}

// csrf is a token tied to this process and to the hour: another page of the browser cannot read the form to copy it (and the Origin check refuses its post anyway).
func (p *pwGate) csrf(t time.Time) string {
	m := hmac.New(sha256.New, p.key[:])
	m.Write([]byte("csrf" + t.UTC().Format("2006-01-02T15")))
	return hex.EncodeToString(m.Sum(nil))
}

func (p *pwGate) csrfOK(v string) bool {
	now := p.now()
	for _, t := range []time.Time{now, now.Add(-time.Hour)} {
		if subtle.ConstantTimeCompare([]byte(v), []byte(p.csrf(t))) == 1 {
			return true
		}
	}
	return false
}

func (p *pwGate) start() (string, bool) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", false
	}
	sum := sha256.Sum256(raw[:])
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, s := range p.sess { // forget the ended
		if now.Sub(s.last) > pwIdle || now.Sub(s.made) > pwAbsolute {
			delete(p.sess, k)
		}
	}
	if len(p.sess) >= pwMaxSess {
		return "", false
	}
	p.sess[sum] = pwSess{made: now, last: now, epoch: p.svc.Epoch()}
	return hex.EncodeToString(raw[:]), true
}

func (p *pwGate) key32(c *http.Cookie) ([32]byte, bool) {
	var k [32]byte
	raw, err := hex.DecodeString(c.Value)
	if err != nil || len(raw) != 32 {
		return k, false
	}
	return sha256.Sum256(raw), true
}

// session says the request carries a live session of the password login (idle 30 minutes, 12 hours at most, ended by a new password or a reset).
func (p *pwGate) session(r *http.Request) bool {
	c, err := r.Cookie(pwCookie)
	if err != nil {
		return false
	}
	k, ok := p.key32(c)
	if !ok {
		return false
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.sess[k]
	if !ok || now.Sub(s.last) > pwIdle || now.Sub(s.made) > pwAbsolute || s.epoch != p.svc.Epoch() {
		delete(p.sess, k)
		return false
	}
	s.last = now
	p.sess[k] = s
	return true
}

func (p *pwGate) end(r *http.Request) {
	if c, err := r.Cookie(pwCookie); err == nil {
		if k, ok := p.key32(c); ok {
			p.mu.Lock()
			delete(p.sess, k)
			p.mu.Unlock()
		}
	}
}

var pwPage = template.Must(template.New("pw").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}} - Cirak</title>
<link rel="stylesheet" href="/login/password.css"></head><body><main class="card">
<h1>{{.Title}}</h1>
{{if .Setup}}<p>This Cirak has no password yet. Paste the setup code from the log of the container (<code>docker compose logs cirak</code>), or run <code>cirak console password code</code> on the machine, then choose your own password. The code works once.</p>{{else}}<p>Sign in to the Cirak console.</p>{{end}}
{{if .Message}}<p class="msg" role="alert">{{.Message}}</p>{{end}}
<form method="post" action="/login/password" autocomplete="off">
<input type="hidden" name="csrf" value="{{.CSRF}}">
{{if .Setup}}<label for="code">Setup code</label><input id="code" name="code" type="text" inputmode="text" autocapitalize="characters" spellcheck="false" required>
<label for="pw">New password (at least 12 characters)</label><input id="pw" name="password" type="password" minlength="12" autocomplete="new-password" required>
<label for="pw2">The password again</label><input id="pw2" name="password2" type="password" minlength="12" autocomplete="new-password" required>
<button type="submit">Set the password and sign in</button>
{{else}}<label for="pw">Password</label><input id="pw" name="password" type="password" autocomplete="current-password" required autofocus>
<button type="submit">Sign in</button>{{end}}
</form>
<p class="hint">Lost it? Run <code>cirak console password reset</code> on the machine (in a container: <code>docker compose exec cirak cirak console password reset</code>). Connecting an identity provider later replaces this sign-in.</p>
</main></body></html>`))

const pwStyle = `:root{color-scheme:light dark;--bg:#f7f7f5;--fg:#1c1c1a;--card:#fff;--line:#d9d9d4;--acc:#2d5bd6;--bad:#b3261e}
@media (prefers-color-scheme:dark){:root{--bg:#161615;--fg:#ececea;--card:#1f1f1e;--line:#3a3a37;--acc:#7da2ff;--bad:#ff8a80}}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,sans-serif}
.card{width:min(28rem,92vw);background:var(--card);border:1px solid var(--line);border-radius:12px;padding:1.5rem}
h1{margin:0 0 .5rem;font-size:1.4rem}label{display:block;margin:.9rem 0 .25rem;font-weight:600}
input{width:100%;box-sizing:border-box;padding:.6rem;border:1px solid var(--line);border-radius:8px;background:transparent;color:inherit;font:inherit}
button{margin-top:1.1rem;padding:.65rem 1rem;border:0;border-radius:8px;background:var(--acc);color:#fff;font:inherit;font-weight:600;cursor:pointer}
.msg{color:var(--bad);font-weight:600}.hint{font-size:.9rem;opacity:.8}code{font-family:ui-monospace,monospace}`

func (g *Gate) pwHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Type", "text/html; charset=utf-8")
}

func (g *Gate) pwRender(w http.ResponseWriter, status int, msg string) {
	g.pwHeaders(w)
	w.WriteHeader(status)
	_ = pwPage.Execute(w, struct {
		Title, Message, CSRF string
		Setup                bool
	}{Title: map[bool]string{true: "Set your password", false: "Sign in"}[!g.pw.svc.HasPassword()], Message: msg, CSRF: g.pw.csrf(g.pw.now()), Setup: !g.pw.svc.HasPassword()})
}

// servePassword answers the password login's own routes; it reports whether the path was one of them.
func (g *Gate) servePassword(w http.ResponseWriter, r *http.Request, peer string) bool {
	switch r.URL.Path {
	case pwPath, pwLogout, pwCSS:
	default:
		return false
	}
	client, forwarded := clientOf(g.proxies, peer, r.Header)
	if forwarded && !peerTrusted(g.proxies, peer) {
		g.pw.warnProxy(peer) // D191: a request came with a forwarded address from a peer the operator did not name
	}
	peer = client
	host, ok := g.checkHost(r)
	if !ok {
		g.refuse(w, peer, http.StatusForbidden, "host", true, target{template: r.URL.Path})
		return true
	}
	t := target{template: r.URL.Path}
	switch {
	case r.URL.Path == pwCSS && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, pwStyle)
	case r.URL.Path == pwPath && r.Method == http.MethodGet && r.URL.RawQuery == "":
		g.pwRender(w, http.StatusOK, "")
	case r.Method == http.MethodPost && (r.URL.Path == pwPath || r.URL.Path == pwLogout):
		g.pwPost(w, r, peer, host, t)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		g.refuse(w, peer, http.StatusMethodNotAllowed, "method", false, t)
	}
	return true
}

func (g *Gate) pwPost(w http.ResponseWriter, r *http.Request, peer, host string, t target) {
	if v := headerValues(r.Header, "Origin"); len(v) != 1 || v[0] != "https://"+host {
		g.refuse(w, peer, http.StatusForbidden, "origin", true, t)
		return
	}
	if sf := headerValues(r.Header, "Sec-Fetch-Site"); len(sf) > 1 || (len(sf) == 1 && sf[0] != "same-origin") {
		g.refuse(w, peer, http.StatusForbidden, "csrf", true, t)
		return
	}
	if ct := headerValues(r.Header, "Content-Type"); len(ct) != 1 || ct[0] != "application/x-www-form-urlencoded" {
		g.refuse(w, peer, http.StatusUnsupportedMediaType, "content_type", false, t)
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, pwMaxBody+1))
	if err != nil || len(b) > pwMaxBody {
		g.refuse(w, peer, http.StatusRequestEntityTooLarge, "body", false, t)
		return
	}
	form, err := url.ParseQuery(string(b))
	if err != nil || !g.pw.csrfOK(form.Get("csrf")) {
		g.refuse(w, peer, http.StatusForbidden, "csrf", true, t)
		return // a request the Origin and CSRF checks refuse never counts toward the lockout
	}
	if r.URL.Path == pwLogout {
		g.pw.end(r)
		clearCookie(w, pwCookie)
		http.Redirect(w, r, pwPath, http.StatusSeeOther)
		return
	}
	var ok bool
	if g.pw.svc.HasPassword() {
		ok, err = g.pw.svc.Login(form.Get("password"))
		var lk *passauth.LockedError
		if errors.As(err, &lk) {
			g.journal(Access{Route: pwPath, Outcome: "refused", Reason: "locked", Via: "password"})
			g.pwRender(w, http.StatusTooManyRequests, "Too many wrong tries. The sign-in is locked until "+lk.Until.UTC().Format("15:04 UTC")+".")
			return
		}
	} else {
		// R2511-B P2-1, D193: a wrong code counts into this peer's failure budget (and waits a second); a peer the budget has closed is not asked to wait or count again, but a closed
		// peer, or a full table of peers, NEVER refuses the right code: the code is 100 bits, wrong tries do not burn it, and only the person who has it is let in.
		if wait, blocked := g.budget.blocked(peer); blocked && !g.pw.svc.CheckCode(form.Get("code")) {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
			g.refuse(w, peer, http.StatusTooManyRequests, "rate", false, t)
			return
		}
		switch err = g.pw.svc.SetPassword(form.Get("code"), form.Get("password"), form.Get("password2")); {
		case err == nil:
			ok = true
		case errors.Is(err, passauth.ErrShort):
			g.pwRender(w, http.StatusUnprocessableEntity, "The password must have at least 12 characters.")
			return
		case errors.Is(err, passauth.ErrMismatch):
			g.pwRender(w, http.StatusUnprocessableEntity, "The two passwords are not the same.")
			return
		case errors.Is(err, passauth.ErrBadCode):
			g.budget.fail(peer)
		case err != nil && !errors.Is(err, passauth.ErrAlreadySet): // R2511-B P3-6: a disk or random error is not "that code or password is not right"
			g.journal(Access{Route: pwPath, Outcome: "refused", Reason: "store", Via: "password"})
			g.pwRender(w, http.StatusServiceUnavailable, "The password could not be saved. See the console's log, then try again.")
			return
		}
	}
	if !ok {
		g.journal(Access{Route: pwPath, Outcome: "refused", Reason: "credentials", Via: "password"})
		g.pwRender(w, http.StatusUnauthorized, pwSameWords)
		return
	}
	tok, started := g.pw.start()
	if !started {
		g.pwRender(w, http.StatusServiceUnavailable, "Too many sessions are open. Try again later.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: pwCookie, Value: tok, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(pwAbsolute / time.Second)})
	g.journal(Access{Operator: g.ident.User, Route: pwPath, Outcome: "login", Via: "password"})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// pwRedirect sends a browser that has no session to the sign-in page.
func (g *Gate) pwWants(r *http.Request) bool {
	return g.pw != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.HasPrefix(r.URL.Path, "/api/")
}

// warnProxy says once, in the log, what to do when a forwarded address arrives from a peer that is not named: the first start behind a proxy that was not told about (D191).
func (p *pwGate) warnProxy(peer string) {
	p.warned.Do(func() {
		slog.Warn("console password sign-in: a request from " + clipStr(peer, 64) + " carried a forwarded address (X-Forwarded-For, Forwarded or X-Real-IP), and that address is not in console.trusted_proxies. " +
			"If it is your reverse proxy, name it there (an IP or a CIDR range): until you do, every visitor behind it is counted as ONE address, so a person outside slows the owner's wrong tries with their own (the right setup code is never refused). " +
			"If it is not a proxy of yours, leave the key as it is.")
	})
}
